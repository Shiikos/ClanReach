package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

// UserRow 是用户管理里的一行。
type UserRow struct {
	ID          int64
	Email, Name string
	Role        string
	RoleLabel   string
	Active      bool
	LastLoginAt time.Time
	Sessions    int
}

type Role struct{ Name, Label string }

// Invite 是还没用掉的邀请。
type Invite struct {
	ID                     string // 令牌哈希的 base64，只用来撤销
	Email, Name, RoleLabel string
	ExpiresAt              time.Time
}

type AuditRow struct {
	At                   time.Time
	Event, Actor, Target string
	IP, Detail           string
}

const (
	inviteTTL = 7 * 24 * time.Hour
	resetTTL  = 24 * time.Hour
)

var ErrBadLink = InputError("链接无效、已用过或已过期，请管理员重新生成")

func (s *Service) Roles(ctx context.Context) ([]Role, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name, label FROM roles ORDER BY is_system DESC, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Role
	for rows.Next() {
		var r Role
		if err := rows.Scan(&r.Name, &r.Label); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func unixOrZero(n sql.NullInt64) time.Time {
	if !n.Valid || n.Int64 == 0 {
		return time.Time{}
	}
	return time.Unix(n.Int64, 0)
}

func (s *Service) Users(ctx context.Context) ([]UserRow, error) {
	l := s.limits()
	now := s.now()
	rows, err := s.db.QueryContext(ctx, `SELECT u.id, u.email, u.name, u.role, r.label, u.status = 'active', u.last_login_at,
			(SELECT COUNT(*) FROM sessions s WHERE s.user_id = u.id AND s.revoked_at IS NULL AND s.last_seen_at > ? AND s.created_at > ?)
		FROM users u JOIN roles r ON r.name = u.role ORDER BY u.id`, now.Add(-l.Idle).Unix(), now.Add(-l.Max).Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserRow
	for rows.Next() {
		var u UserRow
		var last sql.NullInt64
		if err := rows.Scan(&u.ID, &u.Email, &u.Name, &u.Role, &u.RoleLabel, &u.Active, &last, &u.Sessions); err != nil {
			return nil, err
		}
		u.LastLoginAt = unixOrZero(last)
		out = append(out, u)
	}
	return out, rows.Err()
}

// UserByID 取一个启用中的用户，后台任务和 MCP 用。
func (s *Service) UserByID(ctx context.Context, id int64) (*User, error) {
	u, err := s.user(ctx, id)
	if err != nil {
		return nil, err
	}
	if u.Status != "active" {
		return nil, ErrNoSession
	}
	return u, nil
}

func newToken() (string, []byte, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, err
	}
	t := base64.RawURLEncoding.EncodeToString(raw)
	return t, hashToken(t), nil
}

func (s *Service) roleExists(ctx context.Context, role string) error {
	var ok bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM roles WHERE name = ?)`, role).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return InputError("没有这个角色")
	}
	return nil
}

func checkName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 80 {
		return "", InputError("请填姓名，最多 80 个字")
	}
	return name, nil
}

// CreateInvite 生成邀请令牌，7 天内有效，只能用一次。同一个邮箱以前没用掉的邀请作废。
func (s *Service) CreateInvite(ctx context.Context, by *User, name, email, role string, cl Client) (string, error) {
	email, err := NormalizeEmail(email)
	if err != nil {
		return "", err
	}
	if name, err = checkName(name); err != nil {
		return "", err
	}
	if err := s.roleExists(ctx, role); err != nil {
		return "", err
	}
	var used bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE email = ?)`, email).Scan(&used); err != nil {
		return "", err
	}
	if used {
		return "", InputError("这个邮箱已经有账号了")
	}
	token, h, err := newToken()
	if err != nil {
		return "", err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	now := s.now()
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_tokens WHERE kind = 'invite' AND email = ?`, email); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO user_tokens (token_hash, kind, email, name, role, created_by, created_at, expires_at) VALUES (?, 'invite', ?, ?, ?, ?, ?, ?)`,
		h, email, name, role, by.ID, now.Unix(), now.Add(inviteTTL).Unix()); err != nil {
		return "", err
	}
	if err := s.audit(ctx, tx, "user.invited", by.ID, 0, cl, email+" "+role); err != nil {
		return "", err
	}
	return token, tx.Commit()
}

