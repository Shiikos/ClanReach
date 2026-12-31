package services

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clanreach/internal/models"
)

func TestStoreLeadsDomainCandidates(t *testing.T) {
	got := storeLeadsDomainCandidates("www.example.com")
	if len(got) < 2 || got[0] != "example.com" {
		t.Fatalf("candidates = %v", got)
	}
}

func TestBuildPlacesTextQuery(t *testing.T) {
	cust := models.Customer{
		StoreName: "Gold & Co",
		State:     "CA",
		Country:   "US",
	}
	q := buildPlacesTextQuery(cust)
	for _, part := range []string{"Gold & Co", "jewelry", "CA", "US"} {
		if !strings.Contains(q, part) {
			t.Fatalf("query %q missing %q", q, part)
		}
	}
}

func TestCustomerHasLocationHints(t *testing.T) {
	if customerHasLocationHints(models.Customer{StoreName: "X"}) {
		t.Fatal("expected false without location")
	}
	if !customerHasLocationHints(models.Customer{StoreName: "X", Country: "UK"}) {
		t.Fatal("expected true with country")
	}
}

func TestNewWebSearchProvider(t *testing.T) {
	if NewWebSearchProvider(CustomerResearchOptions{SearchProvider: "serper", SerperAPIKey: "k1", TavilyAPIKey: "", ExaAPIKey: ""}) == nil {
		t.Fatal("expected serper provider")
	}
	if p := NewWebSearchProvider(CustomerResearchOptions{SearchProvider: "tavily", SerperAPIKey: "", TavilyAPIKey: "k2", ExaAPIKey: ""}); p == nil || p.Name() != "tavily" {
		t.Fatalf("expected tavily, got %v", p)
	}
	if p := NewWebSearchProvider(CustomerResearchOptions{SearchProvider: "exa", SerperAPIKey: "", TavilyAPIKey: "", ExaAPIKey: "k3"}); p == nil || p.Name() != "exa" {
		t.Fatalf("expected exa, got %v", p)
	}
	if NewWebSearchProvider(CustomerResearchOptions{SearchProvider: "tavily", SerperAPIKey: "", TavilyAPIKey: "", ExaAPIKey: ""}) != nil {
		t.Fatal("expected nil without keys")
	}
}

func TestStoreLeadsLookupDomain_Mock(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"domain":{"name":"demo.com","title":"Demo Jewelry","platform":"shopify","categories":["/Apparel/Jewelry"],"country_code":"US","product_count":120,"contact_info":[{"type":"email","value":"hello@demo.com"}]}}`))
	}))
	defer srv.Close()

	client := &StoreLeadsClient{APIKey: "test-key", BaseURL: srv.URL}
	profile, err := client.LookupDomain("demo.com")
	if err != nil {
		t.Fatal(err)
	}
	if !profile.Found || profile.Platform != "shopify" || len(profile.Contacts) == 0 {
		t.Fatalf("unexpected profile: %+v", profile)
	}
}

func TestBuildSearchQueries(t *testing.T) {
	qs := buildSearchQueries(models.Customer{
		StoreName: "Bella Gems",
		Website:   "https://www.bellagems.com",
	})
	if len(qs) < 2 {
		t.Fatalf("expected multiple queries, got %v", qs)
	}
}

func TestGatherCustomerResearch_Mode(t *testing.T) {
	out, err := GatherCustomerResearch(models.Customer{Email: "a@b.com"}, CustomerResearchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if out.Mode != CustomerResearchMode {
		t.Fatalf("mode = %q", out.Mode)
	}
}
