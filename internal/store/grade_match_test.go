package store

import (
	"testing"

	"clanreach/internal/models"
)

func TestAccountGrade(t *testing.T) {
	s := newTestStore(t)
	_ = s.UpsertCustomer(&models.Customer{Email: "anna@grade-test.it", StoreName: "Grade Shop"})
	c, _ := s.GetCustomerByEmailNormalized("anna@grade-test.it")
	if err := s.SetAccountGrade(c.AccountID, "b"); err != nil {
		t.Fatal(err)
	}
	if g := s.AccountGrade(c.AccountID); g != "B" {
		t.Fatalf("grade %q", g)
	}
	if s.AccountGrades()[c.AccountID].Grade != "B" {
		t.Fatal("missing from AccountGrades")
	}
	if err := s.SetAccountGrade(c.AccountID, "E"); err == nil {
		t.Fatal("E should be rejected")
	}
	_ = s.SetAccountGrade(c.AccountID, "")
	if s.AccountGrade(c.AccountID) != "" {
		t.Fatal("should be cleared")
	}
}

func TestFindStoreForRowByCompanyDomain(t *testing.T) {
	s := newTestStore(t)
	_ = s.UpsertCustomer(&models.Customer{Email: "anna@bella-match.it", StoreName: "Bella", Website: "https://bella-match.it", Country: "Italy"})
	acc, ok := s.FindStoreForRow("marco@bella-match.it", "", "")
	if !ok || acc.DisplayName != "Bella" || acc.Country != "Italy" {
		t.Fatalf("got %+v %v", acc, ok)
	}
	if _, ok := s.FindStoreForRow("someone@other-shop.com", "", ""); ok {
		t.Fatal("unrelated email should not match")
	}
	if _, ok := s.FindStoreForRow("x@gmail.com", "", ""); ok {
		t.Fatal("free mail should not match by domain")
	}
	if h := s.AccountHistoryFor(acc.ID); h.Replied || !h.LastSent.IsZero() {
		t.Fatalf("no history expected, got %+v", h)
	}
}
