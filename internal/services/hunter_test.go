package services

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHunterDomainSearch_Mock(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("api_key") != "test-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"emails":[
			{"value":"low@demo.com","confidence":50},
			{"value":"contact@demo.com","confidence":95}
		]}}`))
	}))
	defer srv.Close()

	client := &HunterClient{APIKey: "test-key", BaseURL: srv.URL}
	emails, err := client.DomainSearch("demo.com", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(emails) != 2 || emails[0] != "contact@demo.com" {
		t.Fatalf("emails = %v", emails)
	}
}

func TestHasBusinessEmail(t *testing.T) {
	if HasBusinessEmail([]string{"owner@gmail.com"}) {
		t.Fatal("gmail should not count as business")
	}
	if !HasBusinessEmail([]string{"sales@acme-jewelry.com"}) {
		t.Fatal("expected business email")
	}
}

func TestMergeEmails(t *testing.T) {
	got := MergeEmails([]string{"old@x.com"}, []string{"new@y.com", "old@x.com"})
	if len(got) != 2 || got[0] != "new@y.com" {
		t.Fatalf("merge = %v", got)
	}
}
