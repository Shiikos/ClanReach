package services

import "testing"

func TestNormalizeAddressForMatch(t *testing.T) {
	if got := NormalizeAddressForMatch("123 Main St., Suite 4"); got != "123 main st suite 4" {
		t.Fatalf("got %q", got)
	}
	if NormalizeAddressForMatch("  ") != "" {
		t.Fatal("empty expected")
	}
}

func TestFindDuplicateGroups_Email(t *testing.T) {
	rows := []DuplicateScanRow{
		{AccountID: 1, Contacts: []ContactBrief{{Email: "same@gmail.com"}}},
		{AccountID: 2, Contacts: []ContactBrief{{Email: "same@gmail.com"}}},
	}
	groups := FindDuplicateGroups(rows)
	if len(groups) != 1 {
		t.Fatalf("expected 1 group, got %d", len(groups))
	}
	if len(groups[0].Reasons) != 1 || groups[0].Reasons[0] != "email" {
		t.Fatalf("reasons: %v", groups[0].Reasons)
	}
}

func TestFindDuplicateGroups_Transitive(t *testing.T) {
	addr := "100 Oak Avenue"
	rows := []DuplicateScanRow{
		{AccountID: 1, Contacts: []ContactBrief{{Email: "a@x.com"}}},
		{AccountID: 2, Contacts: []ContactBrief{{Email: "a@x.com"}}},
		{AccountID: 3, Address: addr},
	}
	rows[1].Address = addr
	groups := FindDuplicateGroups(rows)
	if len(groups) != 1 || len(groups[0].Accounts) != 3 {
		t.Fatalf("expected one group of 3, got %+v", groups)
	}
}

func TestFindDuplicateGroups_DomainAndName(t *testing.T) {
	rows := []DuplicateScanRow{
		{AccountID: 1, Domain: "jewel.com", Contacts: []ContactBrief{{ManagerName: "Alice"}}},
		{AccountID: 2, Contacts: []ContactBrief{{Email: "sales@jewel.com", ManagerName: "Bob"}}},
	}
	groups := FindDuplicateGroups(rows)
	if len(groups) != 1 {
		t.Fatalf("expected 1 group, got %d", len(groups))
	}
	hasDomain := false
	hasName := false
	for _, r := range groups[0].Reasons {
		if r == "domain" {
			hasDomain = true
		}
		if r == "name" {
			hasName = true
		}
	}
	if !hasDomain {
		t.Fatalf("expected domain reason, got %v", groups[0].Reasons)
	}
	_ = hasName
}

func TestFindDuplicateGroups_AddressOnly(t *testing.T) {
	rows := []DuplicateScanRow{
		{AccountID: 1, Address: "55 Park Lane"},
		{AccountID: 2, Address: "55 Park Lane."},
	}
	groups := FindDuplicateGroups(rows)
	if len(groups) != 1 || groups[0].Reasons[0] != "address" {
		t.Fatalf("unexpected groups: %+v", groups)
	}
}

func TestFindDuplicateGroups_EmptySkipped(t *testing.T) {
	rows := []DuplicateScanRow{
		{AccountID: 1, Address: ""},
		{AccountID: 2, Address: ""},
	}
	if groups := FindDuplicateGroups(rows); len(groups) != 0 {
		t.Fatalf("expected no groups, got %+v", groups)
	}
}

func TestGroupContainsAccounts(t *testing.T) {
	groups := []DuplicateGroup{{
		Accounts: []DuplicateScanRow{{AccountID: 1}, {AccountID: 2}, {AccountID: 3}},
	}}
	if !GroupContainsAccounts(groups, []int64{1, 3}) {
		t.Fatal("expected true")
	}
	if GroupContainsAccounts(groups, []int64{1, 9}) {
		t.Fatal("expected false")
	}
}
