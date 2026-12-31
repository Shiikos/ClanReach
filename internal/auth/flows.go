package auth

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// 跳去第三方登录、等 Passkey 签名时，中间状态存在服务端，浏览器只拿到随机值。用一次就删。

var errFlowGone = InputError("这次操作已过期或已经用过，请重新开始")

// putFlow 存一次流程。id 用来找到它，browser 是只在发起的浏览器 Cookie 里的随机值。
func (s *Service) putFlow(ctx context.Context, kind, id, browser string, userID int64, data any, ttl time.Duration) error {
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO auth_flows (id_hash, kind, browser_hash, user_id, data, expires_at) VALUES (?, ?, ?, NULLIF(?, 0), ?, ?)`,
		hashToken(id), kind, hashToken(browser), userID, string(b), s.now().Add(ttl).Unix())
	return err
}

// takeFlow 取出并删掉。换了浏览器、过期、第二次来都拿不到。
func (s *Service) takeFlow(ctx context.Context, kind, id, browser string, data any) (userID int64, err error) {
	var bh []byte
	var uid sql.NullInt64
	var raw string
	var exp int64
	err = s.db.QueryRowContext(ctx, `DELETE FROM auth_flows WHERE id_hash = ? AND kind = ? RETURNING browser_hash, user_id, data, expires_at`, hashToken(id), kind).Scan(&bh, &uid, &raw, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errFlowGone
	}
	if err != nil {
		return 0, err
	}
	if browser == "" || subtle.ConstantTimeCompare(bh, hashToken(browser)) != 1 || s.now().Unix() >= exp {
		return 0, errFlowGone
	}
	return uid.Int64, json.Unmarshal([]byte(raw), data)
}

// ---- 登录方式 ----

const methodCount = `((SELECT COUNT(*) FROM password_credentials WHERE user_id = u.id)
	+ (SELECT COUNT(*) FROM oauth_identities i JOIN oauth_providers p ON p.id = i.provider_id AND p.enabled = 1 WHERE i.user_id = u.id)
	+ (SELECT COUNT(*) FROM webauthn_credentials w WHERE w.user_id = u.id AND w.disabled = 0 AND w.rp_id = ?))`

var errLastMethod = InputError("这是你最后一个能用的登录方式，先加一个别的再移除")

// removeMethod 删一个登录方式。删和数剩下几个在同一个事务里，两个窗口同时删也不会都删掉。
func (s *Service) removeMethod(ctx context.Context, sess *Session, rpID string, cl Client, event, detail, q string, args ...any) error {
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
		return InputError("找不到这个登录方式，可能已经移除了")
	}
	var left int
	if err := tx.QueryRowContext(ctx, `SELECT `+methodCount+` FROM users u WHERE u.id = ?`, rpID, sess.User.ID).Scan(&left); err != nil {
		return err
	}
	if left == 0 {
		return errLastMethod
	}
	if err := s.audit(ctx, tx, event, sess.User.ID, sess.User.ID, cl, detail); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) HasPassword(ctx context.Context, userID int64) (bool, error) {
	var ok bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM password_credentials WHERE user_id = ?)`, userID).Scan(&ok)
	return ok, err
}

// RemovePassword 去掉密码，以后只用 Passkey 或第三方账号登录。
func (s *Service) RemovePassword(ctx context.Context, sess *Session, rpID string, cl Client) error {
	return s.removeMethod(ctx, sess, rpID, cl, "password.removed", "", `DELETE FROM password_credentials WHERE user_id = ?`, sess.User.ID)
}

// setFirstPassword 给没有密码的人设密码，要先确认过身份。
func (s *Service) setFirstPassword(ctx context.Context, sess *Session, next string, cl Client) (string, error) {
	if !s.IsFresh(sess) {
		return "", InputError("请退出后重新登录，再设密码")
	}
	hash, err := s.hash(ctx, next)
	if err != nil {
		return "", err
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO password_credentials (user_id, hash, updated_at) VALUES (?, ?, ?) ON CONFLICT(user_id) DO NOTHING`, sess.User.ID, hash, s.now().Unix())
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return "", InputError("密码刚刚被设过，请刷新页面")
	}
	if err := s.audit(ctx, s.db, "password.changed", sess.User.ID, sess.User.ID, cl, ""); err != nil {
		return "", err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE sessions SET revoked_at = ?, revoke_reason = 'password_changed' WHERE user_id = ? AND revoked_at IS NULL`, s.now().Unix(), sess.User.ID); err != nil {
		return "", err
	}
	return s.StartSession(ctx, sess.User.ID, sess.Method, cl)
}
