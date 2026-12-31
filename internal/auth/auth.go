// Package auth 管用户、密码、会话和安全审计。网页层在 internal/handlers。
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/mail"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/alexedwards/argon2id"
)

// 权限名。代码只检查权限，不检查角色，哪个角色有哪些权限存在 role_permissions 表里。
const (
	PermCRM      = "crm.use"         // 客户、轮次、回信、统计、模板
	PermOutreach = "outreach.use"    // 发信、打电话、调用 AI、找新客户
	PermSelf     = "self.manage"     // 自己的密码、会话
	PermData     = "data.admin"      // 批量删除、合并、导出
	PermSettings = "settings.manage" // 系统设置和日志
	PermUsers    = "users.manage"    // 用户管理、MCP 令牌
)

const (
	RoleAdmin  = "admin"
	RoleMember = "member"
)

var (
	ErrBadLogin     = errors.New("账号或密码错误")
	ErrAlreadySetUp = errors.New("管理员已经创建过了，请登录")
	ErrNoSession    = errors.New("没有登录")
)

// ErrTooMany 表示还要等一会儿才能再试。
type ErrTooMany struct{ Wait time.Duration }

func (e ErrTooMany) Error() string { return "试的次数太多，请稍后再试" }

// InputError 是可以直接给使用者看的填写错误。
type InputError string

func (e InputError) Error() string { return string(e) }

type User struct {
	ID    int64
	Email string
	Name  string
	Role  string
	// RoleLabel 是给人看的角色名。
	RoleLabel string
	Status    string
	perms     map[string]bool
}

// Initial 是头像上的那个字。
func (u *User) Initial() string {
	for _, r := range u.Name {
		return strings.ToUpper(string(r))
	}
	return "?"
}

func (u *User) Can(perm string) bool { return u != nil && u.perms[perm] }

// Client 是发起请求的一方，写进会话和审计日志。
type Client struct{ IP, UserAgent string }

type Session struct {
	User       *User
	Method     string
	CreatedAt  time.Time
	VerifiedAt time.Time
	tokenHash  []byte
}

// Limits 是会话的有效期。
type Limits struct{ Idle, Max time.Duration }

var DefaultLimits = Limits{Idle: 12 * time.Hour, Max: 7 * 24 * time.Hour}

type Service struct {
	db *sql.DB
	// Limits 每次按当前设置取有效期；不设就用默认值。
	Limits func() Limits
	params *argon2id.Params
	dummy  string        // 账号不存在时拿来算的假哈希
	slots  chan struct{} // 同时最多算几个哈希，免得登录请求把内存占满
	now    func() time.Time
}

func New(db *sql.DB) (*Service, error) {
	s := &Service{
		db:     db,
		params: &argon2id.Params{Memory: 32 * 1024, Iterations: 3, Parallelism: 1, SaltLength: 16, KeyLength: 32},
		slots:  make(chan struct{}, 2),
		now:    time.Now,
	}
	var err error
	s.dummy, err = argon2id.CreateHash(rand.Text(), s.params)
	return s, err
}

func (s *Service) limits() Limits {
	if s.Limits == nil {
		return DefaultLimits
	}
	l := s.Limits()
	if l.Idle <= 0 {
		l.Idle = DefaultLimits.Idle
	}
	if l.Max <= 0 {
		l.Max = DefaultLimits.Max
	}
	return l
}

func NormalizeEmail(raw string) (string, error) {
	raw = strings.ToLower(strings.TrimSpace(raw))
	a, err := mail.ParseAddress(raw)
	if err != nil || a.Address != raw || len(raw) > 254 {
		return "", InputError("邮箱格式不对")
	}
	return raw, nil
}

func CheckNewPassword(pw string) error {
	if utf8.RuneCountInString(pw) < 10 {
		return InputError("密码至少 10 位")
	}
	if len(pw) > 256 {
		return InputError("密码太长")
	}
	return nil
}

func (s *Service) withSlot(ctx context.Context, f func() error) error {
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
		return f()
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) hash(ctx context.Context, pw string) (out string, err error) {
	err = s.withSlot(ctx, func() error { out, err = argon2id.CreateHash(pw, s.params); return err })
	return
}

