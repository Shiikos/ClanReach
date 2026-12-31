package auth

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// fakeIDP 是一个最小的身份源，按 PKCE 检查授权码。
type fakeIDP struct {
	*httptest.Server
	key       *rsa.PrivateKey
	challenge string
	claims    map[string]any // 覆盖 id_token 里的内容
	exchanged int
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func newIDP(t *testing.T) *fakeIDP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeIDP{key: key, claims: map[string]any{}}
	out := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		out(w, map[string]any{"issuer": f.URL, "authorization_endpoint": f.URL + "/authorize", "token_endpoint": f.URL + "/token", "jwks_uri": f.URL + "/keys",
			"id_token_signing_alg_values_supported": []string{"RS256"}})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, _ *http.Request) {
		out(w, map[string]any{"keys": []any{map[string]any{"kty": "RSA", "alg": "RS256", "use": "sig", "kid": "k", "n": b64(key.N.Bytes()), "e": b64(big.NewInt(int64(key.E)).Bytes())}}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		f.exchanged++
		sum := sha256.Sum256([]byte(r.FormValue("code_verifier")))
		if r.FormValue("code") != "good" || b64(sum[:]) != f.challenge {
			w.WriteHeader(400)
			out(w, map[string]any{"error": "invalid_grant", "error_description": "secret-detail"})
			return
		}
		c := map[string]any{"iss": f.URL, "aud": "client", "sub": "u-1", "email": "alex@example.com", "exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix()}
		for k, v := range f.claims {
			c[k] = v
		}
		h, _ := json.Marshal(map[string]any{"alg": "RS256", "kid": "k"})
		p, _ := json.Marshal(c)
		msg := b64(h) + "." + b64(p)
		d := sha256.Sum256([]byte(msg))
		sig, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, d[:])
		out(w, map[string]any{"access_token": "at", "token_type": "Bearer", "id_token": msg + "." + b64(sig)})
	})
	mux.HandleFunc("/user", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer at" {
			w.WriteHeader(401)
			return
		}
		_, _ = w.Write([]byte(`{"data":{"id":12345678901234567890,"mail":"x@example.com"}}`))
	})
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	return f
}

func addProvider(t *testing.T, conn *sql.DB, p *Provider) *Provider {
	t.Helper()
	p.Key, p.Name, p.ClientID, p.ClientSecret, p.Enabled = "key"+p.Kind, "测试源", "client", "sec", true
	if err := conn.QueryRow(`INSERT INTO oauth_providers (key, name, kind, client_id) VALUES (?, ?, ?, ?) RETURNING id`, p.Key, p.Name, p.Kind, p.ClientID).Scan(&p.ID); err != nil {
		t.Fatal(err)
	}
	return p
}

// start 发起一次并返回对方会带回来的参数。
func (f *fakeIDP) start(t *testing.T, s *Service, p *Provider, linkTo int64) (url.Values, string) {
	t.Helper()
	target, browser, err := s.StartOAuth(ctx, p, "https://crm.example.com/cb", "/x", linkTo)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(target)
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("state") == "" || p.Kind == KindOIDC && q.Get("nonce") == "" || q.Get("response_type") != "code" {
		t.Fatalf("授权网址不对 %s", target)
	}
	f.challenge = q.Get("code_challenge")
	f.claims["nonce"] = q.Get("nonce")
	return url.Values{"state": {q.Get("state")}, "code": {"good"}}, browser
}

