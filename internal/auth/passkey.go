package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

const (
	passkeyFlowTTL = 5 * time.Minute
	maxPasskeys    = 20
)

// RP 是 Passkey 绑定的域名和允许的网页来源。
type RP struct {
	ID      string
	Origins []string
	Name    string
}

func (r RP) webauthn() (*webauthn.WebAuthn, error) {
	to := webauthn.TimeoutConfig{Enforce: true, Timeout: passkeyFlowTTL, TimeoutUVD: passkeyFlowTTL}
	return webauthn.New(&webauthn.Config{RPID: r.ID, RPDisplayName: r.Name, RPOrigins: r.Origins,
		AttestationPreference:  protocol.PreferNoAttestation,
		AuthenticatorSelection: protocol.AuthenticatorSelection{ResidentKey: protocol.ResidentKeyRequirementPreferred, UserVerification: protocol.VerificationRequired},
		Timeouts:               webauthn.TimeoutsConfig{Login: to, Registration: to}})
}

// Check 看域名和来源是不是能用。
func (r RP) Check() error {
	if _, err := r.webauthn(); err != nil {
		return InputError("Passkey 的域名或网址不对：" + err.Error())
	}
	return nil
}

// Passkey 是「我的账号」里的一个 Passkey。
type Passkey struct {
	ID         int64
	Name       string
	Disabled   bool // 疑似被复制
	OtherSite  bool // 换过域名，在现在的网址上用不了
	CreatedAt  time.Time
	LastUsedAt time.Time
}

func (s *Service) Passkeys(ctx context.Context, userID int64, rpID string) ([]Passkey, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, disabled, rp_id != ?, created_at, last_used_at FROM webauthn_credentials WHERE user_id = ? ORDER BY id`, rpID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Passkey
	for rows.Next() {
		var p Passkey
		var at int64
		var used sql.NullInt64
		if err := rows.Scan(&p.ID, &p.Name, &p.Disabled, &p.OtherSite, &at, &used); err != nil {
			return nil, err
		}
		p.CreatedAt, p.LastUsedAt = time.Unix(at, 0), unixOrZero(used)
		out = append(out, p)
	}
	return out, rows.Err()
}

type waUser struct {
	id          int64
	handle      []byte
	email, name string
	creds       []webauthn.Credential
}

func (u *waUser) WebAuthnID() []byte                         { return u.handle }
func (u *waUser) WebAuthnName() string                       { return u.email }
func (u *waUser) WebAuthnDisplayName() string                { return u.name }
func (u *waUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }

// waUser 取启用中的用户和他在这个域名下能用的 Passkey。where 是 users 表的条件。
func (s *Service) waUser(ctx context.Context, rpID, where string, arg any) (*waUser, error) {
	var u waUser
	err := s.db.QueryRowContext(ctx, `SELECT id, webauthn_handle, email, name FROM users WHERE status = 'active' AND `+where, arg).Scan(&u.id, &u.handle, &u.email, &u.name)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT data FROM webauthn_credentials WHERE user_id = ? AND rp_id = ? AND disabled = 0`, u.id, rpID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		var c webauthn.Credential
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &c); err != nil {
			return nil, err
		}
		u.creds = append(u.creds, c)
	}
	return &u, rows.Err()
}

func (s *Service) savePasskeyFlow(ctx context.Context, kind string, userID int64, data any) (browser string, err error) {
	if browser, _, err = newToken(); err != nil {
		return "", err
	}
	return browser, s.putFlow(ctx, kind, browser, browser, userID, data, passkeyFlowTTL)
}

// BeginPasskey 开始添加 Passkey。
func (s *Service) BeginPasskey(ctx context.Context, sess *Session, rp RP) (opts any, browser string, err error) {
	w, err := rp.webauthn()
	if err != nil {
		return nil, "", err
	}
	u, err := s.waUser(ctx, rp.ID, "id = ?", sess.User.ID)
	if err != nil {
		return nil, "", err
	}
	if len(u.creds) >= maxPasskeys {
		return nil, "", InputError("Passkey 太多了，先删掉不用的")
	}
	var have []protocol.CredentialDescriptor
	for i := range u.creds {
		have = append(have, u.creds[i].Descriptor())
	}
	o, sd, err := w.BeginRegistration(u, webauthn.WithExclusions(have))
	if err != nil {
		return nil, "", err
	}
	browser, err = s.savePasskeyFlow(ctx, "passkey_add", u.id, sd)
	return o, browser, err
}

