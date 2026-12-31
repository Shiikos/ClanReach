package handlers

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clanreach/internal/models"
	"clanreach/internal/store"
	"github.com/gin-gonic/gin"
)

func chdirToModuleRoot(t *testing.T) {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := wd
	for {
		if _, err := os.Stat(filepath.Join(root, "web", "templates", "customers.html")); err == nil {
			if err := os.Chdir(root); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chdir(wd) })
			return
		}
		parent := filepath.Dir(root)
		if parent == root {
			t.Fatal("could not find web/templates/customers.html")
		}
		root = parent
	}
}

func TestCustomerPanelRendersNewDesign(t *testing.T) {
	chdirToModuleRoot(t)
	h, st := testSTOHandler(t)
	tmpl, err := InitTemplates()
	if err != nil {
		t.Fatalf("InitTemplates: %v", err)
	}
	aid, err := st.CreateAccount(&models.Account{DisplayName: "Sample Clan", Website: "https://example.com", Phone: "+1 3865550122", Address: "123 Main St", Country: "USA"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.UpsertContactFields("ks@example.com", aid, "Kate Smith", ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.UpsertContactFields("info@example.com", aid, "", ""); err != nil {
		t.Fatal(err)
	}
	_ = st.SetAccountNotes(aid, "老板喜欢小众设计")

	r := gin.New()
	r.SetHTMLTemplate(tmpl)
	r.GET("/customers", h.ListCustomers)
	r.GET("/customers/:id", h.ShowCustomer)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/customers/"+formatID(aid)+"?partial=1", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	out := w.Body.String()
	for _, want := range []string{"Sample Clan", "意向 — ▾", "还没发过", "给这家写信", "AI 看法", "做一次完整调研", "123 Main St",
		"Kate Smith", "info@example.com", "拆分到新店铺", "js-edit", "自动补全", "往来记录", "老板喜欢小众设计", "不再给这家发", "wa.me"} {
		if !strings.Contains(out, want) {
			t.Errorf("详情面板缺少 %q", want)
		}
	}
	if strings.Contains(out, "<html") {
		t.Error("partial=1 只应返回面板")
	}

	// 整页：列表加右侧详情；搜索能搜到电话；列表里不出现分数。
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/customers?q=3865550122", nil))
	out = w.Body.String()
	if !strings.Contains(out, "Sample Clan") || !strings.Contains(out, "找新客户") || !strings.Contains(out, "改意向") || !strings.Contains(out, "信息不全") {
		t.Errorf("客户列表页内容不对")
	}
	bid, _ := st.CreateAccount(&models.Account{DisplayName: "Thin Shop"})
	_, _, _ = st.UpsertContactFields("hello@thinshop.com", bid, "", "")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/customers?f=thin", nil))
	if out := w.Body.String(); !strings.Contains(out, "Thin Shop") || strings.Contains(out, "Sample Clan") {
		t.Errorf("没名字、没国家的店应在「信息不全」里，信息齐全的不应在")
	}
}

func TestSetCustomersIntent(t *testing.T) {
	h, st := testSTOHandler(t)
	aid, _ := st.CreateAccount(&models.Account{DisplayName: "A"})
	_, _, _ = st.UpsertContactFields("a@a-shop.com", aid, "", "")
	r := gin.New()
	r.POST("/api/customers/intent", h.SetCustomersIntent)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/customers/intent", strings.NewReader(`{"account_ids":[`+formatID(aid)+`],"level":"高"}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	cs, _ := st.ListContactsByAccountID(aid)
	if len(cs) != 1 || cs[0].Score < 70 {
		t.Fatalf("意向应改成高: %+v", cs)
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/customers/intent", strings.NewReader(`{"account_ids":[1],"level":"x"}`)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("不认识的意向应报错，得到 %d", w.Code)
	}
}

func TestHomeListsAIRoundWithTag(t *testing.T) {
	chdirToModuleRoot(t)
	h, st := testSTOHandler(t)
	tmpl, err := InitTemplates()
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	asAdmin(t, h, st, r)
	_ = st.SaveMailbox(&store.Mailbox{UserID: 1, SMTPHost: "smtp.example.com", From: "me@example.com"})
	if _, err := st.CreateCampaign("普通一轮", "Hi", "<p>x</p>", false, "manual"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateCampaign("AI 开发 - Example Shop", "Partnership idea", "<p>x</p>", false, "ai_outreach"); err != nil {
		t.Fatal(err)
	}
	r.SetHTMLTemplate(tmpl)
	r.GET("/", h.ListCampaigns)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	out := w.Body.String()
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	for _, want := range []string{"AI 开发 - Example Shop", "普通一轮", "AI 逐个写"} {
		if !strings.Contains(out, want) {
			t.Errorf("首页缺少 %q", want)
		}
	}
}