func TestOIDCLinkAndLogin(t *testing.T) {
	s, conn := service(t)
	u := admin(t, s)
	f := newIDP(t)
	p := addProvider(t, conn, &Provider{Kind: KindOIDC, Issuer: f.URL})
	if err := p.Check(ctx); err != nil {
		t.Fatal(err)
	}
	tok, _ := s.StartSession(ctx, u.ID, "password", Client{})
	sess, _ := s.Lookup(ctx, tok)

	// 邮箱和管理员一样，但没绑定：不能登录，也不能自动合并。
	q, b := f.start(t, s, p, 0)
	if _, _, err := s.FinishOAuth(ctx, p, q, b, nil, Client{}); !errors.Is(err, ErrNotLinked) {
		t.Fatalf("没绑定却得到 %v", err)
	}
	if n := count(t, conn, `SELECT COUNT(*) FROM oauth_identities`); n != 0 {
		t.Fatal("自动绑定了")
	}
	// 绑定时登录的人换了、没登录都不行。
	q, b = f.start(t, s, p, u.ID)
	if _, linking, err := s.FinishOAuth(ctx, p, q, b, nil, Client{}); err == nil || !linking {
		t.Fatal("没登录也能绑定")
	}
	q, b = f.start(t, s, p, u.ID)
	if r, _, err := s.FinishOAuth(ctx, p, q, b, sess, Client{}); err != nil || !r.Linked {
		t.Fatal(err)
	}
	q, b = f.start(t, s, p, u.ID)
	if _, _, err := s.FinishOAuth(ctx, p, q, b, sess, Client{}); err == nil {
		t.Fatal("同一个账号能绑定两次")
	}
	q, b = f.start(t, s, p, 0)
	r, _, err := s.FinishOAuth(ctx, p, q, b, nil, Client{})
	if err != nil || r.Next != "/x" {
		t.Fatal(err)
	}
	if got, err := s.Lookup(ctx, r.Token); err != nil || got.User.ID != u.ID || got.Method != "oauth" {
		t.Fatalf("登录的人不对 %v", err)
	}
	// 同一个 state 用第二次。
	n := f.exchanged
	if _, _, err := s.FinishOAuth(ctx, p, q, b, nil, Client{}); err == nil || f.exchanged != n {
		t.Fatal("state 能用两次")
	}
	if _, err := conn.Exec(`UPDATE users SET status = 'disabled'`); err != nil {
		t.Fatal(err)
	}
	q, b = f.start(t, s, p, 0)
	if _, _, err := s.FinishOAuth(ctx, p, q, b, nil, Client{}); err == nil {
		t.Fatal("停用的人能登录")
	}
}

func TestOAuthRejects(t *testing.T) {
	s, conn := service(t)
	u := admin(t, s)
	f := newIDP(t)
	p := addProvider(t, conn, &Provider{Kind: KindOIDC, Issuer: f.URL})
	if _, err := conn.Exec(`INSERT INTO oauth_identities (provider_id, subject, user_id, created_at) VALUES (?, 'u-1', ?, 0)`, p.ID, u.ID); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(q url.Values, b *string){
		"换了浏览器":     func(_ url.Values, b *string) { *b = "other" },
		"没有 Cookie": func(_ url.Values, b *string) { *b = "" },
		"state 不对":  func(q url.Values, _ *string) { q.Set("state", "x") },
		"nonce 不对":  func(url.Values, *string) { f.claims["nonce"] = "x" },
		"nonce 没有":  func(url.Values, *string) { delete(f.claims, "nonce") },
		"aud 不对":    func(url.Values, *string) { f.claims["aud"] = "other" },
		"iss 不对":    func(url.Values, *string) { f.claims["iss"] = "https://evil.example" },
		"过期":        func(url.Values, *string) { f.claims["exp"] = time.Now().Add(-time.Hour).Unix() },
		"PKCE 不对":   func(url.Values, *string) { f.challenge = "x" },
		"对方报错":      func(q url.Values, _ *string) { q.Set("error", "access_denied") },
		"iss 参数不对":  func(q url.Values, _ *string) { q.Set("iss", "https://evil.example") },
		"等太久":       func(url.Values, *string) { s.now = func() time.Time { return time.Now().Add(11 * time.Minute) } },
	} {
		f.claims, s.now = map[string]any{}, time.Now
		q, b := f.start(t, s, p, 0)
		change(q, &b)
		if r, _, err := s.FinishOAuth(ctx, p, q, b, nil, Client{}); err == nil || r.Token != "" {
			t.Errorf("%s：应该被拒绝", name)
		} else if strings.Contains(err.Error(), "secret-detail") {
			t.Errorf("%s：错误里带了对方的内容", name)
		}
	}
	if n := count(t, conn, `SELECT COUNT(*) FROM auth_audit_logs WHERE detail LIKE '%secret-detail%'`); n != 0 {
		t.Error("记录里带了对方返回的内容")
	}
	f.claims, s.now = map[string]any{}, time.Now
	q, b := f.start(t, s, p, 0)
	if _, _, err := s.FinishOAuth(ctx, p, q, b, nil, Client{}); err != nil {
		t.Fatalf("正常的也失败了 %v", err)
	}
}

