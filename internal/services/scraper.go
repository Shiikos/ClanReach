package services

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var (
	scriptStyleRegex  = regexp.MustCompile(`(?is)<script[^>]*>.*?</script>|<style[^>]*>.*?</style>|<noscript[^>]*>.*?</noscript>`)
	tagRegex          = regexp.MustCompile(`(?is)<[^>]+>`)
	spaceRegex        = regexp.MustCompile(`\s+`)
	mailtoRegex       = regexp.MustCompile(`(?i)mailto:([a-zA-Z0-9._%+\-]+@[a-zA-Z0-9.\-]+\.[a-zA-Z]{2,})`)
	telRegex          = regexp.MustCompile(`(?i)tel:([+\d\s\-().]+)`)
	emailRegex        = regexp.MustCompile(`[a-zA-Z0-9._%+\-]+@[a-zA-Z0-9.\-]+\.[a-zA-Z]{2,}`)
	socialRegex       = regexp.MustCompile(`(?i)https?://(?:www\.)?(instagram\.com|linkedin\.com|facebook\.com|pinterest\.com|tiktok\.com)/[^\s"'<>]+`)
	shopifyRegex      = regexp.MustCompile(`(?i)cdn\.shopify\.com|shopify-section|myshopify\.com`)
	jsonLDScriptRegex = regexp.MustCompile(`(?is)<script[^>]*type\s*=\s*["']application/ld\+json["'][^>]*>(.*?)</script>`)
)

var noiseEmailSubstrings = []string{
	"example.com", "sentry.io", "wixpress.com", "shopify.com", "schema.org",
	"email.com", "domain.com", "yourname@", "name@email",
	".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".ico", ".avif",
	"@2x", "@3x",
	"noreply@", "no-reply@", "donotreply@", "mailer-daemon",
}

var defaultContactPaths = []string{
	"/",
	"/contact",
	"/pages/contact",
	"/pages/contact-us",
	"/contact-us",
	"/about",
	"/about-us",
	"/wholesale",
	"/pages/wholesale",
	"/stockists",
}

// ExtractedContacts holds contact clues from HTML and optional Shopify catalog probe.
type ExtractedContacts struct {
	Emails       []string `json:"emails"`
	Phones       []string `json:"phones"`
	Social       []string `json:"social"`
	IsShopify    bool     `json:"is_shopify"`
	Platform     string   `json:"platform,omitempty"`
	ProductCount int      `json:"product_count,omitempty"`
}

// ScrapeWebsiteText fetches a URL and returns plain text (max ~3000 runes).
func ScrapeWebsiteText(rawURL string) (string, error) {
	html, err := fetchHTML(rawURL)
	if err != nil {
		return "", err
	}
	return htmlToText(html), nil
}

// ScrapeWebsiteMultiPaths crawls common paths on a site and returns combined text + contacts.
func ScrapeWebsiteMultiPaths(rawURL string) (combinedText string, contacts ExtractedContacts, scrapedURLs []string, err error) {
	base, err := normalizeURL(rawURL)
	if err != nil {
		return "", contacts, nil, err
	}

	var homeErr error
	seenURL := make(map[string]bool)
	var textParts []string
	contactSet := struct {
		emails map[string]bool
		phones map[string]bool
		social map[string]bool
	}{map[string]bool{}, map[string]bool{}, map[string]bool{}}

	for _, path := range defaultContactPaths {
		pageURL := base
		if path != "/" {
			pageURL = strings.TrimRight(base, "/") + path
		}
		if seenURL[pageURL] {
			continue
		}
		seenURL[pageURL] = true

		html, fetchErr := fetchHTML(pageURL)
		if fetchErr != nil {
			if homeErr == nil {
				homeErr = fetchErr
			}
			// 首页连都连不上，或者指向内网，后面几页也一样，不一页页等超时。
			var ue *url.Error
			if path == "/" && (errors.As(fetchErr, &ue) || errors.Is(fetchErr, errPrivateHost)) {
				return "", contacts, nil, fmt.Errorf("无法访问该网站: %w", fetchErr)
			}
			continue
		}
		scrapedURLs = append(scrapedURLs, pageURL)

		extracted := ExtractContactsFromHTML(html)
		for _, e := range extracted.Emails {
			contactSet.emails[e] = true
		}
		for _, p := range extracted.Phones {
			contactSet.phones[p] = true
		}
		for _, s := range extracted.Social {
			contactSet.social[s] = true
		}
		if extracted.IsShopify {
			contacts.IsShopify = true
		}

		text := htmlToText(html)
		if text != "" {
			textParts = append(textParts, fmt.Sprintf("--- %s ---\n%s", pageURL, text))
		}
	}

	for k := range contactSet.emails {
		contacts.Emails = append(contacts.Emails, k)
	}
	for k := range contactSet.phones {
		contacts.Phones = append(contacts.Phones, k)
	}
	for k := range contactSet.social {
		contacts.Social = append(contacts.Social, k)
	}

	if count, isShopify := ProbeShopifyCatalog(base); isShopify || contacts.IsShopify {
		contacts.IsShopify = true
		contacts.Platform = "shopify"
		if count > 0 {
			contacts.ProductCount = count
		}
	}

	combined := strings.Join(textParts, "\n\n")
	runes := []rune(combined)
	if len(runes) > 6000 {
		combined = string(runes[:6000])
	}
	if len(scrapedURLs) == 0 {
		return "", contacts, nil, fmt.Errorf("无法访问该网站: %w", homeErr)
	}
	return combined, contacts, scrapedURLs, nil
}