func (s *Service) matches(ctx context.Context, pw, hash string) (ok bool, err error) {
	err = s.withSlot(ctx, func() error { ok, err = argon2id.ComparePasswordAndHash(pw, hash); return err })
	return
}

// HasUsers 看有没有注册过用户；没有就要先创建管理员。
func (s *Service) HasUsers(ctx context.Context) (bool, error) {
	var ok bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users)`).Scan(&ok)
	return ok, err
}

// ownedTables 里没有归属的数据，归第一个管理员。
var ownedTables = []string{"accounts", "campaigns", "discovery_jobs", "call_logs", "email_templates"}

// CreateFirstAdmin 创建第一个用户，他就是管理员，并接管库里没有归属的数据。
// 两个人同时注册时只有一个会成功。
func (s *Service) CreateFirstAdmin(ctx context.Context, name, email, pw string, cl Client) (*User, error) {
	email, err := NormalizeEmail(email)
	if err != nil {
		return nil, err
	}
	if name, err = checkName(name); err != nil {
		return nil, err
	}
	if err := CheckNewPassword(pw); err != nil {
		return nil, err
	}
	if used, err := s.HasUsers(ctx); err != nil {
		return nil, err
	} else if used {
		return nil, ErrAlreadySetUp
	}
	hash, err := s.hash(ctx, pw)
	if err != nil {
		return nil, err
	}
	handle := make([]byte, 64)
	if _, err := rand.Read(handle); err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := s.now().Unix()
	// 判断和写入在同一条语句里，SQLite 同时只让一个写，后来的那个会看到已经有用户了。
	res, err := tx.ExecContext(ctx, `INSERT INTO users (email, name, role, webauthn_handle, created_at)
		SELECT ?, ?, ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM users)`, email, name, RoleAdmin, handle, now)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrAlreadySetUp
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO password_credentials (user_id, hash, updated_at) VALUES (?, ?, ?)`, id, hash, now); err != nil {
		return nil, err
	}
	for _, t := range ownedTables {
		if _, err := tx.ExecContext(ctx, `UPDATE `+t+` SET owner_user_id = ? WHERE owner_user_id IS NULL`, id); err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE inbound_replies SET mailbox_user_id = ? WHERE mailbox_user_id IS NULL`, id); err != nil {
		return nil, err
	}
	if err := s.audit(ctx, tx, "setup.admin_created", id, id, cl, ""); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.user(ctx, id)
}

func (s *Service) user(ctx context.Context, id int64) (*User, error) {
	u := &User{ID: id, perms: map[string]bool{}}
	err := s.db.QueryRowContext(ctx, `SELECT u.email, u.name, u.role, r.label, u.status FROM users u JOIN roles r ON r.name = u.role WHERE u.id = ?`, id).Scan(&u.Email, &u.Name, &u.Role, &u.RoleLabel, &u.Status)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT permission FROM role_permissions WHERE role = ?`, u.Role)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		u.perms[p] = true
	}
	return u, rows.Err()
}

// Login 用邮箱和密码登录，返回新会话的令牌。
func (s *Service) Login(ctx context.Context, email, pw string, cl Client) (string, *User, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	key := accountKey(email)
	if err := s.reserveAttempt(ctx, key); err != nil {
		var wait ErrTooMany
		if errors.As(err, &wait) {
			_ = s.audit(ctx, s.db, "login.throttled", 0, 0, cl, "")
		}
		return "", nil, err
	}
	var id int64
	var hash, status string
	err := s.db.QueryRowContext(ctx, `SELECT u.id, u.status, p.hash FROM users u JOIN password_credentials p ON p.user_id = u.id WHERE u.email = ?`, email).Scan(&id, &status, &hash)
	found := err == nil
	if errors.Is(err, sql.ErrNoRows) {
		hash = s.dummy
	} else if err != nil {
		return "", nil, err
	}
	// 账号不存在时也算一次，免得从快慢看出账号在不在。
	if len(pw) > 256 {
		pw = ""
	}
	ok, err := s.matches(ctx, pw, hash)
	if err != nil {
		return "", nil, err
	}
	if !found || !ok || status != "active" {
		reason := "bad_credentials"
		if found && ok {
			reason = "disabled"
		}
		_ = s.audit(ctx, s.db, "login.failed", 0, id, cl, reason)
		return "", nil, ErrBadLogin
	}
	if err := s.clearAttempts(ctx, key); err != nil {
		return "", nil, err
	}
	token, err := s.StartSession(ctx, id, "password", cl)
	if err != nil {
		return "", nil, err
	}
	u, err := s.user(ctx, id)
	return token, u, err
}

