package handlers

import (
	"bufio"
	"bytes"
	"encoding/json"
	"html"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"clanreach/config"
	"clanreach/internal/db"
	"clanreach/internal/models"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

// fakeHiDeck 模拟 HiDeck 的几个电话接口，记下收到的请求。
type fakeHiDeck struct {
	mu        sync.Mutex
	logins    int
	token     string
	calls     []map[string]string // 收到的拨号请求
	leases    []string
	lastAuth  string
	lastPath  string
	expireNow bool // 下一次请求返回 401（模拟令牌过期）
	history   string
}

func (f *fakeHiDeck) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.lastPath = r.URL.Path + "?" + r.URL.RawQuery
		if r.URL.Path == "/api/auth/login" {
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in["username"] != "admin" || in["password"] != "pw" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, `{"message":"bad"}`)
				return
			}
			f.logins++
			f.token = "tok" + strings.Repeat("x", f.logins)
			_, _ = io.WriteString(w, `{"token":"`+f.token+`","credential":{}}`)
			return
		}
		f.lastAuth = r.Header.Get("Authorization")
		if f.expireNow || f.lastAuth != "Bearer "+f.token {
			f.expireNow = false
			f.token = "expired"
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"code":"unauthorized","message":"未授权"}`)
			return
		}
		switch {
		case strings.EqualFold(r.Header.Get("Upgrade"), "websocket"):
			// 模拟 WebSocket：回 101，然后把收到的字节原样发回去。
			hj, _ := w.(http.Hijacker)
			conn, buf, err := hj.Hijack()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_, _ = buf.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
				_ = buf.Flush()
				p := make([]byte, 64)
				n, _ := buf.Read(p)
				_, _ = conn.Write(p[:n])
			}()
		case r.URL.Path == "/api/phone/devices":
			_, _ = io.WriteString(w, `{"devices":[{"id":"enx1","name":"EC20"}]}`)
		case r.URL.Path == "/api/phone/media" && r.Method == http.MethodPost:
			_, _ = io.WriteString(w, `{"media_id":"m1","lease":"L1"}`)
		case r.URL.Path == "/api/phone/calls" && r.Method == http.MethodPost:
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			f.calls = append(f.calls, in)
			f.leases = append(f.leases, r.Header.Get("X-Phone-Lease"))
			_, _ = io.WriteString(w, `{"call_id":"c1","device_id":"enx1","status":"calling","peer":"`+in["callee"]+`"}`)
		case r.URL.Path == "/api/phone/history":
			_, _ = io.WriteString(w, f.history)
		default:
			// 声音通道等：把收到的头回显出来，方便检查转发时带了什么。
			_ = json.NewEncoder(w).Encode(map[string]string{"auth": r.Header.Get("Authorization"), "cookie": r.Header.Get("Cookie"), "path": f.lastPath})
		}
	})
}

func testPhoneHandler(t *testing.T, cfg *config.Config) (*Handler, *store.Store, *fakeHiDeck, *gin.Engine) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	f := &fakeHiDeck{history: `{"records":[]}`}
	srv := httptest.NewServer(f.handler())
	t.Cleanup(srv.Close)
	conn, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { conn.Close() })
	st := store.New(conn)
	cfg.HiDeckURL, cfg.HiDeckUser, cfg.HiDeckPassword = srv.URL, "admin", "pw"
	h := New(cfg, st)
	r := gin.New()
	r.GET("/api/phone/config", h.PhoneConfig)
	r.POST("/api/phone/media", h.PhoneCreateMedia)
	r.GET("/api/phone/media/:id/ws", h.PhoneMediaWS)
	r.POST("/api/phone/calls", h.PhoneStartCall)
	r.POST("/api/phone/calls/:id/dtmf", h.PhoneDTMF)
	r.POST("/api/phone/logs/:id/sync", h.PhoneSyncLog)
	return h, st, f, r
}

func doJSON(r http.Handler, method, url, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, url, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestPhoneOffWithoutConfig(t *testing.T) {
	gin.SetMode(gin.TestMode)
	conn, _ := db.Open(":memory:")
	defer conn.Close()
	h := New(&config.Config{}, store.New(conn))
	r := gin.New()
	r.POST("/api/phone/calls", h.PhoneStartCall)
	w := doJSON(r, http.MethodPost, "/api/phone/calls", `{"number":"2135550101","media_id":"m","lease":"l"}`)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d %s", w.Code, w.Body.String())
	}
}

// 测试环境白名单空着：一个号码都不许拨，也不能去找 HiDeck 拨号。
func TestPhoneTestModeBlocksWithoutAllowlist(t *testing.T) {
	_, st, f, r := testPhoneHandler(t, &config.Config{TestRedirectAllMailTo: "et@example.com"})
	w := doJSON(r, http.MethodPost, "/api/phone/calls", `{"number":"(213) 555-0101","dial_code":"1","media_id":"m1","lease":"L1"}`)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "白名单") {
		t.Fatalf("status %d %s", w.Code, w.Body.String())
	}
	if len(f.calls) != 0 {
		t.Fatalf("blocked number reached HiDeck: %v", f.calls)
	}
	if logs, _ := st.UnfinishedCallLogs(10); len(logs) != 0 {
		t.Fatalf("blocked call should not be logged: %v", logs)
	}
}

// 白名单里的号码可以拨：号码整理成 +1…，带上 lease，记一条通话记录。
func TestPhoneAllowlistedCallIsPlacedAndLogged(t *testing.T) {
	_, st, f, r := testPhoneHandler(t, &config.Config{TestRedirectAllMailTo: "et@example.com", HiDeckTestAllowlist: "+1 213-555-0101"})
	aid, err := st.CreateAccount(&models.Account{DisplayName: "Smith Jewelers", Country: "USA"})
	if err != nil {
		t.Fatal(err)
	}
	body := `{"account_id":` + itoa(aid) + `,"label":"Ann","number":"213-555-0101","media_id":"m1","lease":"L1"}`
	w := doJSON(r, http.MethodPost, "/api/phone/calls", body)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d %s", w.Code, w.Body.String())
	}
	if len(f.calls) != 1 || f.calls[0]["callee"] != "+12135550101" || f.calls[0]["device_id"] != "enx1" || f.calls[0]["media_id"] != "m1" || f.leases[0] != "L1" {
		t.Fatalf("hideck got %v leases %v", f.calls, f.leases)
	}
	logs, _ := st.AccountCallLogs(aid, 5)
	if len(logs) != 1 || logs[0].HiDeckCallID != "c1" || logs[0].Number != "+12135550101" || logs[0].Label != "Ann" {
		t.Fatalf("logs %+v", logs)
	}

	// 打完：从 HiDeck 记录里补上结果。
	f.history = `{"records":[{"call_id":"c1","status":"completed","end_reason":"remote_bye","answered_at":"2026-12-20T15:00:05.1+08:00","ended_at":"2026-12-20T15:03:32+08:00","duration_seconds":207}]}`
	w = doJSON(r, http.MethodPost, "/api/phone/logs/"+itoa(logs[0].ID)+"/sync", ``)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "通话 03:27") {
		t.Fatalf("sync %d %s", w.Code, w.Body.String())
	}
	l, _ := st.GetCallLog(logs[0].ID)
	if l.Status != "completed" || l.Duration != 207 || l.EndedAt != "2026-12-20 07:03:32" || l.AnsweredAt != "2026-12-20 07:00:05" {
		t.Fatalf("after sync %+v", l)
	}
}

// 正式环境（没有测试开关）不查白名单。
func TestPhoneProdModeNoAllowlist(t *testing.T) {
	_, _, f, r := testPhoneHandler(t, &config.Config{})
	w := doJSON(r, http.MethodPost, "/api/phone/calls", `{"number":"+44 20 7946 0000","media_id":"m1","lease":"L1"}`)
	if w.Code != http.StatusOK || len(f.calls) != 1 || f.calls[0]["callee"] != "+442079460000" {
		t.Fatalf("status %d %s %v", w.Code, w.Body.String(), f.calls)
	}
}

// 令牌过期：自动重新登录一次再试。
func TestPhoneReloginOnExpiredToken(t *testing.T) {
	_, _, f, r := testPhoneHandler(t, &config.Config{})
	if w := doJSON(r, http.MethodPost, "/api/phone/media", `{}`); w.Code != http.StatusOK {
		t.Fatalf("first %d %s", w.Code, w.Body.String())
	}
	f.expireNow = true
	w := doJSON(r, http.MethodPost, "/api/phone/media", `{}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "m1") {
		t.Fatalf("after expiry %d %s", w.Code, w.Body.String())
	}
	if f.logins != 2 {
		t.Fatalf("logins = %d, want 2", f.logins)
	}
}

