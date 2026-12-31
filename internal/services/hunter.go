package services

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

const hunterDomainSearchURL = "https://api.hunter.io/v2/domain-search"

type HunterClient struct {
	APIKey  string
	BaseURL string // for tests
}

type hunterEmail struct {
	Value      string `json:"value"`
	Type       string `json:"type"`
	Confidence int    `json:"confidence"`
}

// DomainSearch returns business emails for a domain, highest confidence first.
func (c *HunterClient) DomainSearch(domain string, limit int) ([]string, error) {
	if c.APIKey == "" {
		return nil, fmt.Errorf("未配置 Hunter API Key")
	}
	domain = strings.TrimSpace(strings.ToLower(domain))
	if domain == "" {
		return nil, fmt.Errorf("域名为空")
	}
	if limit <= 0 {
		limit = 5
	}
	if limit > 10 {
		limit = 10
	}

	base := hunterDomainSearchURL
	if strings.TrimSpace(c.BaseURL) != "" {
		base = strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	}

	u, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("domain", domain)
	q.Set("api_key", c.APIKey)
	q.Set("limit", fmt.Sprintf("%d", limit))
	u.RawQuery = q.Encode()

	req, err := http.NewRequest(http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Hunter 请求失败: %w", err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Hunter HTTP %d: %s", resp.StatusCode, truncateErrBody(data))
	}

	var parsed struct {
		Data struct {
			Emails []hunterEmail `json:"emails"`
		} `json:"data"`
		Errors []struct {
			ID      string `json:"id"`
			Code    int    `json:"code"`
			Details string `json:"details"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, fmt.Errorf("解析 Hunter 响应失败: %w", err)
	}
	if len(parsed.Errors) > 0 {
		return nil, fmt.Errorf("Hunter API: %s", parsed.Errors[0].Details)
	}

	sort.Slice(parsed.Data.Emails, func(i, j int) bool {
		return parsed.Data.Emails[i].Confidence > parsed.Data.Emails[j].Confidence
	})

	var out []string
	seen := map[string]bool{}
	for _, e := range parsed.Data.Emails {
		email := strings.ToLower(strings.TrimSpace(e.Value))
		if email == "" || !IsPlausibleEmail(email) || seen[email] {
			continue
		}
		seen[email] = true
		out = append(out, email)
	}
	return out, nil
}

// HasBusinessEmail returns true if any scraped email is a non-free provider address.
func HasBusinessEmail(emails []string) bool {
	for _, e := range emails {
		e = strings.TrimSpace(strings.ToLower(e))
		if e == "" || !strings.Contains(e, "@") {
			continue
		}
		if !IsFreeEmailDomain(EmailDomain(e)) {
			return true
		}
	}
	return false
}

// MergeEmails prepends new emails not already present.
func MergeEmails(existing, added []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, e := range added {
		e = strings.ToLower(strings.TrimSpace(e))
		if e == "" || seen[e] {
			continue
		}
		seen[e] = true
		out = append(out, e)
	}
	for _, e := range existing {
		e = strings.ToLower(strings.TrimSpace(e))
		if e == "" || seen[e] {
			continue
		}
		seen[e] = true
		out = append(out, e)
	}
	return out
}
