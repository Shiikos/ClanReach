package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"clanreach/config"
	"clanreach/internal/db"
	"clanreach/internal/models"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

func testProspectingHandler(t *testing.T) (*Handler, *store.Store) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	conn, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { conn.Close() })
	st := store.New(conn)
	return New(&config.Config{}, st), st
}

func seedPendingLead(t *testing.T, st *store.Store, email, website string) int64 {
	t.Helper()
	jobID, err := st.CreateDiscoveryJob("USA", "CA", 5, 7, 7)
	if err != nil {
		t.Fatal(err)
	}
	leadID, err := st.CreateProspectLead(&models.ProspectLead{
		JobID:           jobID,
		StoreName:       "Import Shop",
		Website:         website,
		Domain:          "import-shop.test",
		Email:           email,
		Phone:           "+1 555 0100",
		Country:         "USA",
		State:           "CA",
		DiscoverySource: "places",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateProspectLeadScores(leadID, 8, 7, 7.5, "匹配独立站珠宝", `{}`, "pending_review"); err != nil {
		t.Fatal(err)
	}
	return leadID
}

func TestImportProspectLeadsToCRMOnly(t *testing.T) {
	h, st := testProspectingHandler(t)
	leadID := seedPendingLead(t, st, "buyer@import-shop.test", "https://import-shop.test")

	r := gin.New()
	r.POST("/api/prospecting/leads/import", h.ImportProspectLeadsToCRM)

	body, _ := json.Marshal(map[string]interface{}{"lead_ids": []int64{leadID}})
	req := httptest.NewRequest(http.MethodPost, "/api/prospecting/leads/import", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status %d body %s", w.Code, w.Body.String())
	}
	var resp struct {
		Imported int `json:"imported"`
		Skipped  int `json:"skipped"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Imported != 1 || resp.Skipped != 0 {
		t.Fatalf("unexpected resp: %+v", resp)
	}

	lead, err := st.GetProspectLead(leadID)
	if err != nil {
		t.Fatal(err)
	}
	if lead.Status != "imported" || lead.ContactID == nil {
		t.Fatalf("lead not imported: %+v", lead)
	}

	cust, err := st.GetCustomerByEmail("buyer@import-shop.test")
	if err != nil {
		t.Fatal(err)
	}
	if cust.FitScore != 8 || cust.WorthScore != 7 || cust.AISummary != "匹配独立站珠宝" {
		t.Fatalf("customer missing AI scores: %+v", cust)
	}

	campaigns, err := st.ListCampaigns()
	if err != nil {
		t.Fatal(err)
	}
	if len(campaigns) != 0 {
		t.Fatalf("import-only should not create campaigns, got %d", len(campaigns))
	}
}

func TestImportProspectLeadsToCRMWithoutWebsite(t *testing.T) {
	h, st := testProspectingHandler(t)
	leadID := seedPendingLead(t, st, "noweb@import-shop.test", "")

	result, err := h.importProspectLeads(st, []int64{leadID})
	if err != nil {
		t.Fatal(err)
	}
	if result.Imported != 1 {
		t.Fatalf("expected imported=1, got %+v", result)
	}
	if len(result.OutreachIDs) != 0 {
		t.Fatalf("no website should not be outreach-ready: %+v", result.OutreachIDs)
	}

	lead, err := st.GetProspectLead(leadID)
	if err != nil {
		t.Fatal(err)
	}
	if lead.Status != "imported" {
		t.Fatalf("expected imported status, got %q", lead.Status)
	}
	if _, err := st.GetCustomerByEmail("noweb@import-shop.test"); err != nil {
		t.Fatal(err)
	}
}

func TestImportProspectLeadsSkipsMissingEmail(t *testing.T) {
	h, st := testProspectingHandler(t)
	leadID := seedPendingLead(t, st, "", "https://no-email.test")

	result, err := h.importProspectLeads(st, []int64{leadID})
	if err != nil {
		t.Fatal(err)
	}
	if result.Skipped != 1 || result.Imported != 0 {
		t.Fatalf("expected skip without email: %+v", result)
	}
}
