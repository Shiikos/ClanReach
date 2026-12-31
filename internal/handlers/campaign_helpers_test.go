package handlers

import (
	"testing"

	"clanreach/internal/models"
)

func TestParseAccountIDsParam(t *testing.T) {
	ids := parseAccountIDsParam("1,2, 3,1,abc")
	if len(ids) != 3 {
		t.Fatalf("expected 3 ids, got %v", ids)
	}
	if ids[0] != 1 || ids[1] != 2 || ids[2] != 3 {
		t.Fatalf("unexpected ids: %v", ids)
	}
}

func TestDedupeCustomersByEmail(t *testing.T) {
	customers := dedupeCustomersByEmail([]models.Customer{
		{Email: "a@example.com", ManagerName: "A1"},
		{Email: "A@EXAMPLE.COM", ManagerName: "A2"},
		{Email: "", ManagerName: "Empty"},
		{Email: "b@example.com", ManagerName: "B"},
	})
	if len(customers) != 2 {
		t.Fatalf("expected 2 customers, got %d", len(customers))
	}
}
