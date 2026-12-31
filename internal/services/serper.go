package services

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

type SerperClient struct {
	APIKey string
}

type serperSearchRequest struct {
	Q   string `json:"q"`
	Num int    `json:"num"`
	Gl  string `json:"gl,omitempty"`
	Hl  string `json:"hl,omitempty"`
}

type serperSearchResponse struct {
	Organic []struct {
		Title   string `json:"title"`
		Link    string `json:"link"`
		Snippet string `json:"snippet"`
	} `json:"organic"`
}

type SearchResult struct {
	Title   string `json:"title"`
	Link    string `json:"link"`
	Snippet string `json:"snippet"`
}

func (c *SerperClient) Search(query string, num int) ([]SearchResult, error) {
	if c.APIKey == "" {
		return nil, fmt.Errorf("未配置 Serper API Key")
	}
	if num <= 0 {
		num = 5
	}
	if num > 10 {
		num = 10
	}

	body, err := json.Marshal(serperSearchRequest{Q: query, Num: num, Gl: "us", Hl: "en"})
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequest(http.MethodPost, "https://google.serper.dev/search", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-KEY", c.APIKey)

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, apiUnreachable(searchServiceName(c.Name()), fmt.Errorf("Serper 请求失败: %w", err))
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, apiFailure(searchServiceName(c.Name()), resp.StatusCode, resp.Header, data, fmt.Errorf("Serper HTTP %d: %s", resp.StatusCode, string(data)))
	}

	var result serperSearchResponse
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, err
	}

	var list []SearchResult
	for _, o := range result.Organic {
		if o.Snippet == "" && o.Title == "" {
			continue
		}
		list = append(list, SearchResult{
			Title:   o.Title,
			Link:    o.Link,
			Snippet: o.Snippet,
		})
	}
	return list, nil
}
