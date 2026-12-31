package store

import (
	"testing"
)

func TestImportContactsEmailAnchor(t *testing.T) {
	st := newCustomerTestStore(t)

	report, _, err := st.ImportContacts([]ImportRowInput{
		{RowNum: 2, Email: "only@example.com"},
	})
	if err != nil {
		t.Fatalf("ImportContacts: %v", err)
	}
	if report.Imported != 1 {
		t.Fatalf("expected 1 imported, got %+v", report)
	}

	report, _, err = st.ImportContacts([]ImportRowInput{
		{RowNum: 2, Email: "only@example.com", ManagerName: "Alice"},
	})
	if err != nil {
		t.Fatalf("second import: %v", err)
	}
	if report.Updated != 1 {
		t.Fatalf("expected 1 updated, got %+v", report)
	}

	c, err := st.GetCustomerByEmail("only@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if c.ManagerName != "Alice" {
		t.Fatalf("manager not updated: %+v", c)
	}
}

func TestImportContactsDomainMerge(t *testing.T) {
	st := newCustomerTestStore(t)

	_, _, err := st.ImportContacts([]ImportRowInput{
		{RowNum: 2, Email: "a@shop.com", Website: "https://same-store.com", StoreName: "Store A"},
	})
	if err != nil {
		t.Fatal(err)
	}

	report, _, err := st.ImportContacts([]ImportRowInput{
		{RowNum: 3, Email: "b@shop.com", Website: "https://www.same-store.com", StoreName: "Store A"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.Imported != 1 {
		t.Fatalf("expected new contact imported, got %+v", report)
	}

	c1, _ := st.GetCustomerByEmail("a@shop.com")
	c2, _ := st.GetCustomerByEmail("b@shop.com")
	if c1.AccountID != c2.AccountID {
		t.Fatalf("expected same account, got %d and %d", c1.AccountID, c2.AccountID)
	}
}

func TestImportContactsAccountKey(t *testing.T) {
	st := newCustomerTestStore(t)

	_, _, err := st.ImportContacts([]ImportRowInput{
		{RowNum: 2, Email: "x@test.com", AccountKey: "GROUP-1"},
		{RowNum: 3, Email: "y@test.com", AccountKey: "GROUP-1", StoreName: "Shared Name"},
	})
	if err != nil {
		t.Fatal(err)
	}

	c1, _ := st.GetCustomerByEmail("x@test.com")
	c2, _ := st.GetCustomerByEmail("y@test.com")
	if c1.AccountID != c2.AccountID {
		t.Fatalf("account_key should group contacts, got %d vs %d", c1.AccountID, c2.AccountID)
	}
}

func TestImportContactsImportRowKey(t *testing.T) {
	st := newCustomerTestStore(t)

	_, _, err := st.ImportContacts([]ImportRowInput{
		{RowNum: 2, Email: "a@multi.com", AccountKey: "__import_row_2", StoreName: "Multi Shop"},
		{RowNum: 2, Email: "b@multi.com", AccountKey: "__import_row_2", StoreName: "Multi Shop"},
	})
	if err != nil {
		t.Fatal(err)
	}

	c1, _ := st.GetCustomerByEmail("a@multi.com")
	c2, _ := st.GetCustomerByEmail("b@multi.com")
	if c1.AccountID != c2.AccountID {
		t.Fatalf("import row key should group contacts, got %d vs %d", c1.AccountID, c2.AccountID)
	}
}

func TestSplitContactToNewAccount(t *testing.T) {
	st := newCustomerTestStore(t)
	_, _, err := st.ImportContacts([]ImportRowInput{
		{RowNum: 2, Email: "one@test.com", StoreName: "Shop"},
		{RowNum: 3, Email: "two@test.com", StoreName: "Shop"},
	})
	if err != nil {
		t.Fatal(err)
	}
	c2, err := st.GetCustomerByEmail("two@test.com")
	if err != nil {
		t.Fatal(err)
	}
	newID, err := st.SplitContactToNewAccount(c2.ID)
	if err != nil {
		t.Fatal(err)
	}
	c2After, _ := st.GetCustomerByEmail("two@test.com")
	if c2After.AccountID != newID {
		t.Fatalf("expected contact on new account %d, got %d", newID, c2After.AccountID)
	}
}
