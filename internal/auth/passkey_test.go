package auth

import (
	"encoding/json"
	"errors"
	"testing"

	vw "github.com/descope/virtualwebauthn"
)

var testRP = RP{ID: "crm.example.com", Origins: []string{"https://crm.example.com"}, Name: "ClanReach"}

type device struct {
	t    *testing.T
	s    *Service
	rp   vw.RelyingParty
	auth vw.Authenticator
	cred vw.Credential
}

func newDevice(t *testing.T, s *Service) *device {
	return &device{t: t, s: s, rp: vw.RelyingParty{ID: testRP.ID, Name: testRP.Name, Origin: testRP.Origins[0]}, auth: vw.NewAuthenticator(), cred: vw.NewCredential(vw.KeyTypeEC2)}
}

func (d *device) add(sess *Session) error {
	d.t.Helper()
	o, b, err := d.s.BeginPasskey(ctx, sess, testRP)
	if err != nil {
		d.t.Fatal(err)
	}
	raw, _ := json.Marshal(o)
	ao, err := vw.ParseAttestationOptions(string(raw))
	if err != nil {
		d.t.Fatal(err)
	}
	return d.s.FinishPasskey(ctx, sess, testRP, b, "我的手机", []byte(vw.CreateAttestationResponse(d.rp, d.auth, d.cred, *ao)), Client{})
}

// sign 让设备签名，返回浏览器 Cookie 和结果。
func (d *device) sign(o any, err error) []byte {
	d.t.Helper()
	if err != nil {
		d.t.Fatal(err)
	}
	raw, _ := json.Marshal(o)
	ao, err := vw.ParseAssertionOptions(string(raw))
	if err != nil {
		d.t.Fatal(err)
	}
	d.cred.Counter++
	return []byte(vw.CreateAssertionResponse(d.rp, d.auth, d.cred, *ao))
}

func (d *device) login(email string) (string, error) {
	d.t.Helper()
	o, b, err := d.s.BeginPasskeyLogin(ctx, testRP, email)
	return d.s.FinishPasskeyLogin(ctx, testRP, b, d.sign(o, err), Client{})
}

func (d *device) ready() (*User, *Session) {
	d.t.Helper()
	u := admin(d.t, d.s)
	tok, _ := d.s.StartSession(ctx, u.ID, "password", Client{})
	sess, _ := d.s.Lookup(ctx, tok)
	w, err := d.s.waUser(ctx, testRP.ID, "id = ?", u.ID)
	if err != nil {
		d.t.Fatal(err)
	}
	d.auth.Options.UserHandle = w.handle
	return u, sess
}

