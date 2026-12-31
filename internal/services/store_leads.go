package services

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const storeLeadsAPIBase = "https://storeleads.app/json/api/v1/all/domain"

type StoreLeadsClient struct {
	APIKey  string
	BaseURL string // for tests; empty uses storeLeadsAPIBase
}

func (c *StoreLeadsClient) apiBase() string {
	if strings.TrimSpace(c.BaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	}
	return storeLeadsAPIBase
}

type StoreLeadsContact struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

type StoreLeadsProfile struct {
	Found        bool                `json:"found"`
	Domain       string              `json:"domain,omitempty"`
	Title        string              `json:"title,omitempty"`
	Platform     string              `json:"platform,omitempty"`
	Categories   []string            `json:"categories,omitempty"`
	CountryCode  string              `json:"country_code,omitempty"`
	City         string              `json:"city,omitempty"`
	ProductCount int                 `json:"product_count,omitempty"`
	Rank         int                 `json:"rank,omitempty"`
	Description  string              `json:"description,omitempty"`
	ContactPage  string              `json:"contact_page,omitempty"`
	Plan         string              `json:"plan,omitempty"`
	MerchantName string              `json:"merchant_name,omitempty"`
	Contacts     []StoreLeadsContact `json:"contacts,omitempty"`
	Error        string              `json:"error,omitempty"`
}

func (c *StoreLeadsClient) LookupDomain(domain string) (StoreLeadsProfile, error) {
	if c.APIKey == "" {
		return StoreLeadsProfile{}, fmt.Errorf("未配置 Store Leads API Key")
	}
	domain = strings.TrimSpace(domain)
	if domain == "" {
		return StoreLeadsProfile{}, fmt.Errorf("域名为空")
	}

	candidates := storeLeadsDomainCandidates(domain)
	var lastErr error
	for _, name := range candidates {
		profile, err := c.fetchDomain(name)
		if err == nil && profile.Found {
			return profile, nil
		}
		if err != nil {
			lastErr = err
		}
	}
	if lastErr != nil {
		return StoreLeadsProfile{Found: false, Error: lastErr.Error()}, nil
	}
	return StoreLeadsProfile{Found: false}, nil
}

func storeLeadsDomainCandidates(domain string) []string {
	domain = strings.TrimPrefix(strings.ToLower(domain), "www.")
	seen := map[string]bool{}
	var out []string
	for _, d := range []string{domain, "www." + domain} {
		if d == "" || seen[d] {
			continue
		}
		seen[d] = true
		out = append(out, d)
	}
	return out
}

func (c *StoreLeadsClient) fetchDomain(name string) (StoreLeadsProfile, error) {
	fields := "name,title,platform,categories,country_code,city,product_count,rank,description,contact_page,plan,merchant_name,contact_info"
	u := fmt.Sprintf("%s/%s?fields=%s", c.apiBase(), url.PathEscape(name), url.QueryEscape(fields))

	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return StoreLeadsProfile{}, err
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey)

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return StoreLeadsProfile{}, fmt.Errorf("Store Leads 请求失败: %w", err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return StoreLeadsProfile{}, err
	}
	if resp.StatusCode == http.StatusNotFound {
		return StoreLeadsProfile{Found: false}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return StoreLeadsProfile{}, fmt.Errorf("Store Leads HTTP %d: %s", resp.StatusCode, truncateErrBody(data))
	}

	var raw struct {
		Domain json.RawMessage `json:"domain"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return StoreLeadsProfile{}, fmt.Errorf("解析 Store Leads 响应失败: %w", err)
	}
	if len(raw.Domain) == 0 || string(raw.Domain) == "null" {
		return StoreLeadsProfile{Found: false}, nil
	}

	var d struct {
		Name         string   `json:"name"`
		Title        string   `json:"title"`
		Platform     string   `json:"platform"`
		Categories   []string `json:"categories"`
		CountryCode  string   `json:"country_code"`
		City         string   `json:"city"`
		ProductCount int      `json:"product_count"`
		Rank         int      `json:"rank"`
		Description  string   `json:"description"`
		ContactPage  string   `json:"contact_page"`
		Plan         string   `json:"plan"`
		MerchantName string   `json:"merchant_name"`
		ContactInfo  []struct {
			Type  string `json:"type"`
			Value string `json:"value"`
		} `json:"contact_info"`
	}
	if err := json.Unmarshal(raw.Domain, &d); err != nil {
		return StoreLeadsProfile{}, err
	}

	profile := StoreLeadsProfile{
		Found:        true,
		Domain:       d.Name,
		Title:        d.Title,
		Platform:     d.Platform,
		Categories:   d.Categories,
		CountryCode:  d.CountryCode,
		City:         d.City,
		ProductCount: d.ProductCount,
		Rank:         d.Rank,
		Description:  d.Description,
		ContactPage:  d.ContactPage,
		Plan:         d.Plan,
		MerchantName: d.MerchantName,
	}
	for _, ci := range d.ContactInfo {
		if strings.TrimSpace(ci.Value) == "" {
			continue
		}
		profile.Contacts = append(profile.Contacts, StoreLeadsContact{Type: ci.Type, Value: ci.Value})
		if len(profile.Contacts) >= 12 {
			break
		}
	}
	return profile, nil
}

func truncateErrBody(data []byte) string {
	s := strings.TrimSpace(string(data))
	if len(s) > 200 {
		return s[:200] + "..."
	}
	return s
}
