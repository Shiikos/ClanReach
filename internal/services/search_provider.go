package services

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// WebSearchProvider returns normalized web search snippets for customer enrichment.
type WebSearchProvider interface {
	Search(query string, num int) ([]SearchResult, error)
	Name() string
}

// NewWebSearchProvider 按设置里选的用；选定的那家没填秘钥就不搜，不会偷偷换成别家。
// 从没选过（默认 serper）时，填了哪家的秘钥就用哪家。
func NewWebSearchProvider(o CustomerResearchOptions) WebSearchProvider {
	has := func(key string) bool { return strings.TrimSpace(key) != "" }
	switch strings.ToLower(strings.TrimSpace(o.SearchProvider)) {
	case SearchDeepSeek:
		if has(o.DeepSeekSearchKey) {
			return &DeepSeekSearchClient{APIKey: strings.TrimSpace(o.DeepSeekSearchKey)}
		}
		return nil
	case "tavily":
		if has(o.TavilyAPIKey) {
			return &TavilyClient{APIKey: o.TavilyAPIKey}
		}
		return nil
	case "exa":
		if has(o.ExaAPIKey) {
			return &ExaClient{APIKey: o.ExaAPIKey}
		}
		return nil
	}
	switch {
	case has(o.SerperAPIKey):
		return &SerperClient{APIKey: o.SerperAPIKey}
	case has(o.TavilyAPIKey):
		return &TavilyClient{APIKey: o.TavilyAPIKey}
	case has(o.ExaAPIKey):
		return &ExaClient{APIKey: o.ExaAPIKey}
	}
	return nil
}

// 测试时换成本地模拟服务。
var tavilySearchURL = "https://api.tavily.com/search"

type TavilyClient struct {
	APIKey string
}

func (c *TavilyClient) Name() string { return "tavily" }

func (c *TavilyClient) Search(query string, num int) ([]SearchResult, error) {
	if c.APIKey == "" {
		return nil, fmt.Errorf("未配置 Tavily API Key")
	}
	if num <= 0 {
		num = 5
	}
	body, _ := json.Marshal(map[string]interface{}{
		"api_key":     c.APIKey,
		"query":       query,
		"max_results": num,
		"search_depth": "basic",
	})
	req, err := http.NewRequest(http.MethodPost, tavilySearchURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 45 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, apiUnreachable(searchServiceName(c.Name()), fmt.Errorf("Tavily 请求失败: %w", err))
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, apiFailure(searchServiceName(c.Name()), resp.StatusCode, resp.Header, data, fmt.Errorf("Tavily HTTP %d: %s", resp.StatusCode, truncateErrBody(data)))
	}

	var result struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Content string `json:"content"`
		} `json:"results"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, err
	}
	var list []SearchResult
	for _, r := range result.Results {
		list = append(list, SearchResult{
			Title:   r.Title,
			Link:    r.URL,
			Snippet: r.Content,
		})
	}
	return list, nil
}

type ExaClient struct {
	APIKey string
}

func (c *ExaClient) Name() string { return "exa" }

func (c *ExaClient) Search(query string, num int) ([]SearchResult, error) {
	if c.APIKey == "" {
		return nil, fmt.Errorf("未配置 Exa API Key")
	}
	if num <= 0 {
		num = 5
	}
	body, _ := json.Marshal(map[string]interface{}{
		"query":      query,
		"numResults": num,
		"type":       "auto",
	})
	req, err := http.NewRequest(http.MethodPost, "https://api.exa.ai/search", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", c.APIKey)

	client := &http.Client{Timeout: 45 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, apiUnreachable(searchServiceName(c.Name()), fmt.Errorf("Exa 请求失败: %w", err))
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, apiFailure(searchServiceName(c.Name()), resp.StatusCode, resp.Header, data, fmt.Errorf("Exa HTTP %d: %s", resp.StatusCode, truncateErrBody(data)))
	}

	var result struct {
		Results []struct {
			Title string `json:"title"`
			URL   string `json:"url"`
			Text  string `json:"text"`
		} `json:"results"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, err
	}
	var list []SearchResult
	for _, r := range result.Results {
		snippet := r.Text
		if len(snippet) > 500 {
			snippet = snippet[:500] + "..."
		}
		list = append(list, SearchResult{
			Title:   r.Title,
			Link:    r.URL,
			Snippet: snippet,
		})
	}
	return list, nil
}

func (c *SerperClient) Name() string { return "serper" }