func (s *Service) Invites(ctx context.Context) ([]Invite, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.token_hash, t.email, t.name, r.label, t.expires_at FROM user_tokens t JOIN roles r ON r.name = t.role
		WHERE t.kind = 'invite' AND t.used_at IS NULL AND t.expires_at > ? ORDER BY t.created_at`, s.now().Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Invite
	for rows.Next() {
		var i Invite
		var h []byte
		var exp int64
		if err := rows.Scan(&h, &i.Email, &i.Name, &i.RoleLabel, &exp); err != nil {
			return nil, err
		}
		i.ID, i.ExpiresAt = base64.RawURLEncoding.EncodeToString(h), time.Unix(exp, 0)
		out = append(out, i)
	}
	return out, rows.Err()
}

func (s *Service) RevokeInvite(ctx context.Context, by *User, id string, cl Client) error {
	h, err := base64.RawURLEncoding.DecodeString(id)
	if err != nil {
		return InputError("找不到这个邀请")
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM user_tokens WHERE token_hash = ? AND kind = 'invite' AND used_at IS NULL`, h)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return InputError("这个邀请已经用掉或撤销了")
	}
	return s.audit(ctx, s.db, "user.invite_revoked", by.ID, 0, cl, "")
}

// CreateReset 生成一次性的重置密码令牌，24 小时内有效。by 为 0 表示在服务器上用命令生成。
func (s *Service) CreateReset(ctx context.Context, by, userID int64, cl Client) (string, error) {
	var email string
	if err := s.db.QueryRowContext(ctx, `SELECT email FROM users WHERE id = ?`, userID).Scan(&email); errors.Is(err, sql.ErrNoRows) {
		return "", InputError("找不到这个用户")
	} else if err != nil {
		return "", err
	}
	token, h, err := newToken()
	if err != nil {
		return "", err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	now := s.now()
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_tokens WHERE kind = 'reset' AND user_id = ?`, userID); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO user_tokens (token_hash, kind, user_id, email, created_by, created_at, expires_at) VALUES (?, 'reset', ?, ?, ?, ?, ?)`,
		h, userID, email, by, now.Unix(), now.Add(resetTTL).Unix()); err != nil {
		return "", err
	}
	if err := s.audit(ctx, tx, "password.reset_link", by, userID, cl, ""); err != nil {
		return "", err
	}
	return token, tx.Commit()
}

// FindUserID 按邮箱找用户，服务器上的命令用。
func (s *Service) FindUserID(ctx context.Context, email string) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM users WHERE email = ?`, strings.ToLower(strings.TrimSpace(email))).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, InputError("没有用这个邮箱的用户")
	}
	return id, err
}

// LinkInfo 是邀请或重置链接对应的内容，页面用来显示。
type LinkInfo struct {
	Kind, Email, Name string
	userID            int64
	role              string
}

func (s *Service) CheckLink(ctx context.Context, token string) (*LinkInfo, error) {
	var l LinkInfo
	var uid sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT kind, email, name, user_id, role FROM user_tokens WHERE token_hash = ? AND used_at IS NULL AND expires_at > ?`,
		hashToken(token), s.now().Unix()).Scan(&l.Kind, &l.Email, &l.Name, &uid, &l.role)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrBadLink
	}
	l.userID = uid.Int64
	return &l, err
}