// 声音通道转发：换成 HiDeck 的令牌，不把浏览器的登录信息和 Cookie 带过去。
func TestPhoneMediaProxyHeaders(t *testing.T) {
	_, _, _, r := testPhoneHandler(t, &config.Config{})
	// 反向代理要真的 HTTP 连接（gin 的 CloseNotify 在 ResponseRecorder 上会 panic）。
	srv := httptest.NewServer(r)
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/phone/media/m1/ws?lease=L1&x=evil", nil)
	req.Header.Set("Authorization", "Basic YWRtaW46c2VjcmV0")
	req.Header.Set("Cookie", "session=abc")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d %s", resp.StatusCode, body)
	}
	var got map[string]string
	_ = json.Unmarshal(body, &got)
	if !strings.HasPrefix(got["auth"], "Bearer tok") || got["cookie"] != "" || got["path"] != "/api/phone/media/m1/ws?lease=L1" {
		t.Fatalf("forwarded %v", got)
	}
}

func TestPhoneDTMFValidates(t *testing.T) {
	_, _, _, r := testPhoneHandler(t, &config.Config{})
	if w := doJSON(r, http.MethodPost, "/api/phone/calls/c1/dtmf", `{"digit":"12"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("status %d", w.Code)
	}
}

func TestCallLogView(t *testing.T) {
	cases := []struct {
		l    store.CallLog
		want string
	}{
		{store.CallLog{Status: "completed", Duration: 65}, "通话 01:05"},
		{store.CallLog{Status: "completed"}, "没接通"},
		{store.CallLog{Status: "missed"}, "没人接"},
		{store.CallLog{Status: "busy"}, "对方忙线"},
		{store.CallLog{Status: "failed", Error: "x"}, "没打出去"},
	}
	for _, c := range cases {
		if got := callLogView(c.l).Result; got != c.want {
			t.Errorf("%+v: got %q want %q", c.l, got, c.want)
		}
	}
	if displayPhone("+12135550101") != "+1 213-555-0101" {
		t.Error(displayPhone("+12135550101"))
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// 声音通道的 WebSocket 升级能穿过 tracker 转到 HiDeck，数据双向都通。
func TestPhoneMediaProxyUpgrade(t *testing.T) {
	_, _, _, r := testPhoneHandler(t, &config.Config{})
	srv := httptest.NewServer(r)
	defer srv.Close()
	conn, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.WriteString(conn, "GET /api/phone/media/m1/ws?lease=L1 HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n") // gitleaks:allow（RFC 6455 里的示例值）
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("status %d", resp.StatusCode)
	}
	_, _ = conn.Write([]byte("ulaw-frame"))
	got := make([]byte, 10)
	if _, err := io.ReadFull(br, got); err != nil || string(got) != "ulaw-frame" {
		t.Fatalf("echo %q err %v", got, err)
	}
}

// 接上 HiDeck 时，客户详情里每个有电话的人和店铺电话都有「拨打」，并显示通话记录。
func TestCustomerPanelShowsCallButtons(t *testing.T) {
	chdirToModuleRoot(t)
	h, st, f, _ := testPhoneHandler(t, &config.Config{})
	tmpl, err := InitTemplates()
	if err != nil {
		t.Fatal(err)
	}
	aid, err := st.CreateAccount(&models.Account{DisplayName: "Sample Clan", Phone: "3865550122", Country: "USA"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.UpsertContactFields("ks@example.com", aid, "Kate Smith", "213-555-0101"); err != nil {
		t.Fatal(err)
	}
	// 一通还没同步结果的电话：打开详情时会去 HiDeck 补上。
	if _, err := st.AddCallLog(store.CallLog{AccountID: aid, Label: "Kate Smith", Number: "+12135550101", HiDeckCallID: "c9", Status: "calling"}); err != nil {
		t.Fatal(err)
	}
	f.history = `{"records":[{"call_id":"c9","status":"missed","ended_at":"2026-12-20T15:03:32+08:00"}]}`

	r := gin.New()
	r.SetHTMLTemplate(tmpl)
	r.GET("/customers/:id", h.ShowCustomer)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/customers/"+itoa(aid)+"?partial=1", nil))
	out := html.UnescapeString(w.Body.String()) // 模板会把属性里的 + 写成 &#43;
	for _, want := range []string{`data-call="213-555-0101" data-call-cc="1"`, `data-call="3865550122" data-call-cc="1"`, "打电话 ▾", "+1 213-555-0101", "+1 386-555-0122", "通话记录", "没人接"} {
		if !strings.Contains(out, want) {
			t.Errorf("面板缺少 %q", want)
		}
	}
}

// 「设置」里填的地址和账号优先于 .env，保存后马上生效（不用重启）；密码留空不覆盖。
func TestPhoneSettingsOverrideEnvAndApplyLive(t *testing.T) {
	gin.SetMode(gin.TestMode)
	f := &fakeHiDeck{history: `{"records":[]}`}
	srv := httptest.NewServer(f.handler())
	defer srv.Close()
	conn, _ := db.Open(":memory:")
	conn.SetMaxOpenConns(1)
	defer conn.Close()
	st := store.New(conn)
	h := New(&config.Config{HiDeckURL: "http://127.0.0.1:1", HiDeckUser: "admin", HiDeckPassword: "wrong"}, st)
	r := gin.New()
	r.POST("/settings", h.SaveSettings)
	r.POST("/api/phone/media", h.PhoneCreateMedia)
	r.POST("/api/settings/test-phone", h.TestPhone)

	// .env 里的地址连不上。
	if w := doJSON(r, http.MethodPost, "/api/phone/media", `{}`); w.Code == http.StatusOK {
		t.Fatalf("env address should fail: %s", w.Body.String())
	}
	// 「测试连接」用页面上填的值，不用先保存。
	w := doJSON(r, http.MethodPost, "/api/settings/test-phone", `{"url":"`+srv.URL+`","user":"admin","pass":"pw"}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "连上了") || !strings.Contains(w.Body.String(), "EC20") {
		t.Fatalf("test-phone %d %s", w.Code, w.Body.String())
	}
	if w := doJSON(r, http.MethodPost, "/api/settings/test-phone", `{"url":"`+srv.URL+`","user":"admin","pass":"bad"}`); w.Code == http.StatusOK || !strings.Contains(w.Body.String(), "登录失败") {
		t.Fatalf("bad password %d %s", w.Code, w.Body.String())
	}

	save := func(form string) {
		req := httptest.NewRequest(http.MethodPost, "/settings", strings.NewReader(form))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusSeeOther {
			t.Fatalf("save %d %s", w.Code, w.Body.String())
		}
	}
	save("hideck_present=1&hideck_url=" + srv.URL + "/&hideck_user=admin&hideck_pass=pw")
	if w := doJSON(r, http.MethodPost, "/api/phone/media", `{}`); w.Code != http.StatusOK {
		t.Fatalf("after save %d %s", w.Code, w.Body.String())
	}
	// 再保存一次但密码留空：原来的密码不能被清掉。
	save("hideck_present=1&hideck_url=" + srv.URL + "&hideck_user=admin&hideck_pass=")
	if v, _ := st.GetSetting(keyHiDeckPass); v != "pw" {
		t.Fatalf("password overwritten: %q", v)
	}
	if v, _ := st.GetSetting(keyHiDeckURL); v != srv.URL {
		t.Fatalf("url saved as %q", v)
	}
	// 别的设置表单（没带这一组）不会动电话设置。
	save("deepseek_model=x")
	if v, _ := st.GetSetting(keyHiDeckURL); v != srv.URL {
		t.Fatalf("url cleared by other form: %q", v)
	}
}

