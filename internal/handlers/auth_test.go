package handlers

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"clanreach/config"
	"clanreach/internal/auth"
	"clanreach/internal/db"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

type site struct {
	t    *testing.T
	h    *Handler
	conn *sql.DB
	r    *gin.Engine
}

func newSite(t *testing.T, cfg *config.Config) *site {
	t.Helper()
	gin.SetMode(gin.TestMode)
	chdirToModuleRoot(t)
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	h := New(cfg, store.New(conn))
	svc, err := auth.New(conn)
	if err != nil {
		t.Fatal(err)
	}
	h.UseAuth(svc)
	tmpl, err := InitTemplates()
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	if err := r.SetTrustedProxies(cfg.TrustedProxies); err != nil {
		t.Fatal(err)
	}
	r.SetHTMLTemplate(tmpl)
	if err := h.Register(r); err != nil {
		t.Fatal(err)
	}
	return &site{t, h, conn, r}
}

func (s *site) do(method, path, body string, set func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if strings.HasPrefix(body, "{") {
		req.Header.Set("Content-Type", "application/json")
	} else if body != "" {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if set != nil {
		set(req)
	}
	w := httptest.NewRecorder()
	s.r.ServeHTTP(w, req)
	return w
}

var setupForm = url.Values{"name": {"Alex"}, "email": {"alex@example.com"}, "password": {"correct horse 1"}}.Encode()

// setup 注册管理员，返回登录 Cookie。
func (s *site) setup() *http.Cookie {
	s.t.Helper()
	w := s.do("POST", "/setup", setupForm, nil)
	if w.Code != http.StatusSeeOther || len(w.Result().Cookies()) != 1 {
		s.t.Fatalf("注册失败 %d %s", w.Code, w.Body)
	}
	return w.Result().Cookies()[0]
}

func with(ck *http.Cookie) func(*http.Request) {
	return func(r *http.Request) { r.AddCookie(ck) }
}

// 遍历全部接口：不登录时，除了白名单都进不去。
func TestEveryRouteNeedsLogin(t *testing.T) {
	s := newSite(t, &config.Config{})
	s.setup()
	allowed := map[string]bool{}
	for _, x := range []string{"GET /track/*token", "GET /c/:token", "GET /u/:token", "POST /u/:token", "GET /mcp", "POST /mcp", "GET /healthz",
		"GET /setup", "POST /setup", "GET /login", "POST /login", "GET /auth/oauth/:key/start", "GET /auth/oauth/:key/callback", "POST /auth/passkey/begin", "POST /auth/passkey/finish", "GET /invite", "POST /invite", "GET /reset", "POST /reset", "GET /static/*filepath", "HEAD /static/*filepath"} {
		allowed[x] = true
	}
	param := regexp.MustCompile(`[:*]\w+`)
	n := 0
	for _, x := range s.r.Routes() {
		if allowed[x.Method+" "+x.Path] {
			continue
		}
		n++
		path := param.ReplaceAllString(x.Path, "1")
		if w := s.do(x.Method, path, "", nil); w.Code != http.StatusUnauthorized {
			t.Errorf("%s %s 不登录返回 %d", x.Method, x.Path, w.Code)
		}
		if w := s.do(x.Method, path, "", with(&http.Cookie{Name: cookieName, Value: "forged"})); w.Code != http.StatusUnauthorized {
			t.Errorf("%s %s 假令牌返回 %d", x.Method, x.Path, w.Code)
		}
	}
	if n < 110 {
		t.Fatalf("只检查了 %d 个接口", n)
	}
	if w := s.do("GET", "/no-such-page", "", nil); w.Code != http.StatusUnauthorized {
		t.Errorf("不存在的地址返回 %d", w.Code)
	}
	if w := s.do("POST", "/mcp", "{}", nil); w.Code != http.StatusUnauthorized && w.Code != http.StatusForbidden {
		t.Errorf("没有令牌的 MCP 返回 %d", w.Code)
	}
}

func TestUndeclaredRouteFailsStartup(t *testing.T) {
	r := gin.New()
	r.GET("/oops", func(*gin.Context) {})
	if checkAccess(r, map[string]string{}) == nil {
		t.Fatal("没写访问方式的接口也通过了")
	}
}

func TestSetupFlow(t *testing.T) {
	s := newSite(t, &config.Config{})
	html := func(r *http.Request) { r.Header.Set("Accept", "text/html") }
	if w := s.do("GET", "/customers", "", html); w.Header().Get("Location") != "/setup" {
		t.Fatalf("没有用户时该去注册页，去了 %q", w.Header().Get("Location"))
	}
	if w := s.do("GET", "/setup", "", html); w.Code != 200 || !strings.Contains(w.Body.String(), "创建管理员账号") || !strings.Contains(w.Header().Get("Content-Security-Policy"), "script-src 'self'") {
		t.Fatal(w.Code)
	}
	if w := s.do("POST", "/setup", "name=A&email=a%40example.com&password=short", nil); w.Code != 400 || !strings.Contains(w.Body.String(), "至少 10 位") || strings.Contains(w.Body.String(), "short") {
		t.Fatal(w.Code, w.Body)
	}
	ck := s.setup()
	if !ck.HttpOnly || ck.SameSite != http.SameSiteLaxMode || ck.Path != "/" {
		t.Fatalf("%+v", ck)
	}
	for _, p := range []string{"/welcome", "/customers", "/settings"} {
		if w := s.do("GET", p, "", with(ck)); w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s 返回 %d", p, w.Code)
		}
	}
	// 注册完入口就关了。
	if w := s.do("GET", "/setup", "", nil); w.Header().Get("Location") != "/login" {
		t.Fatal(w.Code)
	}
	if w := s.do("POST", "/setup", setupForm, nil); w.Header().Get("Location") != "/login" || len(w.Result().Cookies()) != 0 {
		t.Fatal("还能再注册")
	}
	if w := s.do("GET", "/customers?q=a", "", html); w.Header().Get("Location") != "/login?next=%2Fcustomers%3Fq%3Da" {
		t.Fatal(w.Header().Get("Location"))
	}
}