// UseLink 用掉邀请或重置链接：建账号或换密码，并直接登录。
func (s *Service) UseLink(ctx context.Context, token, name, pw string, cl Client) (string, error) {
	l, err := s.CheckLink(ctx, token)
	if err != nil {
		return "", err
	}
	if err := CheckNewPassword(pw); err != nil {
		return "", err
	}
	if l.Kind == "invite" {
		if name, err = checkName(name); err != nil {
			return "", err
		}
	}
	hash, err := s.hash(ctx, pw)
	if err != nil {
		return "", err
	}
	handle := make([]byte, 64)
	if _, err := rand.Read(handle); err != nil {
		return "", err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	now := s.now().Unix()
	res, err := tx.ExecContext(ctx, `UPDATE user_tokens SET used_at = ? WHERE token_hash = ? AND used_at IS NULL AND expires_at > ?`, now, hashToken(token), now)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return "", ErrBadLink
	}
	id := l.userID
	event := "password.reset"
	if l.Kind == "invite" {
		event = "user.joined"
		res, err := tx.ExecContext(ctx, `INSERT INTO users (email, name, role, webauthn_handle, created_at) VALUES (?, ?, ?, ?, ?) ON CONFLICT(email) DO NOTHING`, l.Email, name, l.role, handle, now)
		if err != nil {
			return "", err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return "", InputError("这个邮箱已经有账号了")
		}
		if id, err = res.LastInsertId(); err != nil {
			return "", err
		}
	} else if _, err := tx.ExecContext(ctx, `UPDATE sessions SET revoked_at = ?, revoke_reason = 'password_reset' WHERE user_id = ? AND revoked_at IS NULL`, now, id); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO password_credentials (user_id, hash, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET hash = excluded.hash, updated_at = excluded.updated_at`, id, hash, now); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM login_throttles WHERE account_hash = ?`, accountKey(l.Email)); err != nil {
		return "", err
	}
	if err := s.audit(ctx, tx, event, id, id, cl, ""); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	if _, err := s.UserByID(ctx, id); err != nil {
		return "", InputError("密码已改好，但这个账号被停用了，请联系管理员")
	}
	return s.StartSession(ctx, id, "password", cl)
}

// lastAdminGuard 拼在 UPDATE 后面：只剩一个启用的管理员时改不动他。判断和修改在同一条语句里。
const lastAdminGuard = ` AND NOT (role = 'admin' AND status = 'active' AND (SELECT COUNT(*) FROM users WHERE role = 'admin' AND status = 'active') <= 1)`

func (s *Service) changeUser(ctx context.Context, by *User, id int64, cl Client, event, detail, guardMsg, q string, args []any, revoke bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		var ok bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id = ?)`, id).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return InputError("找不到这个用户")
		}
		return InputError(guardMsg)
	}
	if revoke {
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET revoked_at = ?, revoke_reason = ? WHERE user_id = ? AND revoked_at IS NULL`, s.now().Unix(), event, id); err != nil {
			return err
		}
	}
	if err := s.audit(ctx, tx, event, by.ID, id, cl, detail); err != nil {
		return err
	}
	return tx.Commit()
}

// SetActive 启用或停用。停用后会话全部吊销，下一次点击就会被退出。
func (s *Service) SetActive(ctx context.Context, by *User, id int64, active bool, cl Client) error {
	if active {
		return s.changeUser(ctx, by, id, cl, "user.enabled", "", "", `UPDATE users SET status = 'active' WHERE id = ?`, []any{id}, false)
	}
	if by.ID == id {
		return InputError("不能停用自己")
	}
	return s.changeUser(ctx, by, id, cl, "user.disabled", "", "不能停用最后一个管理员", `UPDATE users SET status = 'disabled' WHERE id = ?`+lastAdminGuard, []any{id}, true)
}

func (s *Service) SetRole(ctx context.Context, by *User, id int64, role string, cl Client) error {
	if err := s.roleExists(ctx, role); err != nil {
		return err
	}
	guard := lastAdminGuard
	if role == RoleAdmin {
		guard = ""
	}
	return s.changeUser(ctx, by, id, cl, "user.role_changed", role, "不能把最后一个管理员改成别的角色", `UPDATE users SET role = ? WHERE id = ?`+guard, []any{role, id}, false)
}

// ForceLogout 让这个人在所有设备上退出。
func (s *Service) ForceLogout(ctx context.Context, by *User, id int64, cl Client) error {
	return s.changeUser(ctx, by, id, cl, "user.forced_logout", "", "", `UPDATE users SET status = status WHERE id = ?`, []any{id}, true)
}