func accountKey(email string) string {
	h := sha256.Sum256([]byte("login:" + email))
	return hex.EncodeToString(h[:])
}

const (
	freeFailures = 5
	maxWait      = 15 * time.Minute
	forgetAfter  = 24 * time.Hour
)

func waitAfter(failures int) time.Duration {
	if failures < freeFailures {
		return 0
	}
	n := failures - freeFailures
	if n >= 10 { // 2^10 秒已经超过 15 分钟
		return maxWait
	}
	return min(time.Duration(1<<n)*time.Second, maxWait)
}

// reserveAttempt 先把这次算成失败再去验证密码，成功了再清零。
// 这样同时发来很多请求时，也不会都挤在计数之前通过。
func (s *Service) reserveAttempt(ctx context.Context, key string) error {
	now := s.now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// 第一条就写，拿到写锁后再读。
	if _, err := tx.ExecContext(ctx, `INSERT INTO login_throttles (account_hash, failures, last_failed_at, next_allowed_at) VALUES (?, 0, ?, 0)
		ON CONFLICT(account_hash) DO UPDATE SET failures = CASE WHEN last_failed_at < ? THEN 0 ELSE failures END`,
		key, now.Unix(), now.Add(-forgetAfter).Unix()); err != nil {
		return err
	}
	var failures int
	var next int64
	if err := tx.QueryRowContext(ctx, `SELECT failures, next_allowed_at FROM login_throttles WHERE account_hash = ?`, key).Scan(&failures, &next); err != nil {
		return err
	}
	if wait := time.Unix(next, 0).Sub(now); wait > 0 {
		return ErrTooMany{wait}
	}
	failures++
	if _, err := tx.ExecContext(ctx, `UPDATE login_throttles SET failures = ?, last_failed_at = ?, next_allowed_at = ? WHERE account_hash = ?`,
		failures, now.Unix(), now.Add(waitAfter(failures)).Unix(), key); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) clearAttempts(ctx context.Context, key string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM login_throttles WHERE account_hash = ?`, key)
	return err
}

func hashToken(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// StartSession 建一个新会话，返回只给浏览器的令牌。
func (s *Service) StartSession(ctx context.Context, userID int64, method string, cl Client) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	now := s.now().Unix()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO sessions (token_hash, user_id, method, ip, user_agent, created_at, last_seen_at, verified_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		hashToken(token), userID, method, cl.IP, clip(cl.UserAgent, 300), now, now, now); err != nil {
		return "", err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE users SET last_login_at = ? WHERE id = ?`, now, userID); err != nil {
		return "", err
	}
	return token, s.audit(ctx, s.db, "login.succeeded", userID, userID, cl, method)
}

// Lookup 每个请求都查一次会话和用户状态，不做缓存，所以禁用和下线马上生效。
func (s *Service) Lookup(ctx context.Context, token string) (*Session, error) {
	if token == "" {
		return nil, ErrNoSession
	}
	h := hashToken(token)
	var id, created, seen, verified int64
	var method string
	err := s.db.QueryRowContext(ctx, `SELECT s.user_id, s.method, s.created_at, s.last_seen_at, s.verified_at
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ? AND s.revoked_at IS NULL AND u.status = 'active'`, h).Scan(&id, &method, &created, &seen, &verified)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoSession
	}
	if err != nil {
		return nil, err
	}
	now, l := s.now(), s.limits()
	if now.Sub(time.Unix(seen, 0)) >= l.Idle || now.Sub(time.Unix(created, 0)) >= l.Max {
		return nil, ErrNoSession
	}
	if now.Unix()-seen >= 60 {
		if _, err := s.db.ExecContext(ctx, `UPDATE sessions SET last_seen_at = ? WHERE token_hash = ?`, now.Unix(), h); err != nil {
			return nil, err
		}
	}
	u, err := s.user(ctx, id)
	if err != nil {
		return nil, err
	}
	return &Session{User: u, Method: method, CreatedAt: time.Unix(created, 0), VerifiedAt: time.Unix(verified, 0), tokenHash: h}, nil
}

