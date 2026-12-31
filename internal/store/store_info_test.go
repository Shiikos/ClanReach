package store

import (
	"testing"

	"clanreach/internal/models"
)

func TestApplyStoreInfoOnlyFillsEmpty(t *testing.T) {
	s := newTestStore(t)
	if err := s.UpsertCustomer(&models.Customer{Email: "info@bella-test.it", Country: "Italia"}); err != nil {
		t.Fatal(err)
	}
	c, _ := s.GetCustomerByEmailNormalized("info@bella-test.it")
	filled, err := s.ApplyStoreInfo(c.AccountID, StoreInfoPatch{StoreName: "Bella", Country: "Italy", StoreType: "珠宝首饰店", Website: "https://bella-test.it"})
	if err != nil {
		t.Fatal(err)
	}
	a, _ := s.GetAccountByID(c.AccountID)
	if a.Country != "Italia" {
		t.Fatalf("country overwritten: %q", a.Country)
	}
	if x := s.GetStoreExtra(c.AccountID); x.StoreType != "珠宝首饰店" || x.EnrichedAt == "" {
		t.Fatalf("extra %+v", x)
	}
	if len(filled) == 0 {
		t.Fatal("nothing filled")
	}
	if ids, _ := s.AccountsMissingInfo(10, false); len(ids) != 0 {
		t.Fatalf("enriched account still listed: %v", ids)
	}
}
