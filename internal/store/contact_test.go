package store

import (
	"database/sql"
	"errors"
	"testing"

	"clanreach/internal/models"
	"clanreach/internal/services"
)

func seedAccountWithContacts(t *testing.T, st *Store, emails ...string) (accountID int64, contactIDs []int64) {
	t.Helper()
	accountID, err := st.CreateAccount(&models.Account{DisplayName: "Test Shop"})
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	for _, email := range emails {
		id, err := st.CreateContact(&models.Contact{
			AccountID: accountID,
			Email:     email,
			Score:     50,
		})
		if err != nil {
			t.Fatalf("CreateContact: %v", err)
		}
		contactIDs = append(contactIDs, id)
	}
	return accountID, contactIDs
}

func TestUpdateContactChangesEmail(t *testing.T) {
	st := newCustomerTestStore(t)
	_, contactIDs := seedAccountWithContacts(t, st, "old@example.com")

	if err := st.UpdateContact(contactIDs[0], models.Contact{
		Email:       "new@example.com",
		ManagerName: "Alice",
		Phone:       "555-0100",
	}); err != nil {
		t.Fatalf("UpdateContact: %v", err)
	}

	got, err := st.GetContactByID(contactIDs[0])
	if err != nil {
		t.Fatal(err)
	}
	if got.Email != "new@example.com" || got.ManagerName != "Alice" || got.Phone != "555-0100" {
		t.Fatalf("unexpected contact: %+v", got)
	}
}

func TestUpdateContactRejectsDuplicateEmail(t *testing.T) {
	st := newCustomerTestStore(t)
	_, contactIDs := seedAccountWithContacts(t, st, "one@example.com", "two@example.com")

	err := st.UpdateContact(contactIDs[0], models.Contact{
		Email: "two@example.com",
	})
	if !errors.Is(err, ErrContactEmailTaken) {
		t.Fatalf("expected ErrContactEmailTaken, got %v", err)
	}
}

func TestDeleteContactRemovesEmptyAccount(t *testing.T) {
	st := newCustomerTestStore(t)
	accountID, contactIDs := seedAccountWithContacts(t, st, "solo@example.com")

	_, accountDeleted, err := st.DeleteContact(contactIDs[0])
	if err != nil {
		t.Fatalf("DeleteContact: %v", err)
	}
	if !accountDeleted {
		t.Fatal("expected accountDeleted=true")
	}
	if _, err := st.GetContactByID(contactIDs[0]); err != sql.ErrNoRows {
		t.Fatalf("contact should be gone, got %v", err)
	}
	if _, err := st.GetAccountByID(accountID); err != sql.ErrNoRows {
		t.Fatalf("account should be deleted, got %v", err)
	}
}

func TestDeleteContactKeepsAccountWithOtherContacts(t *testing.T) {
	st := newCustomerTestStore(t)
	accountID, contactIDs := seedAccountWithContacts(t, st, "a@example.com", "b@example.com")

	_, accountDeleted, err := st.DeleteContact(contactIDs[0])
	if err != nil {
		t.Fatalf("DeleteContact: %v", err)
	}
	if accountDeleted {
		t.Fatal("expected accountDeleted=false")
	}
	if _, err := st.GetAccountByID(accountID); err != nil {
		t.Fatalf("account should remain: %v", err)
	}
	remaining, err := st.ListContactsByAccountID(accountID)
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 1 || remaining[0].Email != "b@example.com" {
		t.Fatalf("unexpected remaining contacts: %+v", remaining)
	}
}

func TestApplyCustomerEnrichmentFillIfEmpty(t *testing.T) {
	st := newCustomerTestStore(t)
	accountID, contactIDs := seedAccountWithContacts(t, st, "shop@example.com")

	applied, err := st.ApplyCustomerEnrichment(contactIDs[0], services.CustomerEnrichmentPatch{
		Website: "https://jewelry.example.com",
		Phone:   "5551234",
		Address: "100 Main St",
		State:   "TX",
		Country: "USA",
	})
	if err != nil {
		t.Fatalf("ApplyCustomerEnrichment: %v", err)
	}
	if len(applied) == 0 {
		t.Fatal("expected some fields applied")
	}

	acc, err := st.GetAccountByID(accountID)
	if err != nil {
		t.Fatal(err)
	}
	if acc.Website != "https://jewelry.example.com" || acc.Address != "100 Main St" {
		t.Fatalf("account not enriched: %+v", acc)
	}

	// second apply should not overwrite
	applied2, err := st.ApplyCustomerEnrichment(contactIDs[0], services.CustomerEnrichmentPatch{
		Website: "https://other.com",
		Address: "999 Other",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(applied2) != 0 {
		t.Fatalf("expected no second apply, got %v", applied2)
	}
	acc, _ = st.GetAccountByID(accountID)
	if acc.Website != "https://jewelry.example.com" {
		t.Fatalf("website overwritten: %q", acc.Website)
	}
}
