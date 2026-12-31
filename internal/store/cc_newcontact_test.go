package store

import (
	"testing"

	"clanreach/internal/models"
)

func TestAddNewContactAsCC(t *testing.T) {
	s := newTestStore(t)
	aid, err := s.CreateAccount(&models.Account{DisplayName: "Shop"})
	if err != nil {
		t.Fatal(err)
	}
	a, _, err := s.UpsertContactFields("to@shop.com", aid, "To", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetAccountMailRoles(a.AccountID, "to@shop.com", nil); err != nil {
		t.Fatal(err)
	}
	b, _, err := s.UpsertContactFields("new@shop.com", a.AccountID, "New", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddNewContactAsCC(b.ID); err != nil {
		t.Fatal(err)
	}
	g, _ := s.AccountMailGroup(a.AccountID)
	for _, m := range g {
		if m.Email == "new@shop.com" && (m.Role != RoleCC || m.CCOff) {
			t.Fatalf("new contact role=%q off=%v", m.Role, m.CCOff)
		}
	}
	to, cc, _ := s.MailPlan("to@shop.com")
	if to != "to@shop.com" || len(cc) != 1 || cc[0] != "new@shop.com" {
		t.Fatalf("plan %s %v", to, cc)
	}
}
