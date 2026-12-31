package services

import (
	"testing"
)

func TestNormalizeDomain(t *testing.T) {
	tests := map[string]string{
		"https://www.Example.com/path": "example.com",
		"http://shop.io":               "shop.io",
		"":                             "",
		"  ":                           "",
	}
	for in, want := range tests {
		got := NormalizeDomain(in)
		if got != want {
			t.Fatalf("NormalizeDomain(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIsFreeEmailDomain(t *testing.T) {
	if !IsFreeEmailDomain("gmail.com") {
		t.Fatal("gmail should be free")
	}
	if IsFreeEmailDomain("acme-jewelry.com") {
		t.Fatal("business domain should not be free")
	}
}

func TestStoreNameSimilarity(t *testing.T) {
	s := StoreNameSimilarity("Golden Jewelry Boutique", "Golden Jewelry Store")
	if s < 0.85 {
		t.Fatalf("expected high similarity, got %f", s)
	}
	if StoreNameSimilarity("", "Shop") > 0 {
		t.Fatal("empty name should be 0")
	}
}

func TestMatchAccountByFuzzyName(t *testing.T) {
	candidates := []FuzzyAccountCandidate{
		{AccountID: 1, DisplayName: "Blue Ocean Gifts", Country: "US"},
		{AccountID: 2, DisplayName: "Moon Shop", Country: "UK"},
	}
	id, reason, _ := MatchAccountByFuzzyName("Blue Ocean Gift", "US", candidates, 0.85)
	if id != 1 || reason != "fuzzy_name_country" {
		t.Fatalf("unexpected match: id=%d reason=%s", id, reason)
	}
}