// 测试环境的拨号白名单也可以在设置页填。
func TestPhoneAllowlistFromSettings(t *testing.T) {
	_, st, f, r := testPhoneHandler(t, &config.Config{TestRedirectAllMailTo: "et@example.com"})
	if err := st.SetSetting(keyHiDeckAllowlist, "+12135550101,+8613800000000"); err != nil {
		t.Fatal(err)
	}
	if w := doJSON(r, http.MethodPost, "/api/phone/calls", `{"number":"213 555 0101","dial_code":"1","media_id":"m1","lease":"L1"}`); w.Code != http.StatusOK {
		t.Fatalf("allowlisted %d %s", w.Code, w.Body.String())
	}
	if w := doJSON(r, http.MethodPost, "/api/phone/calls", `{"number":"213 555 0199","dial_code":"1","media_id":"m1","lease":"L1"}`); w.Code != http.StatusForbidden {
		t.Fatalf("not allowlisted %d %s", w.Code, w.Body.String())
	}
	if len(f.calls) != 1 {
		t.Fatalf("calls %v", f.calls)
	}
}

// 设置页有「网页电话」一栏；密码不回显；环境变量打开的试用模式要说明关不掉。
func TestSettingsPageShowsPhoneSection(t *testing.T) {
	chdirToModuleRoot(t)
	tmpl, err := InitTemplates()
	if err != nil {
		t.Fatal(err)
	}
	for _, testEnv := range []bool{true, false} {
		cfg := &config.Config{}
		if testEnv {
			cfg.TestRedirectAllMailTo = "et@example.com"
		}
		h, st, _, _ := testPhoneHandler(t, cfg)
		_ = st.SetSetting(keyHiDeckPass, "s3cret-pw")
		r := gin.New()
		r.SetHTMLTemplate(tmpl)
		r.GET("/settings", h.ShowSettings)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/settings", nil))
		out := w.Body.String()
		if w.Code != http.StatusOK || !strings.Contains(out, "网页电话（HiDeck）") || !strings.Contains(out, "已设置，不改就留空") || !strings.Contains(out, "test-phone-btn") {
			t.Fatalf("testEnv=%v status %d, phone section missing", testEnv, w.Code)
		}
		if strings.Contains(out, "s3cret-pw") {
			t.Fatal("password echoed on settings page")
		}
		if !strings.Contains(out, `name="hideck_test_allowlist"`) {
			t.Fatal("试用模式里没有白名单")
		}
		if got := strings.Contains(out, "这里关不掉"); got != testEnv {
			t.Fatalf("testEnv=%v 锁定提示=%v", testEnv, got)
		}
	}
}

