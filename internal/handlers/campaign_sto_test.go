package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"clanreach/config"
	"clanreach/internal/db"
	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

func testSTOHandler(t *testing.T) (*Handler, *store.Store) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	conn, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { conn.Close() })
	return New(&config.Config{}, store.New(conn)), store.New(conn)
}

func TestSTOPreviewAPI(t *testing.T) {
	h, st := testSTOHandler(t)

	cid, err := st.CreateCampaign("STO Preview", "S", "<p>b</p>", false, "manual")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddRecipient(cid, "x@preview.test", "X", "tok-x"); err != nil {
		t.Fatal(err)
	}

	r := gin.New()
	r.GET("/api/campaigns/:id/sto-preview", h.STOPreview)

	start := time.Now().Add(2 * time.Hour).In(services.ScheduleLocation()).Format("2006-01-02T15:04")
	req := httptest.NewRequest(http.MethodGet, "/api/campaigns/"+formatID(cid)+"/sto-preview?sto_start_at="+start, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status %d body %s", w.Code, w.Body.String())
	}
	var resp struct {
		Recipients []map[string]interface{} `json:"recipients"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Recipients) != 1 {
		t.Fatalf("expected 1 preview row, got %+v", resp)
	}
}

func TestScheduleCampaignSTOValidation(t *testing.T) {
	h, st := testSTOHandler(t)
	cid, err := st.CreateCampaign("Draft", "S", "<p>b</p>", false, "manual")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddRecipient(cid, "y@test.com", "Y", "tok-y"); err != nil {
		t.Fatal(err)
	}

	r := gin.New()
	r.POST("/campaigns/:id/schedule", h.ScheduleCampaign)

	req := httptest.NewRequest(http.MethodPost, "/campaigns/"+formatID(cid)+"/schedule", nil)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d %s", w.Code, w.Body.String())
	}
}

func formatID(id int64) string {
	return strconv.FormatInt(id, 10)
}