func checkPasskeyName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "Passkey"
	}
	if utf8.RuneCountInString(name) > 40 {
		return "", InputError("名称最多 40 个字")
	}
	return name, nil
}

// FinishPasskey 验证浏览器返回的结果并保存。
func (s *Service) FinishPasskey(ctx context.Context, sess *Session, rp RP, browser, name string, body []byte, cl Client) error {
	name, err := checkPasskeyName(name)
	if err != nil {
		return err
	}
	var sd webauthn.SessionData
	uid, err := s.takeFlow(ctx, "passkey_add", browser, browser, &sd)
	if err != nil {
		return err
	}
	if uid != sess.User.ID {
		return errFlowGone
	}
	w, err := rp.webauthn()
	if err != nil {
		return err
	}
	u, err := s.waUser(ctx, rp.ID, "id = ?", uid)
	if err != nil {
		return err
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(body)
	if err != nil {
		return passkeyFailed(err)
	}
	c, err := w.CreateCredential(u, sd, parsed)
	if err != nil {
		return passkeyFailed(err)
	}
	c.Attestation = webauthn.CredentialAttestation{} // 用不到，不存
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO webauthn_credentials (credential_id, user_id, name, data, rp_id, created_at) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT(credential_id) DO NOTHING`,
		c.ID, uid, name, string(raw), rp.ID, s.now().Unix())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return InputError("这个 Passkey 已经加过了")
	}
	return s.audit(ctx, s.db, "passkey.added", uid, uid, cl, name)
}

func passkeyFailed(err error) error {
	var pe *protocol.Error
	if errors.As(err, &pe) {
		log.Printf("[Auth] Passkey 验证没通过: %s %s", pe.Type, pe.Details)
	} else {
		log.Printf("[Auth] Passkey 验证没通过: %v", err)
	}
	return InputError("Passkey 没有通过验证，请再试一次")
}

type loginFlow struct {
	Session webauthn.SessionData
	UserID  int64 // 先填了邮箱时是谁；-1 表示没有这个人，后面一定失败
}

// BeginPasskeyLogin 开始用 Passkey 登录。email 为空时由设备自己选账号。
func (s *Service) BeginPasskeyLogin(ctx context.Context, rp RP, email string) (opts any, browser string, err error) {
	w, err := rp.webauthn()
	if err != nil {
		return nil, "", err
	}
	var f loginFlow
	var o *protocol.CredentialAssertion
	var sd *webauthn.SessionData
	uv := webauthn.WithUserVerification(protocol.VerificationRequired)
	if email = strings.ToLower(strings.TrimSpace(email)); email == "" {
		o, sd, err = w.BeginDiscoverableLogin(uv)
	} else {
		u, uerr := s.waUser(ctx, rp.ID, "email = ?", email)
		if uerr != nil && !errors.Is(uerr, sql.ErrNoRows) {
			return nil, "", uerr
		}
		if u != nil && len(u.creds) > 0 {
			f.UserID = u.id
		} else {
			// 没有这个账号或没有 Passkey 时，也返回一个固定的假编号，免得从这里看出谁有账号。
			fake, ferr := s.fakeCredential(ctx, email)
			if ferr != nil {
				return nil, "", ferr
			}
			f.UserID = -1
			u = &waUser{handle: fake, creds: []webauthn.Credential{{ID: fake}}}
		}
		var allow []protocol.CredentialDescriptor
		for _, c := range u.creds {
			allow = append(allow, protocol.CredentialDescriptor{Type: protocol.PublicKeyCredentialType, CredentialID: c.ID})
		}
		o, sd, err = w.BeginLogin(u, uv, webauthn.WithAllowedCredentials(allow))
	}
	if err != nil {
		return nil, "", err
	}
	f.Session = *sd
	browser, err = s.savePasskeyFlow(ctx, "passkey_login", 0, f)
	return o, browser, err
}

func (s *Service) fakeCredential(ctx context.Context, email string) ([]byte, error) {
	var key []byte
	if err := s.db.QueryRowContext(ctx, `SELECT webauthn_handle FROM users ORDER BY id LIMIT 1`).Scan(&key); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	m := hmac.New(sha256.New, append([]byte("fake-passkey:"), key...))
	m.Write([]byte(email))
	return m.Sum(nil), nil
}

var errPasskeyLogin = InputError("Passkey 登录没有成功，请再试一次或换一种方式")

// FinishPasskeyLogin 验证签名并登录。
func (s *Service) FinishPasskeyLogin(ctx context.Context, rp RP, browser string, body []byte, cl Client) (string, error) {
	var f loginFlow
	if _, err := s.takeFlow(ctx, "passkey_login", browser, browser, &f); err != nil {
		return "", err
	}
	uid, err := s.checkAssertion(ctx, rp, f, body, cl)
	if err != nil {
		var bad InputError
		if errors.As(err, &bad) {
			_ = s.audit(ctx, s.db, "passkey.failed", 0, max(uid, 0), cl, "")
			return "", errPasskeyLogin
		}
		return "", err
	}
	return s.StartSession(ctx, uid, "passkey", cl)
}

// checkAssertion 验证签名，返回是谁。验证失败返回 InputError。
func (s *Service) checkAssertion(ctx context.Context, rp RP, f loginFlow, body []byte, cl Client) (int64, error) {
	if f.UserID < 0 {
		return 0, errPasskeyLogin
	}
	w, err := rp.webauthn()
	if err != nil {
		return 0, err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(body)
	if err != nil {
		return f.UserID, passkeyFailed(err)
	}
	var u *waUser
	var c *webauthn.Credential
	if f.UserID > 0 {
		if u, err = s.waUser(ctx, rp.ID, "id = ?", f.UserID); err != nil {
			return f.UserID, passkeyFailed(err)
		}
		c, err = w.ValidateLogin(u, f.Session, parsed)
	} else {
		c, err = w.ValidateDiscoverableLogin(func(_, handle []byte) (webauthn.User, error) {
			var err error
			u, err = s.waUser(ctx, rp.ID, "webauthn_handle = ?", handle)
			return u, err
		}, f.Session, parsed)
	}
	if err != nil {
		if u != nil {
			return u.id, passkeyFailed(err)
		}
		return 0, passkeyFailed(err)
	}
	// 计数倒退，说明这个 Passkey 可能被复制了一份：停用它，不让登录。
	if c.Authenticator.CloneWarning {
		if _, err := s.db.ExecContext(ctx, `UPDATE webauthn_credentials SET disabled = 1 WHERE credential_id = ?`, c.ID); err != nil {
			return u.id, err
		}
		_ = s.audit(ctx, s.db, "passkey.cloned", 0, u.id, cl, "")
		return u.id, errPasskeyLogin
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return u.id, err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE webauthn_credentials SET data = ?, last_used_at = ? WHERE credential_id = ? AND user_id = ? AND disabled = 0`, string(raw), s.now().Unix(), c.ID, u.id)
	if err != nil {
		return u.id, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return u.id, errPasskeyLogin
	}
	return u.id, nil
}

