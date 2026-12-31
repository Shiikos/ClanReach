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

func testDeleteCustomersHandler(t *testing.T) (*Handler, *store.Store) {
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

func TestDeleteCustomersRequiresAccountIDs(t *testing.T) {
	h, _ := testDeleteCustomersHandler(t)
	r := gin.New()
	r.POST("/api/customers/delete", h.DeleteCustomers)

	req := httptest.NewRequest(http.MethodPost, "/api/customers/delete", bytes.NewBufferString(`{}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d body %s", w.Code, w.Body.String())
	}
}

func TestDeleteCustomersSuccess(t *testing.T) {
	h, st := testDeleteCustomersHandler(t)
	aid, err := st.CreateAccount(&models.Account{DisplayName: "To Delete"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateContact(&models.Contact{AccountID: aid, Email: "del@test.com"}); err != nil {
		t.Fatal(err)
	}

	r := gin.New()
	r.POST("/api/customers/delete", h.DeleteCustomers)

	body, _ := json.Marshal(map[string]interface{}{"account_ids": []int64{aid}})
	req := httptest.NewRequest(http.MethodPost, "/api/customers/delete", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status %d body %s", w.Code, w.Body.String())
	}
	var resp struct {
		Deleted int    `json:"deleted"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Deleted != 1 {
		t.Fatalf("expected deleted=1, got %+v", resp)
	}
}
