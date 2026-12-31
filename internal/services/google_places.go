package services

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"clanreach/internal/models"
)

// 测试时换成本地模拟服务。
var placesTextSearchURL = "https://places.googleapis.com/v1/places:searchText"

type GooglePlacesClient struct {
	APIKey string
}

type PlaceResult struct {
	Name       string   `json:"name"`
	Address    string   `json:"address,omitempty"`
	Phone      string   `json:"phone,omitempty"`
	Website    string   `json:"website,omitempty"`
	GoogleMaps string   `json:"google_maps_uri,omitempty"`
	Types      []string `json:"types,omitempty"`
}

// SearchStore uses Places Text Search when the customer has a store name and location hints.
func (c *GooglePlacesClient) SearchStore(cust models.Customer, maxResults int) ([]PlaceResult, error) {
	if c.APIKey == "" {
		return nil, fmt.Errorf("未配置 Google Places API Key")
	}
	query := buildPlacesTextQuery(cust)
	if query == "" {
		return nil, nil
	}
	if maxResults <= 0 {
		maxResults = 3
	}
	if maxResults > 5 {
		maxResults = 5
	}

	return c.placesTextSearch(query, maxResults)
}

// SearchStoresInRegion discovers stores of the current industry in a country/region via Places Text Search.
func (c *GooglePlacesClient) SearchStoresInRegion(country, region string, maxResults int) ([]PlaceResult, error) {
	if c.APIKey == "" {
		return nil, fmt.Errorf("未配置 Google Places API Key")
	}
	country = strings.TrimSpace(country)
	region = strings.TrimSpace(region)
	if country == "" && region == "" {
		return nil, nil
	}
	if maxResults <= 0 {
		maxResults = 20
	}
	if maxResults > 20 {
		maxResults = 20
	}
	q := CurrentIndustry().Shop
	if region != "" {
		q += " in " + region
	}
	if country != "" {
		q += " " + country
	}
	return c.placesTextSearch(q, maxResults)
}

func (c *GooglePlacesClient) placesTextSearch(textQuery string, maxResults int) ([]PlaceResult, error) {
	query := map[string]interface{}{"textQuery": textQuery, "maxResultCount": maxResults}
	if t := CurrentIndustry().PlaceType; t != "" {
		query["includedType"] = t
	}
	body, _ := json.Marshal(query)
	req, err := http.NewRequest(http.MethodPost, placesTextSearchURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Goog-Api-Key", c.APIKey)
	req.Header.Set("X-Goog-FieldMask", "places.displayName,places.formattedAddress,places.nationalPhoneNumber,places.websiteUri,places.googleMapsUri,places.types")

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, apiUnreachable(svcPlaces, fmt.Errorf("Google Places 请求失败: %w", err))
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, apiFailure(svcPlaces, resp.StatusCode, resp.Header, data, formatPlacesAPIError(resp.StatusCode, data))
	}

	var parsed struct {
		Places []struct {
			DisplayName struct {
				Text string `json:"text"`
			} `json:"displayName"`
			FormattedAddress    string   `json:"formattedAddress"`
			NationalPhoneNumber string   `json:"nationalPhoneNumber"`
			WebsiteUri          string   `json:"websiteUri"`
			GoogleMapsUri       string   `json:"googleMapsUri"`
			Types               []string `json:"types"`
		} `json:"places"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, err
	}

	var out []PlaceResult
	for _, p := range parsed.Places {
		name := p.DisplayName.Text
		if name == "" && p.FormattedAddress == "" {
			continue
		}
		out = append(out, PlaceResult{
			Name:       name,
			Address:    p.FormattedAddress,
			Phone:      p.NationalPhoneNumber,
			Website:    p.WebsiteUri,
			GoogleMaps: p.GoogleMapsUri,
			Types:      p.Types,
		})
	}
	return out, nil
}

func buildPlacesTextQuery(cust models.Customer) string {
	name := strings.TrimSpace(cust.StoreName)
	if name == "" {
		return ""
	}
	var loc []string
	if s := strings.TrimSpace(cust.Address); s != "" {
		loc = append(loc, s)
	}
	if s := strings.TrimSpace(cust.State); s != "" {
		loc = append(loc, s)
	}
	if s := strings.TrimSpace(cust.ZipCode); s != "" {
		loc = append(loc, s)
	}
	if s := strings.TrimSpace(cust.Country); s != "" {
		loc = append(loc, s)
	}
	q := `"` + name + `" ` + CurrentIndustry().Shop
	if len(loc) > 0 {
		q += " " + strings.Join(loc, " ")
	}
	return q
}

func customerHasLocationHints(cust models.Customer) bool {
	return strings.TrimSpace(cust.StoreName) != "" &&
		(strings.TrimSpace(cust.Country) != "" ||
			strings.TrimSpace(cust.State) != "" ||
			strings.TrimSpace(cust.Address) != "")
}

const placesRefererRestrictionHint = "Google Places API Key 配置错误：当前 Key 限制了 HTTP 引荐来源，服务端调用需改为「IP 地址」或无应用限制（勿使用 HTTP 引荐来源网址）"

func formatPlacesAPIError(statusCode int, data []byte) error {
	body := truncateErrBody(data)
	lower := strings.ToLower(body)
	if statusCode == http.StatusForbidden {
		if strings.Contains(lower, "referer") || strings.Contains(lower, "permission_denied") {
			return fmt.Errorf("%s", placesRefererRestrictionHint)
		}
	}
	return fmt.Errorf("Google Places HTTP %d: %s", statusCode, body)
}
