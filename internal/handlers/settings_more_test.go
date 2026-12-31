package handlers

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"clanreach/config"
	"clanreach/internal/db"
	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

func settingsTest(t *testing.T, cfg *config.Config) (*Handler, func(url.Values) *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	conn, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	h := New(cfg, store.New(conn))
	t.Cleanup(func() { conn.Close(); services.SetRedirectAllMailTo("") })
	r := gin.New()
	r.POST("/settings", h.SaveSettings)
	return h, func(v url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/settings", strings.NewReader(v.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
}

func TestTrialModeFromSettings(t *testing.T) {
	h, save := settingsTest(t, &config.Config{})
	if w := save(url.Values{"trial_present": {"1"}, "trial_on": {"1"}}); w.Code != http.StatusBadRequest || services.MailRedirected() {
		t.Fatalf("没填邮箱不能打开试用模式：%d", w.Code)
	}
	save(url.Values{"trial_present": {"1"}, "trial_on": {"1"}, "trial_email": {"me@example.com"}, "hideck_test_allowlist": {"+1 213-555-0101，+1 213-555-0102"}})
	if !services.MailRedirected() || !h.phoneTestMode() {
		t.Fatal("试用模式没生效")
	}
	if !h.phoneAllowed("+12135550102") || h.phoneAllowed("+12135550199") {
		t.Fatalf("白名单不对：%v", h.phoneAllowlist())
	}
	// 别的表单没带试用模式这一组，不能顺手关掉。
	save(url.Values{"deepseek_model": {"x"}})
	if !services.MailRedirected() {
		t.Fatal("保存别的设置时关掉了试用模式")
	}
	save(url.Values{"trial_present": {"1"}, "trial_email": {"me@example.com"}})
	if services.MailRedirected() || h.phoneTestMode() {
		t.Fatal("试用模式没关掉")
	}
}

// 环境变量打开的试用模式，页面上关不掉，也换不了邮箱。
func TestTrialModeLockedByEnv(t *testing.T) {
	h, save := settingsTest(t, &config.Config{TestRedirectAllMailTo: "safe@example.com"})
	save(url.Values{"trial_present": {"1"}, "trial_email": {"other@example.com"}})
	rs, _ := h.resolveSettings()
	if !rs.TrialOn || !rs.TrialLocked || rs.TrialEmail != "safe@example.com" || !services.MailRedirected() || !h.phoneTestMode() {
		t.Fatalf("%+v", rs)
	}
}

func TestClearSecrets(t *testing.T) {
	h, save := settingsTest(t, &config.Config{DeepSeekAPIKey: "from-env", HiDeckPassword: "from-env"})
	save(url.Values{"serper_api_key": {"k1"}, "gemini_api_key": {"g1"}})
	save(url.Values{"clear_secret": {"deepseek_api_key", "serper_api_key", "hideck_pass", "click_secret"}})
	rs, _ := h.resolveSettings()
	if rs.DeepSeekAPIKey != "" || rs.SerperAPIKey != "" || h.phoneSettings().Pass != "" {
		t.Fatalf("没清掉：%q %q %q", rs.DeepSeekAPIKey, rs.SerperAPIKey, h.phoneSettings().Pass)
	}
	if rs.GeminiAPIKey != "g1" {
		t.Fatal("清掉了没要求清的密钥")
	}
	// 同时填了新值，以新值为准。
	save(url.Values{"clear_secret": {"deepseek_api_key", "gemini_api_key"}, "deepseek_api_key": {"new"}, "gemini_api_key": {"g2"}})
	if rs, _ = h.resolveSettings(); rs.DeepSeekAPIKey != "new" || rs.GeminiAPIKey != "g2" {
		t.Fatalf("新值被清掉了：%q %q", rs.DeepSeekAPIKey, rs.GeminiAPIKey)
	}
}

func TestAutoGradeAndIntervalSettings(t *testing.T) {
	h, save := settingsTest(t, &config.Config{AutoGradeDaily: 5, SendIntervalMs: 2000})
	save(url.Values{"auto_grade_present": {"1"}, "auto_grade_on": {"1"}, "auto_grade_daily": {"30"}, "send_interval_s": {"2.5"}})
	if rs, _ := h.resolveSettings(); rs.AutoGradeDaily != 30 || rs.SendIntervalMs != 2500 {
		t.Fatalf("%d %d", rs.AutoGradeDaily, rs.SendIntervalMs)
	}
	save(url.Values{"auto_grade_present": {"1"}, "send_interval_s": {"0.1"}})
	if rs, _ := h.resolveSettings(); rs.AutoGradeDaily != 0 || rs.SendIntervalMs != 2000 {
		t.Fatalf("关不掉自动评级，或间隔太短：%d %d", rs.AutoGradeDaily, rs.SendIntervalMs)
	}
	if w := save(url.Values{"auto_grade_present": {"1"}, "auto_grade_on": {"1"}, "auto_grade_daily": {"0"}}); w.Code != http.StatusBadRequest {
		t.Fatal(w.Code)
	}
}
