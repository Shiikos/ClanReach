package store

import (
	"testing"

	"clanreach/internal/models"
)

func seedSearchAccounts(t *testing.T, st *Store) (alphaID, betaID int64) {
	t.Helper()

	alphaID, err := st.CreateAccount(&models.Account{
		DisplayName: "Alpha Store",
		Website:     "https://alpha.example.com",
		Domain:      "alpha.example.com",
		Phone:       "+1-555-0100",
		MatchStatus: "complete",
	})
	if err != nil {
		t.Fatalf("CreateAccount alpha: %v", err)
	}
	if _, err := st.CreateContact(&models.Contact{
		AccountID:   alphaID,
		Email:       "boss@alpha.example.com",
		ManagerName: "Alice Boss",
		Score:       80,
	}); err != nil {
		t.Fatalf("CreateContact primary: %v", err)
	}
	if _, err := st.CreateContact(&models.Contact{
		AccountID:   alphaID,
		Email:       "support@alpha.example.com",
		ManagerName: "Support Desk",
		Score:       40,
	}); err != nil {
		t.Fatalf("CreateContact secondary: %v", err)
	}

	betaID, err = st.CreateAccount(&models.Account{
		DisplayName: "Beta Shop",
		Phone:       "+1-555-9999",
		MatchStatus: "partial",
	})
	if err != nil {
		t.Fatalf("CreateAccount beta: %v", err)
	}
	if _, err := st.CreateContact(&models.Contact{
		AccountID:   betaID,
		Email:       "info@betashop.io",
		ManagerName: "Bob",
		Score:       50,
	}); err != nil {
		t.Fatalf("CreateContact beta: %v", err)
	}
	return alphaID, betaID
}

func TestListAccountRows_AfterContactSeed(t *testing.T) {
	st := newTestStore(t)
	aid, _ := seedAccountWithContacts(t, st, "a@example.com", "b@example.com")

	n, err := st.CountContactsByAccount(aid)
	if err != nil {
		t.Fatalf("CountContactsByAccount: %v", err)
	}
	if n != 2 {
		t.Fatalf("expected 2 contacts, got %d", n)
	}

	rows, err := st.ListAccountRows()
	if err != nil {
		t.Fatalf("ListAccountRows: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}
}

func TestListAccountRows_Basic(t *testing.T) {
	st := newTestStore(t)
	seedSearchAccounts(t, st)

	rows, err := st.ListAccountRows()
	if err != nil {
		t.Fatalf("ListAccountRows: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(rows))
	}
}

func TestListAccountRowsFiltered_EmptyQueryReturnsAll(t *testing.T) {
	st := newTestStore(t)
	seedSearchAccounts(t, st)

	rows, err := st.ListAccountRowsFiltered("", "")
	if err != nil {
		t.Fatalf("ListAccountRowsFiltered: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(rows))
	}
}

func TestListAccountRowsFiltered_ByStoreName(t *testing.T) {
	st := newTestStore(t)
	seedSearchAccounts(t, st)

	rows, err := st.ListAccountRowsFiltered("", "alpha")
	if err != nil {
		t.Fatalf("ListAccountRowsFiltered: %v", err)
	}
	if len(rows) != 1 || rows[0].Account.DisplayName != "Alpha Store" {
		t.Fatalf("unexpected rows: %+v", rows)
	}
}

func TestListAccountRowsFiltered_ByNonPrimaryContactEmail(t *testing.T) {
	st := newTestStore(t)
	seedSearchAccounts(t, st)

	rows, err := st.ListAccountRowsFiltered("", "support@alpha")
	if err != nil {
		t.Fatalf("ListAccountRowsFiltered: %v", err)
	}
	if len(rows) != 1 || rows[0].Account.DisplayName != "Alpha Store" {
		t.Fatalf("expected alpha via secondary email, got %+v", rows)
	}
}

func TestListAccountRowsFiltered_ByPhone(t *testing.T) {
	st := newTestStore(t)
	seedSearchAccounts(t, st)

	rows, err := st.ListAccountRowsFiltered("", "555-9999")
	if err != nil {
		t.Fatalf("ListAccountRowsFiltered: %v", err)
	}
	if len(rows) != 1 || rows[0].Account.DisplayName != "Beta Shop" {
		t.Fatalf("unexpected rows: %+v", rows)
	}
}

func TestListAccountRowsFiltered_WithStatusFilter(t *testing.T) {
	st := newTestStore(t)
	seedSearchAccounts(t, st)

	rows, err := st.ListAccountRowsFiltered("partial", "")
	if err != nil {
		t.Fatalf("ListAccountRowsFiltered: %v", err)
	}
	if len(rows) != 1 || rows[0].Account.DisplayName != "Beta Shop" {
		t.Fatalf("unexpected rows: %+v", rows)
	}

	rows, err = st.ListAccountRowsFiltered("partial", "alpha")
	if err != nil {
		t.Fatalf("ListAccountRowsFiltered combined: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("expected no rows for partial+alpha, got %d", len(rows))
	}
}

func TestListAccountRowsFiltered_NoMatch(t *testing.T) {
	st := newTestStore(t)
	seedSearchAccounts(t, st)

	rows, err := st.ListAccountRowsFiltered("", "not-found-xyz")
	if err != nil {
		t.Fatalf("ListAccountRowsFiltered: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("expected 0 rows, got %d", len(rows))
	}
}

func TestEscapeLike(t *testing.T) {
	got := escapeLike(`100%_done`)
	if got != `100\%\_done` {
		t.Fatalf("escapeLike = %q", got)
	}
}
