package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"clanreach/config"
	"clanreach/internal/db"
	"clanreach/internal/models"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

func testCustomerScoringHandler(t *testing.T) (*Handler, *store.Store) {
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

func TestQueueCustomerScoringSkipsWithoutAPIKey(t *testing.T) {
	h, _ := testCustomerScoringHandler(t)
	if n := h.queueCustomerScoring([]int64{1, 2}); n != 0 {
		t.Fatalf("expected 0 queued without API key, got %d", n)
	}
}

func TestRescoreCustomerRequiresAPIKey(t *testing.T) {
	h, st := testCustomerScoringHandler(t)
	aid, err := st.CreateAccount(&models.Account{DisplayName: "Rescore Shop"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateContact(&models.Contact{AccountID: aid, Email: "rescore@test.com", Score: 50}); err != nil {
		t.Fatal(err)
	}

	r := gin.New()
	r.POST("/api/customers/:id/rescore", h.RescoreCustomer)
	req := httptest.NewRequest(http.MethodPost, "/api/customers/"+strconv.FormatInt(aid, 10)+"/rescore", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d body %s", w.Code, w.Body.String())
	}
	var resp map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["error"] == "" {
		t.Fatalf("expected error message, got %+v", resp)
	}
}

func TestRescoreCustomerNoContacts(t *testing.T) {
	h, st := testCustomerScoringHandler(t)
	aid, err := st.CreateAccount(&models.Account{DisplayName: "Empty Shop"})
	if err != nil {
		t.Fatal(err)
	}

	r := gin.New()
	r.POST("/api/customers/:id/rescore", h.RescoreCustomer)
	req := httptest.NewRequest(http.MethodPost, "/api/customers/"+strconv.FormatInt(aid, 10)+"/rescore", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d body %s", w.Code, w.Body.String())
	}
}

func TestApplyProspectScoreWritesContactScore(t *testing.T) {
	_, st := testCustomerScoringHandler(t)
	aid, err := st.CreateAccount(&models.Account{DisplayName: "Score Shop"})
	if err != nil {
		t.Fatal(err)
	}
	cid, err := st.CreateContact(&models.Contact{AccountID: aid, Email: "score@test.com", Score: 50})
	if err != nil {
		t.Fatal(err)
	}

	want := models.ProspectScoresToContactScore(8, 7) // 75
	if err := st.SetContactAIScores(cid, want, 8, 7, "摘要"); err != nil {
		t.Fatal(err)
	}
	c, err := st.GetCustomerByID(cid)
	if err != nil {
		t.Fatal(err)
	}
	if c.Score != want || c.FitScore != 8 || c.WorthScore != 7 || c.AISummary != "摘要" {
		t.Fatalf("expected AI scores persisted, got %+v", c)
	}
}
