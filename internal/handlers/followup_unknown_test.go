package handlers

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clanreach/internal/models"

	"github.com/gin-gonic/gin"
)

// 活动页要写明有几封跟进信无法确认是否已送达。
func TestCampaignPageShowsUnknownFollowups(t *testing.T) {
	chdirToModuleRoot(t)
	h, st := testSTOHandler(t)
	tmpl, err := InitTemplates()
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.SetHTMLTemplate(tmpl)
	r.GET("/campaigns/:id", h.ShowCampaign)
	id, err := st.CreateCampaign("轮", "S", "<p>b</p>", true, "manual")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddRecipient(id, "a@example.com", "", "tok"); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveCampaignFollowups(id, true, []models.CampaignFollowup{{Step: 1, DelayDays: 3, Condition: "unreplied", Subject: "f", HTMLBody: "x", Status: "active"}}); err != nil {
		t.Fatal(err)
	}
	rs, _ := st.ListRecipients(id)
	fs, _ := st.GetActiveFollowups()
	if err := st.RecordFollowupUnknown(rs[0].ID, fs[0].ID, "x"); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/campaigns/%d?tab=follow", id), nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "1 封无法确认是否已送达") {
		t.Fatalf("%d", w.Code)
	}
}
