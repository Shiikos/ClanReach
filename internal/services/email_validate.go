package services

import (
	"regexp"
	"strings"
)

var (
	retinaSuffixRegex = regexp.MustCompile(`(?i)@\d+x`)
	imageSizeRegex    = regexp.MustCompile(`(?i)(?:^|_)\d+x\d+`)
	emailInTextRegex  = regexp.MustCompile(`(?i)[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,24}`)
)

var imageEmailTLDs = map[string]struct{}{
	"jpg": {}, "jpeg": {}, "png": {}, "gif": {}, "webp": {},
	"svg": {}, "ico": {}, "avif": {}, "bmp": {},
}

// IsPlausibleEmail returns true when the string looks like a real contact email.
func IsPlausibleEmail(email string) bool {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" || !strings.Contains(email, "@") {
		return false
	}
	if isNoiseEmail(email) {
		return false
	}
	if retinaSuffixRegex.MatchString(email) {
		return false
	}

	local, domain, ok := splitEmailParts(email)
	if !ok {
		return false
	}
	if strings.HasPrefix(local, "img_") || imageSizeRegex.MatchString(local) {
		return false
	}
	if !stringHasLetter(domain) {
		return false
	}

	tld := emailTLD(domain)
	if tld == "" || len(tld) < 2 || len(tld) > 24 {
		return false
	}
	if _, isImage := imageEmailTLDs[tld]; isImage {
		return false
	}
	for _, r := range tld {
		if r < 'a' || r > 'z' {
			return false
		}
	}

	host := strings.TrimSuffix(domain, "."+tld)
	if host == "" || !stringHasLetter(host) {
		return false
	}
	return true
}

// SanitizeEmail returns the email if plausible, otherwise empty.
func SanitizeEmail(email string) string {
	email = strings.TrimSpace(email)
	if IsPlausibleEmail(email) {
		return strings.ToLower(email)
	}
	return ""
}

// SplitEmails splits a cell value into distinct plausible email addresses.
func SplitEmails(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}

	parts := strings.FieldsFunc(raw, isEmailDelimiter)
	seen := make(map[string]struct{})
	var out []string
	add := func(email string) {
		if email == "" {
			return
		}
		if _, ok := seen[email]; ok {
			return
		}
		seen[email] = struct{}{}
		out = append(out, email)
	}

	for _, part := range parts {
		add(SanitizeEmail(normalizeEmailToken(part)))
	}

	if len(out) == 0 && strings.Contains(raw, "@") {
		for _, match := range emailInTextRegex.FindAllString(raw, -1) {
			add(SanitizeEmail(normalizeEmailToken(match)))
		}
	}
	return out
}

func isEmailDelimiter(r rune) bool {
	switch r {
	case ',', ';', '，', '；', '、', '|', '/', '\\',
		' ', '\t', '\n', '\r', '\u00a0', '\u3000':
		return true
	default:
		return false
	}
}

func normalizeEmailToken(token string) string {
	token = strings.TrimSpace(token)
	if token == "" {
		return ""
	}
	lower := strings.ToLower(token)
	if strings.HasPrefix(lower, "mailto:") {
		token = token[len("mailto:"):]
		token = strings.TrimSpace(token)
	}

	if lt := strings.Index(token, "<"); lt >= 0 {
		if gt := strings.LastIndex(token, ">"); gt > lt {
			token = token[lt+1 : gt]
		}
	}

	token = strings.Trim(token, `"'()[]{}<>`)
	token = strings.TrimRight(token, ".,，。;；:：!！?？")
	token = strings.TrimLeft(token, ".,，。;；:：")
	return strings.TrimSpace(token)
}

func splitEmailParts(email string) (local, domain string, ok bool) {
	at := strings.LastIndex(email, "@")
	if at <= 0 || at == len(email)-1 {
		return "", "", false
	}
	local = email[:at]
	domain = email[at+1:]
	if local == "" || domain == "" || !strings.Contains(domain, ".") {
		return "", "", false
	}
	return local, domain, true
}

func emailTLD(domain string) string {
	dot := strings.LastIndex(domain, ".")
	if dot < 0 || dot == len(domain)-1 {
		return ""
	}
	return domain[dot+1:]
}

func stringHasLetter(s string) bool {
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			return true
		}
	}
	return false
}