func TestBootstrapToken(t *testing.T) {
	s := newSite(t, &config.Config{BootstrapToken: "tok"})
	if w := s.do("POST", "/setup", setupForm, nil); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w := s.do("POST", "/setup", setupForm+"&bootstrap_token=tok", nil); w.Code != 303 {
		t.Fatal(w.Code)
	}
}

func TestLoginLogoutPassword(t *testing.T) {
	s := newSite(t, &config.Config{})
	first := s.setup()
	bad := s.do("POST", "/login", `{"email":"alex@example.com","password":"nope nope nope"}`, nil)
	none := s.do("POST", "/login", `{"email":"nobody@example.com","password":"nope nope nope"}`, nil)
	if bad.Code != 401 || bad.Code != none.Code || bad.Body.String() != none.Body.String() {
		t.Fatalf("能看出账号在不在：%d %s / %d %s", bad.Code, bad.Body, none.Code, none.Body)
	}
	w := s.do("POST", "/login", `{"email":"alex@example.com","password":"correct horse 1","next":"//evil.example"}`, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"next":"/"`) {
		t.Fatal(w.Code, w.Body)
	}
	second := w.Result().Cookies()[0]
	w = s.do("POST", "/api/account/password", `{"current":"correct horse 1","new":"brand new pw 2"}`, with(second))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	third := w.Result().Cookies()[0]
	if s.do("GET", "/customers", "", with(first)).Code != 401 || s.do("GET", "/customers", "", with(third)).Code != 200 {
		t.Fatal("改密码后，别的浏览器没退出，或自己被退出了")
	}
	page := s.do("GET", "/account", "", with(third))
	if page.Code != 200 || !strings.Contains(page.Body.String(), "alex@example.com · 管理员") || !strings.Contains(page.Body.String(), "data-logout") {
		t.Fatal(page.Code, "我的账号页不对")
	}
	if w := s.do("GET", "/login?next=/replies", "", with(third)); w.Header().Get("Location") != "/replies" {
		t.Fatal("已登录的人打开登录页，应该直接进去")
	}
	if s.do("POST", "/logout", "", with(third)).Code != 200 || s.do("GET", "/customers", "", with(third)).Code != 401 {
		t.Fatal("退出后还能用")
	}
}

func TestIPLimit(t *testing.T) {
	s := newSite(t, &config.Config{})
	s.setup() // 用掉 1 次
	codes := map[int]int{}
	for i := range 14 {
		w := s.do("POST", "/login", `{"email":"u`+string(rune('a'+i))+`@example.com","password":"nope nope nope"}`, func(r *http.Request) {
			r.Header.Set("X-Forwarded-For", "203.0.113."+string(rune('1'+i%9))) // 没配置代理时，伪造的来源不算数
		})
		codes[w.Code]++
	}
	if codes[401] > 10 || codes[429] < 4 {
		t.Fatalf("%v", codes)
	}
}

func TestCrossSiteBlocked(t *testing.T) {
	s := newSite(t, &config.Config{})
	ck := s.setup()
	cross := func(r *http.Request) { r.AddCookie(ck); r.Header.Set("Sec-Fetch-Site", "cross-site") }
	if w := s.do("POST", "/settings", "smtp_host=evil", cross); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w := s.do("POST", "/u/unknown", "", cross); w.Code == 403 {
		t.Fatal("退订被拦了")
	}
	w := s.do("GET", "/api/phone/media/1/ws", "", func(r *http.Request) {
		r.AddCookie(ck)
		r.Header.Set("Upgrade", "websocket")
		r.Header.Set("Origin", "https://evil.example")
	})
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
}

func TestMemberPermissions(t *testing.T) {
	s := newSite(t, &config.Config{})
	ck := s.setup()
	if _, err := s.conn.Exec(`UPDATE users SET role = ?`, auth.RoleMember); err != nil {
		t.Fatal(err)
	}
	for _, x := range [][2]string{{"GET", "/settings"}, {"POST", "/settings"}, {"GET", "/logs"}, {"GET", "/api/customers/export"}, {"POST", "/api/customers/delete"}, {"POST", "/api/settings/mcp-token"}, {"DELETE", "/campaigns/1"}} {
		if w := s.do(x[0], x[1], "", with(ck)); w.Code != 403 {
			t.Errorf("成员 %s %s 返回 %d", x[0], x[1], w.Code)
		}
	}
	if w := s.do("GET", "/customers", "", with(ck)); w.Code != 200 {
		t.Errorf("成员看不了客户：%d", w.Code)
	}
}

func TestSecureCookie(t *testing.T) {
	s := newSite(t, &config.Config{TrustedProxies: []string{"192.0.2.0/24"}}) // httptest 的来源就是 192.0.2.1
	w := s.do("POST", "/setup", setupForm, func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "https") })
	ck := w.Result().Cookies()[0]
	if !ck.Secure || ck.Name != secureCookieName {
		t.Fatalf("%+v", ck)
	}
	s = newSite(t, &config.Config{})
	w = s.do("POST", "/setup", setupForm, func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "https") })
	if w.Result().Cookies()[0].Secure {
		t.Fatal("相信了没登记的代理")
	}
}

// 每个页面的左下角都要有当前登录的人，成员看不到「设置」。
func TestSidebarOnEveryPage(t *testing.T) {
	s := newSite(t, &config.Config{})
	ck := s.setup()
	_ = s.h.store.SetSetting("onboarding_done", "1")
	for _, p := range []string{"/", "/customers", "/campaigns", "/campaigns/new", "/replies", "/analytics", "/prospecting", "/guide", "/account", "/settings", "/logs", "/settings/duplicates"} {
		w := s.do("GET", p, "", with(ck))
		if w.Code != 200 || !strings.Contains(w.Body.String(), "<strong>Alex</strong>") || !strings.Contains(w.Body.String(), `href="/settings" class="nav-link`) {
			t.Errorf("%s 返回 %d，或左边菜单不对", p, w.Code)
		}
	}
	if _, err := s.conn.Exec(`UPDATE users SET role = 'member'`); err != nil {
		t.Fatal(err)
	}
	if w := s.do("GET", "/customers", "", with(ck)); strings.Contains(w.Body.String(), `href="/settings" class="nav-link`) {
		t.Error("成员看到了设置")
	}
}

