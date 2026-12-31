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

func testDedupHandler(t *testing.T) (*Handler, *store.Store) {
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

func TestListDuplicateGroupsAPI(t *testing.T) {
	h, st := testDedupHandler(t)

	a1, err := st.CreateAccount(&models.Account{DisplayName: "Shop A", Address: "1 Main"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateContact(&models.Contact{AccountID: a1, Email: "a@test.com", ManagerName: "Ann"}); err != nil {
		t.Fatal(err)
	}
	a2, err := st.CreateAccount(&models.Account{DisplayName: "Shop B", Address: "1 Main"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateContact(&models.Contact{AccountID: a2, Email: "b@test.com", ManagerName: "Ann"}); err != nil {
		t.Fatal(err)
	}

	r := gin.New()
	r.GET("/api/settings/duplicate-groups", h.ListDuplicateGroups)
	req := httptest.NewRequest(http.MethodGet, "/api/settings/duplicate-groups", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status %d body %s", w.Code, w.Body.String())
	}
	var resp struct {
		Groups         []map[string]interface{} `json:"groups"`
		TotalAccounts  int                      `json:"total_accounts"`
		DuplicateCount int                      `json:"duplicate_count"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.DuplicateCount < 1 {
		t.Fatalf("expected duplicate groups, got %+v", resp)
	}
}

func TestMergeDuplicateAccountsValidation(t *testing.T) {
	h, _ := testDedupHandler(t)
	r := gin.New()
	r.POST("/api/settings/merge-accounts", h.MergeDuplicateAccounts)

	body := bytes.NewBufferString(`{"into_id":1,"from_ids":[2],"fields":{},"import_contact_ids":[]}`)
	req := httptest.NewRequest(http.MethodPost, "/api/settings/merge-accounts", body)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d %s", w.Code, w.Body.String())
	}
}
