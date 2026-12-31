package services

import "testing"

func TestSiteNameAndType(t *testing.T) {
	if n := SiteNameFromHTML(`<html><head><title>Stella Gioielli | Fine Jewelry in Rome</title></head></html>`); n != "Stella Gioielli" {
		t.Fatalf("title name %q", n)
	}
	if n := SiteNameFromHTML(`<meta property="og:site_name" content="Gold &amp; Co">`); n != "Gold & Co" {
		t.Fatalf("og name %q", n)
	}
	if n := SiteNameFromHTML(`<title>Home</title>`); n != "" {
		t.Fatalf("generic title should be empty, got %q", n)
	}
	if st := ClassifyStoreType("Handmade jewelry: earrings, necklace and bracelet collections"); st != "珠宝首饰店" {
		t.Fatalf("type %q", st)
	}
	if st := ClassifyStoreType("Welcome to our shop"); st != "" {
		t.Fatalf("should not guess, got %q", st)
	}
	if ig := instagramFromSocial([]string{"https://instagram.com/p/abc"}, `<a href="https://www.instagram.com/bellagioielli/">`); ig != "https://instagram.com/bellagioielli" {
		t.Fatalf("ig %q", ig)
	}
}
