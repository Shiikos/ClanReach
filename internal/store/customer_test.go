package store

import (
	"database/sql"
	"testing"

	"clanreach/internal/db"
	"clanreach/internal/models"
)

func newCustomerTestStore(t *testing.T) *Store {
	t.Helper()
	conn, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	return New(conn)
}

func TestUpsertCustomerStateCountry(t *testing.T) {
	st := newCustomerTestStore(t)

	c := &models.Customer{
		Email:     "test@example.com",
		StoreName: "Test Store",
		Address:   "123 Main St",
		State:     "CA",
		ZipCode:   "90210",
		Country:   "USA",
	}
	if err := st.UpsertCustomer(c); err != nil {
		t.Fatalf("UpsertCustomer: %v", err)
	}

	got, err := st.GetCustomerByEmail("test@example.com")
	if err != nil {
		t.Fatalf("GetCustomerByEmail: %v", err)
	}
	if got.State != "CA" || got.Country != "USA" || got.Address != "123 Main St" {
		t.Fatalf("unexpected customer: %+v", got)
	}
	if got.Score != 50 {
		t.Fatalf("expected default score 50, got %d", got.Score)
	}
}

func TestUpsertCustomerPreservesScore(t *testing.T) {
	st := newCustomerTestStore(t)

	if err := st.UpsertCustomer(&models.Customer{Email: "keep@example.com", State: "TX"}); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetCustomerByEmail("keep@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetCustomerScore(got.ID, 88); err != nil {
		t.Fatal(err)
	}

	if err := st.UpsertCustomer(&models.Customer{
		Email:   "keep@example.com",
		State:   "NY",
		Country: "USA",
	}); err != nil {
		t.Fatal(err)
	}

	got, err = st.GetCustomerByEmail("keep@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if got.Score != 88 {
		t.Fatalf("score should remain 88, got %d", got.Score)
	}
	// 轮次名单只补空白：已有的州不改，空着的国家补上。
	if got.State != "TX" || got.Country != "USA" {
		t.Fatalf("should fill blanks only: %+v", got)
	}
}

func TestGetCustomerByEmailNotFound(t *testing.T) {
	st := newCustomerTestStore(t)
	_, err := st.GetCustomerByEmail("missing@example.com")
	if err != sql.ErrNoRows {
		t.Fatalf("expected ErrNoRows, got %v", err)
	}
}

func TestGetCustomerByEmailNormalizedCaseInsensitive(t *testing.T) {
	st := newCustomerTestStore(t)
	if err := st.UpsertCustomer(&models.Customer{
		Email:       "buyer@shop.com",
		StoreName:   "Shop Co",
		ManagerName: "Ann",
	}); err != nil {
		t.Fatal(err)
	}

	got, err := st.GetCustomerByEmailNormalized("  Buyer@Shop.COM  ")
	if err != nil {
		t.Fatalf("GetCustomerByEmailNormalized: %v", err)
	}
	if got.Email != "buyer@shop.com" || got.StoreName != "Shop Co" {
		t.Fatalf("unexpected customer: %+v", got)
	}

	_, err = st.GetCustomerByEmail("Buyer@Shop.COM")
	if err != sql.ErrNoRows {
		t.Fatalf("exact match should miss mixed case, got %v", err)
	}
}
