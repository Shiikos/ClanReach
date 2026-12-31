package handlers

import (
	"testing"

	"clanreach/internal/models"
	"clanreach/internal/store"
)

func TestLinkPersonUsesEmailThenCC(t *testing.T) {
	by := map[string]store.RoundCustomer{
		"a@shop.com":   {AccountID: 1, StoreName: "Shop"},
		"cc@gmail.com": {AccountID: 2, StoreName: "Other"},
	}
	if rc, ok := linkPerson(models.Recipient{Email: " A@Shop.com "}, by); !ok || rc.AccountID != 1 {
		t.Fatalf("email match failed: %+v %v", rc, ok)
	}
	if rc, ok := linkPerson(models.Recipient{Email: "x@y.com", CC: "z@q.com, CC@gmail.com"}, by); !ok || rc.AccountID != 2 {
		t.Fatalf("cc match failed: %+v %v", rc, ok)
	}
	if _, ok := linkPerson(models.Recipient{Email: "none@y.com"}, by); ok {
		t.Fatal("should not match")
	}
}

func TestOldNameIfChanged(t *testing.T) {
	rc := store.RoundCustomer{StoreName: "RK Stone Jewelers", ContactName: "Megan Stone"}
	if got := oldNameIfChanged("Megan", rc); got != "" {
		t.Fatalf("got %q", got)
	}
	if got := oldNameIfChanged("Carla Benoit", rc); got != "Carla Benoit" {
		t.Fatalf("got %q", got)
	}
}