func TestPasskey(t *testing.T) {
	s, conn := service(t)
	d := newDevice(t, s)
	u, sess := d.ready()
	if err := d.add(sess); err != nil {
		t.Fatal(err)
	}
	if d.add(sess) == nil {
		t.Fatal("同一个 Passkey 加了两次")
	}
	for _, email := range []string{"", "ALEX@example.com"} {
		tok, err := d.login(email)
		if err != nil {
			t.Fatalf("%q: %v", email, err)
		}
		if got, err := s.Lookup(ctx, tok); err != nil || got.User.ID != u.ID || got.Method != "passkey" {
			t.Fatalf("登录的人不对 %v", err)
		}
	}
	if _, err := d.login("nobody@example.com"); err == nil {
		t.Fatal("没有的账号能登录")
	}
	// 同一次挑战只能用一次，换浏览器也不行。
	o, b, err := s.BeginPasskeyLogin(ctx, testRP, "")
	body := d.sign(o, err)
	if _, err := s.FinishPasskeyLogin(ctx, testRP, "other", body, Client{}); err == nil {
		t.Fatal("换浏览器能用")
	}
	if _, err := s.FinishPasskeyLogin(ctx, testRP, b, body, Client{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishPasskeyLogin(ctx, testRP, b, body, Client{}); err == nil {
		t.Fatal("挑战能用两次")
	}
	// 用来确认身份。
	o, b, err = s.BeginPasskeyVerify(ctx, sess, testRP)
	if err := s.FinishPasskeyVerify(ctx, sess, testRP, b, d.sign(o, err), Client{}); err != nil {
		t.Fatal(err)
	}
	// 登录用的挑战不能拿来确认身份。
	o, b, err = s.BeginPasskeyLogin(ctx, testRP, "")
	if s.FinishPasskeyVerify(ctx, sess, testRP, b, d.sign(o, err), Client{}) == nil {
		t.Fatal("两种挑战混用了")
	}
	// 有 Passkey 就能移除密码，然后最后一个 Passkey 删不掉。
	if err := s.RemovePassword(ctx, sess, testRP.ID, Client{}); err != nil {
		t.Fatal(err)
	}
	if err := s.RemovePasskey(ctx, sess, 1, testRP.ID, Client{}); !errors.Is(err, errLastMethod) {
		t.Fatalf("最后一个被删 %v", err)
	}
	if err := s.RenamePasskey(ctx, sess, 1, "新名字"); err != nil {
		t.Fatal(err)
	}
	if ks, err := s.Passkeys(ctx, u.ID, testRP.ID); err != nil || len(ks) != 1 || ks[0].Name != "新名字" || ks[0].LastUsedAt.IsZero() {
		t.Fatalf("%+v %v", ks, err)
	}
	if _, err := conn.Exec(`UPDATE users SET status = 'disabled'`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.login(""); err == nil {
		t.Fatal("停用的人能登录")
	}
}

func TestPasskeyRejects(t *testing.T) {
	s, conn := service(t)
	d := newDevice(t, s)
	_, sess := d.ready()
	d.auth.Options.UserNotVerified = true
	if d.add(sess) == nil {
		t.Fatal("没验证指纹也能添加")
	}
	d.auth.Options.UserNotVerified = false
	if err := d.add(sess); err != nil {
		t.Fatal(err)
	}
	bad := func(name string, change, undo func()) {
		change()
		if _, err := d.login(""); err == nil {
			t.Errorf("%s：应该被拒绝", name)
		}
		undo()
	}
	bad("没验证指纹", func() { d.auth.Options.UserNotVerified = true }, func() { d.auth.Options.UserNotVerified = false })
	bad("假网站", func() { d.rp.Origin = "https://crm.example.com.evil.test" }, func() { d.rp.Origin = testRP.Origins[0] })
	bad("别的域名", func() { d.rp.ID = "evil.test" }, func() { d.rp.ID = testRP.ID })
	key := d.cred.Key
	bad("别的密钥", func() { d.cred.Key = vw.NewCredential(vw.KeyTypeEC2).Key }, func() { d.cred.Key = key })
	if _, err := d.login(""); err != nil {
		t.Fatalf("正常的也失败 %v", err)
	}
	// 计数倒退：停用，之后计数正常也不能再用。
	d.cred.Counter = 1
	if _, err := d.login(""); err == nil {
		t.Fatal("计数倒退能登录")
	}
	d.cred.Counter = 100
	if _, err := d.login(""); err == nil {
		t.Fatal("停用的 Passkey 能登录")
	}
	if n := count(t, conn, `SELECT COUNT(*) FROM auth_audit_logs WHERE event = 'passkey.cloned'`); n != 1 {
		t.Fatalf("记录 %d 条", n)
	}
}

// 很多设备的计数一直是 0，要能正常用。
func TestPasskeyZeroCounter(t *testing.T) {
	s, _ := service(t)
	d := newDevice(t, s)
	_, sess := d.ready()
	if err := d.add(sess); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		o, b, err := s.BeginPasskeyLogin(ctx, testRP, "")
		d.cred.Counter = ^uint32(0) // sign 会加 1，变回 0
		if _, err := s.FinishPasskeyLogin(ctx, testRP, b, d.sign(o, err), Client{}); err != nil {
			t.Fatal(err)
		}
	}
}
