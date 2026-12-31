package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestHomeShowsOnboardingForNewUser(t *testing.T) {
	chdirToModuleRoot(t)
	h, st := testSTOHandler(t)
	tmpl, err := InitTemplates()
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	asAdmin(t, h, st, r)
	r.SetHTMLTemplate(tmpl)
	r.GET("/", h.ListCampaigns)

	get := func(path string) (int, string, string) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w.Code, w.Header().Get("Location"), w.Body.String()
	}
	// 什么都没设置的新用户先去三步引导。
	code, loc, _ := get("/")
	if code != http.StatusSeeOther || loc != "/welcome" {
		t.Fatalf("新用户应跳到 /welcome，得到 %d %q", code, loc)
	}
	// 点了「以后再说」就留在首页，显示第一轮的空状态。
	code, _, out := get("/?skip=1")
	if code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	for _, want := range []string{"开始第一轮开发信", "去设置", "nav-link active"} {
		if !strings.Contains(out, want) {
			t.Errorf("新用户首页缺少 %q", want)
		}
	}
	_ = st.SetSetting("onboarding_done", "1")
	if code, _, _ := get("/"); code != http.StatusOK {
		t.Errorf("走完引导后不应再跳转，得到 %d", code)
	}
}
