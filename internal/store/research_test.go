package store

import (
	"testing"

	"clanreach/internal/models"
)

func TestResearchReportSavedAndFoundByEmail(t *testing.T) {
	s := newTestStore(t)
	_ = s.UpsertCustomer(&models.Customer{Email: "anna@bella-test.it", StoreName: "Bella"})
	c, _ := s.GetCustomerByEmailNormalized("anna@bella-test.it")
	if r, _ := s.ResearchReport(c.AccountID); r != "" {
		t.Fatal("should be empty before research")
	}
	if err := s.SaveResearchReport(c.AccountID, "  卖叠戴金饰，风格简约  "); err != nil {
		t.Fatal(err)
	}
	r, at := s.ResearchReport(c.AccountID)
	if r != "卖叠戴金饰，风格简约" || at.IsZero() {
		t.Fatalf("got %q %v", r, at)
	}
	if got := s.ResearchForEmail("ANNA@bella-test.it"); got != r {
		t.Fatalf("by email %q", got)
	}
}
