package services

import "testing"

func TestIsPlausibleEmail_RejectsImageFilenames(t *testing.T) {
	rejects := []string{
		"img_4094_370x230@2x.jpg",
		"370x230@2x.jp",
		"banner@2x.png",
		"photo@3x.webp",
		"img_test@cdn.shopify.com",
	}
	for _, email := range rejects {
		if IsPlausibleEmail(email) {
			t.Errorf("expected reject: %q", email)
		}
	}
}

func TestIsPlausibleEmail_AcceptsRealAddresses(t *testing.T) {
	accepts := []string{
		"info@shopsampleopr.com",
		"hello@acme-jewelry.com",
		"buy@store.co.uk",
	}
	for _, email := range accepts {
		if !IsPlausibleEmail(email) {
			t.Errorf("expected accept: %q", email)
		}
	}
}

func TestSanitizeEmail(t *testing.T) {
	if got := SanitizeEmail("info@shopsampleopr.com"); got != "info@shopsampleopr.com" {
		t.Fatalf("sanitize valid: got %q", got)
	}
	if got := SanitizeEmail("img_4094_370x230@2x.jpg"); got != "" {
		t.Fatalf("sanitize invalid: got %q", got)
	}
}

func TestSplitEmails(t *testing.T) {
	got := SplitEmails("a@x.com, b@y.com")
	if len(got) != 2 || got[0] != "a@x.com" || got[1] != "b@y.com" {
		t.Fatalf("comma split: %v", got)
	}

	got = SplitEmails("a@x.com b@y.com")
	if len(got) != 2 {
		t.Fatalf("space split: %v", got)
	}

	got = SplitEmails("a@x.com; b@y.com")
	if len(got) != 2 {
		t.Fatalf("semicolon split: %v", got)
	}

	got = SplitEmails("a@x.com，b@y.com")
	if len(got) != 2 {
		t.Fatalf("chinese comma split: %v", got)
	}

	got = SplitEmails("a@x.com；b@y.com")
	if len(got) != 2 {
		t.Fatalf("chinese semicolon split: %v", got)
	}

	got = SplitEmails("A@X.COM, a@x.com")
	if len(got) != 1 {
		t.Fatalf("dedupe: %v", got)
	}

	got = SplitEmails("valid@x.com not-an-email")
	if len(got) != 1 || got[0] != "valid@x.com" {
		t.Fatalf("filter invalid: %v", got)
	}

	if got := SplitEmails("not valid"); got != nil {
		t.Fatalf("all invalid should be nil, got %v", got)
	}

	got = SplitEmails("Alice <a@x.com>, Bob <b@y.com>")
	if len(got) != 2 || got[0] != "a@x.com" || got[1] != "b@y.com" {
		t.Fatalf("angle bracket format: %v", got)
	}

	got = SplitEmails(`"a@x.com"; 'b@y.com'`)
	if len(got) != 2 {
		t.Fatalf("quoted emails: %v", got)
	}

	got = SplitEmails("a@x.com|b@y.com/c@z.com")
	if len(got) != 3 {
		t.Fatalf("pipe and slash split: %v", got)
	}

	got = SplitEmails("mailto:a@x.com, mailto:b@y.com")
	if len(got) != 2 {
		t.Fatalf("mailto prefix: %v", got)
	}

	got = SplitEmails("a@x.com、b@y.com")
	if len(got) != 2 {
		t.Fatalf("chinese enumeration comma: %v", got)
	}

	got = SplitEmails("Contact: a@x.com; sales@shop.com, support@shop.com.")
	if len(got) != 3 {
		t.Fatalf("mixed english delimiters with label: %v", got)
	}
}