func (s *Service) Logout(ctx context.Context, sess *Session, cl Client) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE sessions SET revoked_at = ?, revoke_reason = 'logout' WHERE token_hash = ? AND revoked_at IS NULL`, s.now().Unix(), sess.tokenHash); err != nil {
		return err
	}
	return s.audit(ctx, s.db, "logout", sess.User.ID, sess.User.ID, cl, "")
}

// ChangePassword 换密码，这个人的所有旧会话都失效，返回当前浏览器的新令牌。
func (s *Service) ChangePassword(ctx context.Context, sess *Session, current, next string, cl Client) (string, error) {
	if err := CheckNewPassword(next); err != nil {
		return "", err
	}
	if has, err := s.HasPassword(ctx, sess.User.ID); err != nil {
		return "", err
	} else if !has {
		return s.setFirstPassword(ctx, sess, next, cl)
	}
	key := accountKey(sess.User.Email)
	if err := s.reserveAttempt(ctx, key); err != nil {
		return "", err
	}
	var old string
	if err := s.db.QueryRowContext(ctx, `SELECT hash FROM password_credentials WHERE user_id = ?`, sess.User.ID).Scan(&old); err != nil {
		return "", err
	}
	if ok, err := s.matches(ctx, current, old); err != nil {
		return "", err
	} else if !ok {
		_ = s.audit(ctx, s.db, "password.change_failed", sess.User.ID, sess.User.ID, cl, "")
		return "", InputError("现在的密码不对")
	}
	if subtle.ConstantTimeCompare([]byte(current), []byte(next)) == 1 {
		return "", InputError("新密码不能和现在的一样")
	}
	if err := s.clearAttempts(ctx, key); err != nil {
		return "", err
	}
	hash, err := s.hash(ctx, next)
	if err != nil {
		return "", err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	now := s.now().Unix()
	// 带上旧哈希做条件：同时有两次修改时，只有一次成功。
	res, err := tx.ExecContext(ctx, `UPDATE password_credentials SET hash = ?, updated_at = ? WHERE user_id = ? AND hash = ?`, hash, now, sess.User.ID, old)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return "", InputError("密码刚刚被改过，请重新登录")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET revoked_at = ?, revoke_reason = 'password_changed' WHERE user_id = ? AND revoked_at IS NULL`, now, sess.User.ID); err != nil {
		return "", err
	}
	if err := s.audit(ctx, tx, "password.changed", sess.User.ID, sess.User.ID, cl, ""); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return s.StartSession(ctx, sess.User.ID, sess.Method, cl)
}

type execer interface {
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
}

// audit 只追加。detail 里不能放密码、令牌和密钥。
func (s *Service) audit(ctx context.Context, x execer, event string, actor, target int64, cl Client, detail string) error {
	null := func(id int64) any {
		if id == 0 {
			return nil
		}
		return id
	}
	_, err := x.ExecContext(ctx, `INSERT INTO auth_audit_logs (at, event, actor_user_id, target_user_id, ip, user_agent, detail) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		s.now().Unix(), event, null(actor), null(target), cl.IP, clip(cl.UserAgent, 300), detail)
	return err
}

// Cleanup 清掉过期的会话、失败计数和 180 天前的审计日志，每天跑一次。
func (s *Service) Cleanup(ctx context.Context) error {
	now := s.now()
	old := now.Add(-30 * 24 * time.Hour).Unix()
	for _, q := range []struct {
		sql string
		arg int64
	}{
		{`DELETE FROM sessions WHERE last_seen_at < ?`, old},
		{`DELETE FROM user_tokens WHERE expires_at < ?`, old},
		{`DELETE FROM auth_flows WHERE expires_at < ?`, now.Unix()},
		{`DELETE FROM login_throttles WHERE last_failed_at < ?`, now.Add(-forgetAfter).Unix()},
		{`DELETE FROM auth_audit_logs WHERE at < ?`, now.Add(-180 * 24 * time.Hour).Unix()},
	} {
		if _, err := s.db.ExecContext(ctx, q.sql, q.arg); err != nil {
			return err
		}
	}
	return nil
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "")
}