// ProbeShopifyCatalog fetches /products.json to detect Shopify and estimate catalog size.
func ProbeShopifyCatalog(baseURL string) (productCount int, isShopify bool) {
	base, err := normalizeURL(baseURL)
	if err != nil {
		return 0, false
	}
	probeURL := strings.TrimRight(base, "/") + "/products.json?limit=250"

	client := siteClientWithin(12 * time.Second)
	req, err := http.NewRequest(http.MethodGet, probeURL, nil)
	if err != nil {
		return 0, false
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return 0, false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, false
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, false
	}

	var parsed struct {
		Products []json.RawMessage `json:"products"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil || len(parsed.Products) == 0 {
		return 0, false
	}
	return len(parsed.Products), true
}

// ExtractContactsFromHTML parses emails, phones, and social links from raw HTML.
func ExtractContactsFromHTML(html string) ExtractedContacts {
	var out ExtractedContacts
	seenEmail := map[string]bool{}
	seenPhone := map[string]bool{}
	seenSocial := map[string]bool{}

	addEmail := func(e string) {
		e = strings.ToLower(strings.TrimSpace(e))
		if e == "" || seenEmail[e] || !IsPlausibleEmail(e) {
			return
		}
		seenEmail[e] = true
		out.Emails = append(out.Emails, e)
	}
	addPhone := func(p string) {
		p = strings.TrimSpace(p)
		if len(p) < 7 || seenPhone[p] {
			return
		}
		seenPhone[p] = true
		out.Phones = append(out.Phones, p)
	}
	addSocial := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seenSocial[s] {
			return
		}
		seenSocial[s] = true
		out.Social = append(out.Social, s)
	}

	for _, m := range mailtoRegex.FindAllStringSubmatch(html, -1) {
		addEmail(m[1])
	}
	for _, m := range telRegex.FindAllStringSubmatch(html, -1) {
		addPhone(m[1])
	}
	for _, m := range emailRegex.FindAllString(html, -1) {
		addEmail(m)
	}
	for _, m := range socialRegex.FindAllString(html, -1) {
		addSocial(m)
	}
	extractJSONLDContacts(html, addEmail, addPhone)

	if shopifyRegex.MatchString(html) {
		out.IsShopify = true
	}
	return out
}

func isNoiseEmail(email string) bool {
	for _, noise := range noiseEmailSubstrings {
		if strings.Contains(email, noise) {
			return true
		}
	}
	return false
}

func extractJSONLDContacts(html string, addEmail func(string), addPhone func(string)) {
	for _, block := range jsonLDScriptRegex.FindAllStringSubmatch(html, -1) {
		if len(block) < 2 {
			continue
		}
		raw := strings.TrimSpace(block[1])
		if raw == "" {
			continue
		}
		var obj interface{}
		if err := json.Unmarshal([]byte(raw), &obj); err != nil {
			continue
		}
		walkJSONLD(obj, addEmail, addPhone)
	}
}

func walkJSONLD(v interface{}, addEmail func(string), addPhone func(string)) {
	switch t := v.(type) {
	case map[string]interface{}:
		if email, ok := t["email"].(string); ok {
			addEmail(email)
		}
		if phone, ok := t["telephone"].(string); ok {
			addPhone(phone)
		}
		if contact, ok := t["contactPoint"].(map[string]interface{}); ok {
			walkJSONLD(contact, addEmail, addPhone)
		}
		if contacts, ok := t["contactPoint"].([]interface{}); ok {
			for _, c := range contacts {
				walkJSONLD(c, addEmail, addPhone)
			}
		}
		for _, val := range t {
			walkJSONLD(val, addEmail, addPhone)
		}
	case []interface{}:
		for _, item := range t {
			walkJSONLD(item, addEmail, addPhone)
		}
	}
}

func fetchHTML(rawURL string) (string, error) {
	u, err := normalizeURL(rawURL)
	if err != nil {
		return "", err
	}

	client := siteClientWithin(15 * time.Second)
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")

	resp, err := client.Do(req)
	if err != nil {
		return "", siteUnreachable(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return "", siteStatus(resp, fmt.Errorf("HTTP status %d", resp.StatusCode))
	}

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return "", err
	}
	return string(bodyBytes), nil
}

func htmlToText(html string) string {
	html = scriptStyleRegex.ReplaceAllString(html, " ")
	text := tagRegex.ReplaceAllString(html, " ")
	text = spaceRegex.ReplaceAllString(text, " ")
	text = strings.TrimSpace(text)
	runes := []rune(text)
	if len(runes) > 3000 {
		return string(runes[:3000])
	}
	return text
}

func normalizeURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("empty URL")
	}
	if !strings.HasPrefix(raw, "http://") && !strings.HasPrefix(raw, "https://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if u.Host == "" {
		return "", fmt.Errorf("invalid URL")
	}
	u.Fragment = ""
	return u.String(), nil
}
