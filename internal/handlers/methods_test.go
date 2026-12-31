package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"clanreach/config"
)

func TestSSOSettings(t *testing.T) {
	s := newSite(t, &config.Config{WebAuthnRPID: "example.com"})
	ck := s.setup()
	body := `{"key":"abcdefghij","name":"测试源","kind":"oauth2","client_id":"cid","client_secret":"top-secret-value","auth_url":"https://idp.example/a","token_url":"https://idp.example/t","userinfo_url":"https://idp.example/u","subject_field":"id","enabled":true}`
	if code, d := s.json("POST", "/api/settings/sso", body, ck); code != 200 {
		t.Fatalf("%d %v", code, d)
	}
	page := s.do("GET", "/settings/sso", "", with(ck)).Body.String()
	if !strings.Contains(page, "/auth/oauth/abcdefghij/callback") || strings.Contains(page, "top-secret-value") {
		t.Error("设置页少了回调地址，或者带出了密钥")
	}
	login := s.do("GET", "/login", "", nil).Body.String()
	if !strings.Contains(login, "用 测试源 登录") || !strings.Contains(login, "用 Passkey 登录") {
		t.Error("登录页没有新的登录方式")
	}
	w := s.do("GET", "/auth/oauth/abcdefghij/start", "", nil)
	loc := w.Header().Get("Location")
	if w.Code != 303 || !strings.HasPrefix(loc, "https://idp.example/a?") || !strings.Contains(loc, "code_challenge_method=S256") {
		t.Errorf("跳转 %d %s", w.Code, loc)
	}
	if sc := w.Header().Get("Set-Cookie"); !strings.Contains(sc, "HttpOnly") || !strings.Contains(sc, "SameSite=Lax") {
		t.Errorf("Cookie %s", sc)
	}
	if loc := s.do("GET", "/auth/oauth/abcdefghij/callback?state=x&code=y", "", nil).Header().Get("Location"); loc != "/login?note=oauth_failed" {
		t.Errorf("假回调跳到 %s", loc)
	}
	// 换地址但不重填密钥：密钥不能发给新地址。
	moved := strings.Replace(strings.Replace(body, "idp.example/t", "evil.example/t", 1), "top-secret-value", "", 1)
	if code, _ := s.json("POST", "/api/settings/sso", moved, ck); code != 400 {
		t.Errorf("换地址得到 %d", code)
	}
	member, _ := s.join(ck, "Mia", "mia@example.com", "member")
	if code, _ := s.json("POST", "/api/settings/sso", body, member); code != 403 {
		t.Errorf("普通成员得到 %d", code)
	}
	if code, _ := s.json("POST", "/api/account/passkeys/begin", "", member); code != 200 {
		t.Errorf("成员添加 Passkey %d", code)
	}
	if out := s.do("GET", "/account", "", with(member)).Body.String(); !strings.Contains(out, "绑定 测试源") || !strings.Contains(out, "添加 Passkey") {
		t.Error("我的账号缺少登录方式")
	}
	if code, d := s.json("POST", "/api/settings/sso/abcdefghij/remove", "", ck); code != 200 {
		t.Errorf("删除 %d %v", code, d)
	}
}

func TestCheckRP(t *testing.T) {
	for _, c := range []struct {
		id, origins string
		ok          bool
	}{
		{"", "", true}, {"crm.example.com", "", true}, {"example.com", "https://crm.example.com, https://example.com", true}, {"localhost", "http://localhost:8080", true},
		{"example.com", "http://example.com", false}, {"example.com", "https://evil.test", false}, {"example.com", "https://badexample.com", false}, {"", "https://example.com", false}, {"https://example.com", "", false},
	} {
		if _, _, err := checkRP(c.id, c.origins); (err == nil) != c.ok {
			t.Errorf("%q %q: %v", c.id, c.origins, err)
		}
	}
}

// 从点按钮到登录进来，走一遍完整的跳转。
func TestOAuthRoundTrip(t *testing.T) {
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/t" {
			_, _ = w.Write([]byte(`{"access_token":"at","token_type":"Bearer"}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":7,"email":"alex@example.com"}`))
	}))
	defer idp.Close()
	s := newSite(t, &config.Config{})
	ck := s.setup()
	if code, d := s.json("POST", "/api/settings/sso", `{"key":"abcdefghij","name":"测试源","kind":"oauth2","client_id":"cid","client_secret":"x","auth_url":"`+idp.URL+`/a","token_url":"`+idp.URL+`/t","userinfo_url":"`+idp.URL+`/u","subject_field":"id","enabled":true}`, ck); code != 200 {
		t.Fatalf("%d %v", code, d)
	}
	back := func(loc string, flow, sess *http.Cookie) *httptest.ResponseRecorder {
		u, err := url.Parse(loc)
		if err != nil {
			t.Fatal(err)
		}
		return s.do("GET", "/auth/oauth/abcdefghij/callback?code=c&state="+url.QueryEscape(u.Query().Get("state")), "", func(r *http.Request) {
			r.AddCookie(flow)
			if sess != nil {
				r.AddCookie(sess)
			}
		})
	}
	w := s.do("GET", "/auth/oauth/abcdefghij/start", "", nil)
	if loc := back(w.Header().Get("Location"), w.Result().Cookies()[0], nil).Header().Get("Location"); loc != "/login?note=not_linked" {
		t.Fatalf("没绑定时跳到 %s", loc)
	}
	w = s.do("POST", "/api/account/oauth/abcdefghij/link", "", with(ck))
	var d struct{ URL string }
	_ = json.Unmarshal(w.Body.Bytes(), &d)
	if loc := back(d.URL, w.Result().Cookies()[0], ck).Header().Get("Location"); loc != "/account?note=linked" {
		t.Fatalf("绑定后跳到 %s", loc)
	}
	w = s.do("GET", "/auth/oauth/abcdefghij/start?next=/customers", "", nil)
	w = back(w.Header().Get("Location"), w.Result().Cookies()[0], nil)
	if w.Header().Get("Location") != "/customers" {
		t.Fatalf("登录后跳到 %s", w.Header().Get("Location"))
	}
	for _, c := range w.Result().Cookies() {
		if c.Value != "" && s.do("GET", "/account", "", with(c)).Code == 200 {
			return
		}
	}
	t.Fatal("没有登录进来")
}
