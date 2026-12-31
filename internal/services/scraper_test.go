package services

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestExtractContactsFromHTML_JSONLD(t *testing.T) {
	html := `<html><head>
<script type="application/ld+json">{"@type":"Organization","email":"hello@jewelry.com","telephone":"+1 555-1234"}</script>
</head></html>`
	out := ExtractContactsFromHTML(html)
	if len(out.Emails) != 1 || out.Emails[0] != "hello@jewelry.com" {
		t.Fatalf("emails = %v", out.Emails)
	}
	if len(out.Phones) != 1 {
		t.Fatalf("phones = %v", out.Phones)
	}
}

func TestExtractContactsFromHTML_FiltersNoise(t *testing.T) {
	html := `contact@sentry.io and real@acme-jewelry.com`
	out := ExtractContactsFromHTML(html)
	if len(out.Emails) != 1 || out.Emails[0] != "real@acme-jewelry.com" {
		t.Fatalf("emails = %v", out.Emails)
	}
}

func TestExtractContactsFromHTML_Shopify(t *testing.T) {
	html := `<div class="shopify-section">cdn.shopify.com/s/files</div>`
	out := ExtractContactsFromHTML(html)
	if !out.IsShopify {
		t.Fatal("expected shopify detection")
	}
}

func TestProbeShopifyCatalog_Mock(t *testing.T) {
	allowLocalSites(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/products.json") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"products":[{"id":1},{"id":2},{"id":3}]}`))
	}))
	defer srv.Close()

	count, ok := ProbeShopifyCatalog(srv.URL)
	if !ok {
		t.Fatal("expected shopify catalog")
	}
	if count != 3 {
		t.Fatalf("count = %d", count)
	}
}

func TestIsNoiseEmail(t *testing.T) {
	if !isNoiseEmail("x@sentry.io") {
		t.Fatal("sentry should be noise")
	}
	if isNoiseEmail("buy@acme.com") {
		t.Fatal("acme should not be noise")
	}
}

func TestExtractContactsFromHTML_RejectsShopifyImageURLs(t *testing.T) {
	html := `<html><body>
<img src="//cdn.shopify.com/s/files/1/0123/files/img_4094_370x230@2x.jpg?v=174" alt="hero">
<p>Reach us at sales@shopsampleopr.com</p>
</body></html>`
	out := ExtractContactsFromHTML(html)
	if len(out.Emails) != 1 || out.Emails[0] != "sales@shopsampleopr.com" {
		t.Fatalf("emails = %v", out.Emails)
	}
}