// 区号：推不出来时不默认 +1，要用户选；选过的记在号码上，下次默认用它；美国店里存的中国手机按 +86。
func TestPhoneDialCodeChoice(t *testing.T) {
	chdirToModuleRoot(t)
	h, st, f, r := testPhoneHandler(t, &config.Config{})
	tmpl, err := InitTemplates()
	if err != nil {
		t.Fatal(err)
	}
	r.SetHTMLTemplate(tmpl)
	r.GET("/customers/:id", h.ShowCustomer)

	// 没国家、没 +：后台不替用户猜 +1。
	if w := doJSON(r, http.MethodPost, "/api/phone/calls", `{"number":"2135550101","media_id":"m1","lease":"L1"}`); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "need_code") {
		t.Fatalf("no code: %d %s", w.Code, w.Body.String())
	}
	if len(f.calls) != 0 {
		t.Fatalf("dialed without a code: %v", f.calls)
	}
	if w := doJSON(r, http.MethodPost, "/api/phone/calls", `{"number":"2135550101","dial_code":"999","media_id":"m1","lease":"L1"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("bad code accepted: %d", w.Code)
	}

	aid, err := st.CreateAccount(&models.Account{DisplayName: "Shop", Phone: "02079460000", Country: ""})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.UpsertContactFields("cn@example.com", aid, "Li", "8613800138000"); err != nil {
		t.Fatal(err)
	}
	panel := func() string {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/customers/"+itoa(aid)+"?partial=1", nil))
		return html.UnescapeString(w.Body.String())
	}
	out := panel()
	for _, want := range []string{`data-call="8613800138000" data-call-cc="86"`, "+86 138 0013 8000", `data-call="02079460000" data-call-cc=""`} {
		if !strings.Contains(out, want) {
			t.Errorf("panel missing %q", want)
		}
	}

	// 用户在窗口里选了 +44：拨的是 +442079460000，并且记住，下次打开默认就是 44。
	w := doJSON(r, http.MethodPost, "/api/phone/calls", `{"account_id":`+itoa(aid)+`,"number":"02079460000","dial_code":"+44","media_id":"m1","lease":"L1"}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"number":"+442079460000"`) {
		t.Fatalf("picked code: %d %s", w.Code, w.Body.String())
	}
	if got := f.calls[len(f.calls)-1]["callee"]; got != "+442079460000" {
		t.Fatalf("callee %v", got)
	}
	if out := panel(); !strings.Contains(out, `data-call="02079460000" data-call-cc="44"`) || !strings.Contains(out, "+44 20 7946 0000") && !strings.Contains(out, "+44 2079 460000") {
		t.Errorf("picked code not remembered")
	}
}
