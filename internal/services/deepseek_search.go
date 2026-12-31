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

// SearchDeepSeek 是设置里「DeepSeek 搜索」的值。文档：https://api-docs.deepseek.com/zh-cn/guides/search/
const SearchDeepSeek = "deepseek"

// 只发给 DeepSeek 官方地址；测试时换成本地模拟服务。
var deepseekToolsURL = "https://api.deepseek.com/v1/tools"

// DeepSeekSearchClient 用 DeepSeek 搜网页、抓网页，按成功次数计费。
type DeepSeekSearchClient struct {
	APIKey string
}

func (c *DeepSeekSearchClient) Name() string { return SearchDeepSeek }

func (c *DeepSeekSearchClient) Search(query string, num int) ([]SearchResult, error) {
	if num <= 0 {
		num = 5
	}
	status, header, data, err := c.post("/search", map[string]any{"query": query, "count": min(num, 50)})
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, apiFailure(searchServiceName(c.Name()), status, header, data, fmt.Errorf("DeepSeek 搜索 HTTP %d: %s", status, truncateErrBody(data)))
	}
	var res struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Snippet string `json:"snippet"`
			Summary string `json:"summary"`
		} `json:"results"`
	}
	if err := json.Unmarshal(data, &res); err != nil {
		return nil, fmt.Errorf("DeepSeek 搜索返回内容无法解析: %w", err)
	}
	var list []SearchResult
	for _, r := range res.Results {
		text := strings.TrimSpace(r.Summary) // 长摘要，适合给 AI 看
		if text == "" {
			text = r.Snippet
		}
		list = append(list, SearchResult{Title: r.Title, Link: r.URL, Snippet: text})
	}
	return list, nil
}

// Fetch 抓一个网页，返回标题和 Markdown 正文。抓不到（404）、被策略拒绝（403）是这个网页的问题，不算服务坏了。
func (c *DeepSeekSearchClient) Fetch(pageURL string) (title, content string, err error) {
	u, err := normalizeURL(pageURL)
	if err != nil {
		return "", "", err
	}
	status, header, data, err := c.post("/fetch", map[string]any{"url": u})
	if err != nil {
		return "", "", err
	}
	if status != http.StatusOK {
		err := fmt.Errorf("DeepSeek 抓网页 HTTP %d: %s", status, truncateErrBody(data))
		if status == http.StatusForbidden || status == http.StatusNotFound {
			return "", "", err
		}
		return "", "", apiFailure(searchServiceName(c.Name()), status, header, data, err)
	}
	var page struct {
		Title   string `json:"title"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(data, &page); err != nil {
		return "", "", fmt.Errorf("DeepSeek 抓网页返回内容无法解析: %w", err)
	}
	if strings.TrimSpace(page.Content) == "" {
		return "", "", fmt.Errorf("DeepSeek 没抓到网页内容")
	}
	return page.Title, page.Content, nil
}

func (c *DeepSeekSearchClient) post(path string, in any) (int, http.Header, []byte, error) {
	body, err := json.Marshal(in)
	if err != nil {
		return 0, nil, nil, err
	}
	req, err := http.NewRequest(http.MethodPost, deepseekToolsURL+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 45 * time.Second}).Do(req)
	if err != nil {
		return 0, nil, nil, apiUnreachable(searchServiceName(c.Name()), fmt.Errorf("DeepSeek 搜索请求失败: %w", err))
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return 0, nil, nil, apiUnreachable(searchServiceName(c.Name()), err)
	}
	return resp.StatusCode, resp.Header, data, nil
}

// PageFetcher 是自己打不开官网时的后备：选了 DeepSeek 搜索才有，别的返回 nil。
func (o CustomerResearchOptions) PageFetcher() func(pageURL string) (title, content string, err error) {
	if o.SearchProvider != SearchDeepSeek || strings.TrimSpace(o.DeepSeekSearchKey) == "" {
		return nil
	}
	c := &DeepSeekSearchClient{APIKey: o.DeepSeekSearchKey}
	service := searchServiceName(c.Name())
	return func(pageURL string) (string, string, error) {
		if err := o.Health.skip(service); err != nil {
			return "", "", err
		}
		title, content, err := c.Fetch(pageURL)
		o.Health.Report(service, err)
		return title, content, err
	}
}
