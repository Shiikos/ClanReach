package store

import (
	"testing"

	"clanreach/internal/models"
)

func TestMergeAccountsWithOptions_FieldSourcesAndContacts(t *testing.T) {
	st := newTestStore(t)

	intoID, err := st.CreateAccount(&models.Account{
		DisplayName: "Keep Shop",
		Website:     "https://keep.example.com",
		Address:     "1 Main St",
		Country:     "USA",
	})
	if err != nil {
		t.Fatal(err)
	}
	c1, err := st.CreateContact(&models.Contact{
		AccountID: intoID,
		Email:     "boss@keep.example.com",
		Score:     80,
	})
	if err != nil {
		t.Fatal(err)
	}

	fromID, err := st.CreateAccount(&models.Account{
		DisplayName: "Other Shop",
		Website:     "https://other.example.com",
		Phone:       "+1-555-0100",
		Address:     "99 Oak Ave",
		State:       "TX",
	})
	if err != nil {
		t.Fatal(err)
	}
	c2, err := st.CreateContact(&models.Contact{
		AccountID:   fromID,
		Email:       "sales@other.example.com",
		ManagerName: "Sales",
		Score:       60,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateContact(&models.Contact{
		AccountID:   fromID,
		Email:       "info@other.example.com",
		ManagerName: "Info",
		Score:       40,
	}); err != nil {
		t.Fatal(err)
	}

	err = st.MergeAccountsWithOptions(MergeAccountsOptions{
		IntoID:  intoID,
		FromIDs: []int64{fromID},
		FieldSources: map[string]int64{
			"display_name": intoID,
			"website":      fromID,
			"phone":        fromID,
			"address":      fromID,
			"state":        fromID,
			"country":      intoID,
		},
		ImportContactIDs: []int64{c2, c1},
	})
	if err != nil {
		t.Fatalf("MergeAccountsWithOptions: %v", err)
	}

	acc, err := st.GetAccountByID(intoID)
	if err != nil {
		t.Fatal(err)
	}
	if acc.DisplayName != "Keep Shop" || acc.Website != "https://other.example.com" || acc.Phone != "+1-555-0100" {
		t.Fatalf("unexpected merged account: %+v", acc)
	}
	if acc.State != "TX" || acc.Address != "99 Oak Ave" {
		t.Fatalf("address/state: %+v", acc)
	}

	contacts, err := st.ListContactsByAccountID(intoID)
	if err != nil {
		t.Fatal(err)
	}
	if len(contacts) != 2 {
		t.Fatalf("expected 2 contacts on into, got %d", len(contacts))
	}

	fromAcc, err := st.GetAccountByID(fromID)
	if err != nil {
		t.Fatal("from account with remaining contact should still exist")
	}
	if fromAcc.ID != fromID {
		t.Fatalf("unexpected from account: %+v", fromAcc)
	}
	remaining, err := st.ListContactsByAccountID(fromID)
	if err != nil || len(remaining) != 1 || remaining[0].Email != "info@other.example.com" {
		t.Fatalf("expected info contact left on from, got %+v err=%v", remaining, err)
	}
}

func TestListAccountsWithContactsForDuplicateScan(t *testing.T) {
	st := newTestStore(t)
	aid, err := st.CreateAccount(&models.Account{DisplayName: "Scan Test"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateContact(&models.Contact{AccountID: aid, Email: "x@scan.test"}); err != nil {
		t.Fatal(err)
	}

	rows, err := st.ListAccountsWithContactsForDuplicateScan()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || len(rows[0].Contacts) != 1 || rows[0].Contacts[0].Email != "x@scan.test" {
		t.Fatalf("unexpected scan rows: %+v", rows)
	}
}
