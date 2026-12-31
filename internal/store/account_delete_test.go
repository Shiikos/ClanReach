package store

import (
	"database/sql"
	"testing"

	"clanreach/internal/models"
)

func TestDeleteAccountsRemovesContactsAndAccounts(t *testing.T) {
	st := newCustomerTestStore(t)

	a1, err := st.CreateAccount(&models.Account{DisplayName: "Shop A"})
	if err != nil {
		t.Fatal(err)
	}
	a2, err := st.CreateAccount(&models.Account{DisplayName: "Shop B"})
	if err != nil {
		t.Fatal(err)
	}
	keep, err := st.CreateAccount(&models.Account{DisplayName: "Keep"})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := st.CreateContact(&models.Contact{AccountID: a1, Email: "a1@test.com"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateContact(&models.Contact{AccountID: a1, Email: "a1b@test.com"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateContact(&models.Contact{AccountID: a2, Email: "a2@test.com"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateContact(&models.Contact{AccountID: keep, Email: "keep@test.com"}); err != nil {
		t.Fatal(err)
	}

	deleted, err := st.DeleteAccounts([]int64{a1, a2, a2, 0, 99999})
	if err != nil {
		t.Fatalf("DeleteAccounts: %v", err)
	}
	if deleted != 2 {
		t.Fatalf("expected deleted=2, got %d", deleted)
	}

	if _, err := st.GetAccountByID(a1); err != sql.ErrNoRows {
		t.Fatalf("a1 should be gone, err=%v", err)
	}
	if _, err := st.GetAccountByID(a2); err != sql.ErrNoRows {
		t.Fatalf("a2 should be gone, err=%v", err)
	}
	if _, err := st.GetAccountByID(keep); err != nil {
		t.Fatalf("keep account should remain: %v", err)
	}
	if _, err := st.GetCustomerByEmail("a1@test.com"); err != sql.ErrNoRows {
		t.Fatalf("contact a1 should be gone, err=%v", err)
	}
	if _, err := st.GetCustomerByEmail("keep@test.com"); err != nil {
		t.Fatalf("keep contact should remain: %v", err)
	}
}

func TestDeleteAccountsEmptyIDs(t *testing.T) {
	st := newCustomerTestStore(t)
	n, err := st.DeleteAccounts(nil)
	if err != nil || n != 0 {
		t.Fatalf("expected 0,nil got %d %v", n, err)
	}
	n, err = st.DeleteAccounts([]int64{})
	if err != nil || n != 0 {
		t.Fatalf("expected 0,nil got %d %v", n, err)
	}
}

func TestDeleteAccountsClearsProspectContactID(t *testing.T) {
	st := newCustomerTestStore(t)

	aid, err := st.CreateAccount(&models.Account{DisplayName: "Prospect Shop"})
	if err != nil {
		t.Fatal(err)
	}
	cid, err := st.CreateContact(&models.Contact{AccountID: aid, Email: "prospect@test.com"})
	if err != nil {
		t.Fatal(err)
	}

	jobID, err := st.CreateDiscoveryJob("USA", "CA", 5, 7, 7)
	if err != nil {
		t.Fatal(err)
	}
	leadID, err := st.CreateProspectLead(&models.ProspectLead{
		JobID:           jobID,
		StoreName:       "Prospect Shop",
		DiscoverySource: "places",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateProspectLeadStatus(leadID, "imported", &cid); err != nil {
		t.Fatal(err)
	}

	if _, err := st.DeleteAccounts([]int64{aid}); err != nil {
		t.Fatal(err)
	}

	lead, err := st.GetProspectLead(leadID)
	if err != nil {
		t.Fatal(err)
	}
	if lead.ContactID != nil {
		t.Fatalf("expected contact_id cleared, got %v", *lead.ContactID)
	}
}
