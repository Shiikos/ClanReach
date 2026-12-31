package handlers

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

func TestSearchServiceIsChosenInSettings(t *testing.T) {
	chdirToModuleRoot(t)
	h, st, _ := gradingTest(t)
	tmpl, err := InitTemplates()
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.SetHTMLTemplate(tmpl)
	r.GET("/settings", h.ShowSettings)
	r.POST("/settings", h.SaveSettings)
	save := func(form url.Values) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/settings", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusSeeOther {
			t.Fatal(w.Code, w.Body.String())
		}
		return w.Header().Get("Location")
	}
	using := func() (name, key string) {
		rs, err := h.resolveSettings()
		if err != nil {
			t.Fatal(err)
		}
		switch p := services.NewWebSearchProvider(h.researchOptions(rs)).(type) {
		case *services.TavilyClient:
			return p.Name(), p.APIKey
		case *services.DeepSeekSearchClient:
			return p.Name(), p.APIKey
		}
		return "", ""
	}
	want := func(name, key string) {
		t.Helper()
		if n, k := using(); n != name || k != key {
			t.Fatalf("用的是 %q %q", n, k)
		}
	}

	// 从没选过：填了 Tavily 的继续用 Tavily。
	_ = st.SetSetting(store.KeyTavilyAPIKey, "t-key")
	want("tavily", "t-key")

	// 选 DeepSeek，密钥留空就用 AI 的；马上生效，旧的坏掉提示清掉。
	_ = st.SetSetting(store.KeyDeepSeekAPIKey, "ai-key")
	h.health.Report("Tavily 搜索", &services.CallError{Kind: services.CallStop, Service: "Tavily 搜索", Reason: "额度用完了", Err: http.ErrAbortHandler})
	if to := save(url.Values{"ai_provider": {"deepseek"}, "search_provider": {"deepseek"}}); strings.Contains(to, "nosearch") {
		t.Fatal(to)
	}
	want("deepseek", "ai-key")
	if len(h.health.Troubles()) != 0 {
		t.Fatal(h.health.Troubles())
	}
	save(url.Values{"ai_provider": {"deepseek"}, "search_provider": {"deepseek"}, "deepseek_search_key": {"own-key"}})
	want("deepseek", "own-key")
	// 来回切换，两家的密钥都还在。
	save(url.Values{"ai_provider": {"deepseek"}, "search_provider": {"tavily"}})
	want("tavily", "t-key")
	save(url.Values{"ai_provider": {"deepseek"}, "search_provider": {"deepseek"}})
	want("deepseek", "own-key")

	// AI 用的是别家：那把密钥绝不能发给 DeepSeek，保存时就提醒。
	_ = st.SetSetting(store.KeyDeepSeekSearchKey, "")
	to := save(url.Values{"ai_provider": {"azure"}, "azure_endpoint": {"https://x.test"}, "search_provider": {"deepseek"}})
	want("", "")
	if !strings.Contains(to, "nosearch=1") {
		t.Fatal(to)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, to, nil))
	if s := w.Body.String(); !strings.Contains(s, "选的搜索服务还没有能用的密钥") || !strings.Contains(s, "填 DeepSeek 官方的密钥") || strings.Contains(s, "ai-key") || strings.Contains(s, "t-key") {
		t.Fatal("设置页提示不对")
	}
}