func TestSecuritySettings(t *testing.T) {
	s := newSite(t, &config.Config{TrustedProxies: []string{"198.51.100.7"}})
	ck := s.setup()
	save := func(idle, days, proxies string) int {
		return s.do("POST", "/settings", url.Values{"security_present": {"1"}, "session_idle_hours": {idle}, "session_max_days": {days}, "trusted_proxies": {proxies}}.Encode(), with(ck)).Code
	}
	if save("0", "7", "") != 400 || save("12", "7", "nginx") != 400 {
		t.Fatal("填错了也能保存")
	}
	if save("2", "3", "192.0.2.1，10.0.0.0/8") != 303 {
		t.Fatal("没保存成功")
	}
	if l := s.h.auth.Limits(); l.Idle.Hours() != 2 || l.Max.Hours() != 72 {
		t.Fatalf("%+v", l)
	}
	// 经过两层代理，左边是访客伪造的，取第一个不是代理的。
	s.do("POST", "/login", `{"email":"x@example.com","password":"nope nope nope"}`, func(r *http.Request) {
		r.Header.Set("X-Forwarded-For", "1.2.3.4, 203.0.113.9, 10.0.0.5")
	})
	var ip string
	if err := s.conn.QueryRow(`SELECT ip FROM auth_audit_logs WHERE event = 'login.failed'`).Scan(&ip); err != nil || ip != "203.0.113.9" {
		t.Fatal(ip, err)
	}
	// 清空以后，环境变量里的初始值也不再用。
	if save("12", "7", "") != 303 || len(s.h.trustedProxies()) != 0 {
		t.Fatal("清不掉")
	}
}
