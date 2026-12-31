package services

import (
	"testing"

	"clanreach/internal/models"
)

func TestBuildEnrichmentPatchFromPlaces(t *testing.T) {
	cust := models.Customer{Email: "a@shop.com"}
	research := CustomerResearchInput{
		PlacesResults: []PlaceResult{{
			Name:    "Bella Gems",
			Website: "https://bellagems.com",
			Phone:   "+1 555-0100",
			Address: "123 Main St, Los Angeles, CA 90210, USA",
		}},
	}
	patch := BuildEnrichmentPatch(cust, research)
	if patch.Website != "https://bellagems.com" {
		t.Fatalf("website = %q", patch.Website)
	}
	if patch.StoreName != "Bella Gems" {
		t.Fatalf("store_name = %q", patch.StoreName)
	}
	if patch.Phone == "" {
		t.Fatal("expected phone")
	}
	if patch.Address == "" || patch.State != "CA" || patch.ZipCode != "90210" {
		t.Fatalf("address parts: addr=%q state=%q zip=%q", patch.Address, patch.State, patch.ZipCode)
	}
}

func TestBuildEnrichmentPatchFromStoreLeads(t *testing.T) {
	cust := models.Customer{Email: "a@demo.com", Website: "https://demo.com"}
	research := CustomerResearchInput{
		StoreLeads: &StoreLeadsProfile{
			Found:       true,
			Domain:      "demo.com",
			Title:       "Demo Jewelry",
			CountryCode: "US",
			Contacts:    []StoreLeadsContact{{Type: "phone", Value: "+1 555-9999"}},
		},
	}
	patch := BuildEnrichmentPatch(cust, research)
	if patch.Website != "https://demo.com" {
		t.Fatalf("website = %q", patch.Website)
	}
	if patch.StoreName != "Demo Jewelry" {
		t.Fatalf("store_name = %q", patch.StoreName)
	}
	if patch.Country != "US" {
		t.Fatalf("country = %q", patch.Country)
	}
}

func TestMergeEnrichmentIfEmptySkipsFilledFields(t *testing.T) {
	cust := models.Customer{}
	contact := models.Contact{Email: "keep@shop.com", Phone: "111"}
	account := models.Account{Website: "https://existing.com", DisplayName: "Existing Shop", Phone: "111"}
	patch := CustomerEnrichmentPatch{
		StoreName:    "New Name",
		Website:      "https://new.com",
		Phone:        "222",
		ContactPhone: "333",
		Address:      "456 Oak Ave",
	}
	acc, ct, applied := MergeEnrichmentIfEmpty(cust, contact, account, patch)
	if acc.DisplayName != "" || acc.Website != "" || acc.Phone != "" {
		t.Fatalf("should not patch filled account fields: %+v", acc)
	}
	if ct.Phone != "" {
		t.Fatalf("should not patch filled contact phone: %+v", ct)
	}
	if acc.Address != "456 Oak Ave" {
		t.Fatalf("expected address fill, got %+v", acc)
	}
	foundAddr := false
	for _, f := range applied {
		if f == "address" {
			foundAddr = true
		}
		if f == "website" || f == "store_name" || f == "contact_phone" || f == "phone" {
			t.Fatalf("unexpected applied field %q", f)
		}
	}
	if !foundAddr {
		t.Fatalf("expected address in applied, got %v", applied)
	}
}

func TestMergeEnrichmentIfEmptyFillsEmptyStoreName(t *testing.T) {
	account := models.Account{DisplayName: "未命名店铺"}
	patch := CustomerEnrichmentPatch{StoreName: "Gold Co"}
	acc, _, applied := MergeEnrichmentIfEmpty(models.Customer{}, models.Contact{Email: "x@y.com"}, account, patch)
	if acc.DisplayName != "Gold Co" {
		t.Fatalf("display name = %q", acc.DisplayName)
	}
	if len(applied) != 1 || applied[0] != "store_name" {
		t.Fatalf("applied = %v", applied)
	}
}