// BeginPasskeyVerify、FinishPasskeyVerify 用 Passkey 确认是本人，代替输密码。
func (s *Service) BeginPasskeyVerify(ctx context.Context, sess *Session, rp RP) (opts any, browser string, err error) {
	w, err := rp.webauthn()
	if err != nil {
		return nil, "", err
	}
	u, err := s.waUser(ctx, rp.ID, "id = ?", sess.User.ID)
	if err != nil {
		return nil, "", err
	}
	if len(u.creds) == 0 {
		return nil, "", InputError("你还没有能用的 Passkey")
	}
	o, sd, err := w.BeginLogin(u, webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return nil, "", err
	}
	browser, err = s.savePasskeyFlow(ctx, "passkey_verify", u.id, loginFlow{*sd, u.id})
	return o, browser, err
}

func (s *Service) FinishPasskeyVerify(ctx context.Context, sess *Session, rp RP, browser string, body []byte, cl Client) error {
	var f loginFlow
	uid, err := s.takeFlow(ctx, "passkey_verify", browser, browser, &f)
	if err != nil {
		return err
	}
	if uid != sess.User.ID {
		return errFlowGone
	}
	if _, err := s.checkAssertion(ctx, rp, f, body, cl); err != nil {
		_ = s.audit(ctx, s.db, "verify.failed", uid, uid, cl, "passkey")
		return err
	}
	return s.markVerified(ctx, sess)
}

func (s *Service) RenamePasskey(ctx context.Context, sess *Session, id int64, name string) error {
	name, err := checkPasskeyName(name)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE webauthn_credentials SET name = ? WHERE id = ? AND user_id = ?`, name, id, sess.User.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return InputError("找不到这个 Passkey")
	}
	return nil
}

func (s *Service) RemovePasskey(ctx context.Context, sess *Session, id int64, rpID string, cl Client) error {
	return s.removeMethod(ctx, sess, rpID, cl, "passkey.removed", "", `DELETE FROM webauthn_credentials WHERE id = ? AND user_id = ?`, id, sess.User.ID)
}