// Verify 重新验证密码，之后 10 分钟内可以做敏感操作。
func (s *Service) Verify(ctx context.Context, sess *Session, pw string, cl Client) error {
	key := accountKey(sess.User.Email)
	if err := s.reserveAttempt(ctx, key); err != nil {
		return err
	}
	var hash string
	err := s.db.QueryRowContext(ctx, `SELECT hash FROM password_credentials WHERE user_id = ?`, sess.User.ID).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return InputError("你还没有设密码，请用 Passkey 验证，或退出后重新登录")
	}
	if err != nil {
		return err
	}
	if len(pw) > 256 {
		pw = ""
	}
	if ok, err := s.matches(ctx, pw, hash); err != nil {
		return err
	} else if !ok {
		_ = s.audit(ctx, s.db, "verify.failed", sess.User.ID, sess.User.ID, cl, "")
		return InputError("密码不对")
	}
	if err := s.clearAttempts(ctx, key); err != nil {
		return err
	}
	return s.markVerified(ctx, sess)
}

func (s *Service) markVerified(ctx context.Context, sess *Session) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET verified_at = ? WHERE token_hash = ?`, s.now().Unix(), sess.tokenHash)
	return err
}

// FreshFor 是验证过身份后，多久内可以做敏感操作。
const FreshFor = 10 * time.Minute

func (s *Service) IsFresh(sess *Session) bool { return s.now().Sub(sess.VerifiedAt) < FreshFor }

// ---- 给 AI 助手用的令牌，每人一个 ----

func (s *Service) NewAPIToken(ctx context.Context, u *User, cl Client) (string, error) {
	token, h, err := newToken()
	if err != nil {
		return "", err
	}
	token = "crmcp_" + token
	h = hashToken(token)
	if _, err := s.db.ExecContext(ctx, `INSERT INTO api_tokens (token_hash, user_id, created_at) VALUES (?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET token_hash = excluded.token_hash, created_at = excluded.created_at, last_used_at = NULL`, h, u.ID, s.now().Unix()); err != nil {
		return "", err
	}
	return token, s.audit(ctx, s.db, "api_token.created", u.ID, u.ID, cl, "")
}

func (s *Service) RevokeAPIToken(ctx context.Context, u *User, cl Client) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM api_tokens WHERE user_id = ?`, u.ID); err != nil {
		return err
	}
	return s.audit(ctx, s.db, "api_token.revoked", u.ID, u.ID, cl, "")
}

func (s *Service) HasAPIToken(ctx context.Context, userID int64) bool {
	var ok bool
	_ = s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM api_tokens WHERE user_id = ?)`, userID).Scan(&ok)
	return ok
}

// APIUser 返回令牌属于谁；人被停用后令牌也失效。
func (s *Service) APIUser(ctx context.Context, token string) (*User, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `UPDATE api_tokens SET last_used_at = ? WHERE token_hash = ? RETURNING user_id`, s.now().Unix(), hashToken(token)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoSession
	}
	if err != nil {
		return nil, err
	}
	return s.UserByID(ctx, id)
}

// AuditLog 返回最近的安全记录。
func (s *Service) AuditLog(ctx context.Context, limit int) ([]AuditRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT l.at, l.event, COALESCE(a.name, ''), COALESCE(t.name, ''), l.ip, l.detail
		FROM auth_audit_logs l LEFT JOIN users a ON a.id = l.actor_user_id LEFT JOIN users t ON t.id = l.target_user_id
		ORDER BY l.id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditRow
	for rows.Next() {
		var r AuditRow
		var at int64
		if err := rows.Scan(&at, &r.Event, &r.Actor, &r.Target, &r.IP, &r.Detail); err != nil {
			return nil, err
		}
		r.At = time.Unix(at, 0)
		out = append(out, r)
	}
	return out, rows.Err()
}

// Audit 给网页层记录安全事件，例如分配邮箱。
func (s *Service) Audit(ctx context.Context, event string, actor, target int64, cl Client, detail string) {
	_ = s.audit(ctx, s.db, event, actor, target, cl, detail)
}
