package services

import "testing"

func TestFormatWhatsAppNumber(t *testing.T) {
	tests := []struct {
		phone   string
		country string
		want    string
	}{
		{"+1 (415) 555-1234", "US", "14155551234"},
		{"0044 20 7946 0958", "UK", "442079460958"},
		{"138 0013 8000", "CN", "8613800138000"},
		{"07946 095878", "UK", "447946095878"},
		{"5551234567", "US", "15551234567"},
		{"abc", "", ""},
		{"123", "US", ""},
		{"", "US", ""},
		{"+44 7911 123456", "UK", "447911123456"},
	}
	for _, tt := range tests {
		got := FormatWhatsAppNumber(tt.phone, tt.country)
		if got != tt.want {
			t.Errorf("FormatWhatsAppNumber(%q, %q) = %q, want %q", tt.phone, tt.country, got, tt.want)
		}
	}
}

func TestWhatsAppURL(t *testing.T) {
	u := WhatsAppURL("+1 (415) 555-1234", "US")
	if u != "https://wa.me/14155551234" {
		t.Fatalf("got %q", u)
	}
	if WhatsAppURL("invalid", "US") != "" {
		t.Fatal("expected empty for invalid")
	}
}

func TestParsePhoneForEdit(t *testing.T) {
	dial, local := ParsePhoneForEdit("+1 (415) 555-1234", "US")
	if dial != "1" || local != "4155551234" {
		t.Fatalf("got dial=%q local=%q", dial, local)
	}
	dial, local = ParsePhoneForEdit("5551234567", "USA")
	if dial != "1" || local != "5551234567" {
		t.Fatalf("US local got dial=%q local=%q", dial, local)
	}
}

func TestCombinePhone(t *testing.T) {
	if got := CombinePhone("1", "4155551234"); got != "+14155551234" {
		t.Fatalf("got %q", got)
	}
	if CombinePhone("", "") != "" {
		t.Fatal("expected empty")
	}
}