func TestPlainOAuth2(t *testing.T) {
	s, conn := service(t)
	u := admin(t, s)
	f := newIDP(t)
	p := addProvider(t, conn, &Provider{Kind: KindOAuth2, AuthURL: f.URL + "/authorize", TokenURL: f.URL + "/token", UserinfoURL: f.URL + "/user", SubjectField: "data.id", EmailField: "data.mail"})
	if err := p.Check(ctx); err != nil {
		t.Fatal(err)
	}
	tok, _ := s.StartSession(ctx, u.ID, "password", Client{})
	sess, _ := s.Lookup(ctx, tok)
	q, b := f.start(t, s, p, u.ID)
	if _, _, err := s.FinishOAuth(ctx, p, q, b, sess, Client{}); err != nil {
		t.Fatal(err)
	}
	var sub, mail string
	if err := conn.QueryRow(`SELECT subject, email FROM oauth_identities`).Scan(&sub, &mail); err != nil || sub != "12345678901234567890" || mail != "x@example.com" {
		t.Fatalf("%q %q %v", sub, mail, err)
	}
	for _, bad := range []string{"http://example.com/x", "file:///etc/passwd", "https://a:b@example.com", ""} {
		q := *p
		q.TokenURL = bad
		if q.Check(ctx) == nil {
			t.Errorf("%q 应该被拒绝", bad)
		}
	}
}

func TestLastMethodStays(t *testing.T) {
	s, conn := service(t)
	u := admin(t, s)
	p := addProvider(t, conn, &Provider{Kind: KindOAuth2})
	tok, _ := s.StartSession(ctx, u.ID, "password", Client{})
	sess, _ := s.Lookup(ctx, tok)
	if err := s.RemovePassword(ctx, sess, "x", Client{}); !errors.Is(err, errLastMethod) {
		t.Fatalf("最后一个登录方式被移除 %v", err)
	}
	link := func() {
		if _, err := conn.Exec(`INSERT INTO oauth_identities (provider_id, subject, user_id, created_at) VALUES (?, 'a', ?, 0)`, p.ID, u.ID); err != nil {
			t.Fatal(err)
		}
	}
	link()
	if err := s.RemovePassword(ctx, sess, "x", Client{}); err != nil {
		t.Fatal(err)
	}
	if err := s.Unlink(ctx, sess, 1, "x", Client{}); !errors.Is(err, errLastMethod) {
		t.Fatalf("最后一个第三方账号被解绑 %v", err)
	}
	disable := func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE oauth_providers SET enabled = 0`)
		return err
	}
	if err := s.WithoutProvider(ctx, p.ID, "x", disable); err == nil {
		t.Fatal("停用后有人登录不了")
	}
	// 没有密码的人可以重新设一个，之后就能解绑。
	if tok, err := s.ChangePassword(ctx, sess, "", "brand new pass", Client{}); err != nil || tok == "" {
		t.Fatal(err)
	}
	if err := s.Unlink(ctx, sess, 1, "x", Client{}); err != nil {
		t.Fatal(err)
	}
	if err := s.WithoutProvider(ctx, p.ID, "x", disable); err != nil {
		t.Fatal(err)
	}
}
