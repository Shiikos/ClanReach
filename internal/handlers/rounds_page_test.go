package handlers

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestRoundsPageListsAndArchives(t *testing.T) {
	chdirToModuleRoot(t)
	h, st := testSTOHandler(t)
	tmpl, err := InitTemplates()
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.SetHTMLTemplate(tmpl)
	r.GET("/campaigns", h.ShowRounds)
	id, err := st.CreateCampaign("归档测试轮", "S", "<p>b</p>", false, "manual")
	if err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/campaigns", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "归档测试轮") {
		t.Fatalf("rounds page: %d", w.Code)
	}
	if err := st.SetCampaignArchived(id, true); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/campaigns", nil))
	if strings.Contains(w.Body.String(), "归档测试轮") {
		t.Fatal("archived round still in default list")
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/campaigns?f=archived", nil))
	if !strings.Contains(w.Body.String(), "归档测试轮") {
		t.Fatal("archived round missing from archived tab")
	}
}

func TestRoundsHeaderKeepsStatusAndSearch(t *testing.T) {
	chdirToModuleRoot(t)
	h, st := testSTOHandler(t)
	tmpl, err := InitTemplates()
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.SetHTMLTemplate(tmpl)
	r.GET("/campaigns", h.ShowRounds)
	for _, n := range []string{"春季 A&B", "秋季"} {
		if _, err := st.CreateCampaign(n, "S", "<p>b</p>", false, "manual"); err != nil {
			t.Fatal(err)
		}
	}
	get := func(path string) string {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != 200 {
			t.Fatalf("%s: %d", path, w.Code)
		}
		return w.Body.String()
	}
	want := func(path string, parts ...string) {
		t.Helper()
		body := get(path)
		for _, p := range parts {
			if !strings.Contains(body, p) {
				t.Errorf("%s: missing %q", path, p)
			}
		}
	}
	want("/campaigns", "共 2 轮", `草稿 <span class="opt-n">2</span>`, "is-zero")
	// 搜索词带进每个状态，清除搜索时状态还在，数量不受搜索影响
	want("/campaigns?f=draft&q=A%26B", "筛出 1 轮", `href="/campaigns?f=sent&amp;q=A%26B"`, `href="/campaigns?f=draft" aria-label="清除搜索"`,
		`name="f" value="draft"`, `草稿 <span class="opt-n">2</span>`)
	want("/campaigns?f=sent", "筛出 0 轮", "现在没有这个状态的轮次")
	want("/campaigns?f=archived", "归档的轮次不在首页显示，数据和统计都还在。")
	if strings.Contains(get("/campaigns"), "归档的轮次不在首页显示") {
		t.Error("archive note shown outside 已归档")
	}
}

func TestRoundsRowActions(t *testing.T) {
	chdirToModuleRoot(t)
	h, st := testSTOHandler(t)
	tmpl, err := InitTemplates()
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.SetHTMLTemplate(tmpl)
	r.GET("/campaigns", h.ShowRounds)
	id, err := st.CreateCampaign(`长名字 "A" <b>`, "S", "<p>b</p>", false, "manual")
	if err != nil {
		t.Fatal(err)
	}
	count := func(part string, n int) {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/campaigns", nil))
		if got := strings.Count(w.Body.String(), part); got != n {
			t.Errorf("%q: got %d, want %d", part, got, n)
		}
	}
	// 每个操作出现两次：宽窗口的按钮和窄窗口「⋯」菜单
	count(fmt.Sprintf(`href="/campaigns/new?from=%d"`, id), 2)
	count(fmt.Sprintf(`href="/campaigns/%d/edit"`, id), 2)
	count(`data-arch="1"`, 2)
	count(`data-confirm="删除`, 2)
	count(`aria-label="「长名字 &#34;A&#34; &lt;b&gt;」的操作"`, 1)
	if err := st.UpdateCampaignStatus(id, "sending"); err != nil {
		t.Fatal(err)
	}
	// 正在发送的轮次不能编辑、删除
	count(fmt.Sprintf(`href="/campaigns/%d/edit"`, id), 0)
	count(`data-confirm="删除`, 0)
	count(`data-arch="1"`, 2)
}
