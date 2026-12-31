package services

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"clanreach/internal/models"
)

const goodScore = `{"choices":[{"message":{"content":"{\"fit_score\":8,\"worth_score\":8,\"summary_markdown\":\"ok\"}"}}]}`

func TestAICallErrorsAreClassified(t *testing.T) {
	for name, c := range map[string]struct {
		status int
		retry  string
		body   string
		kind   CallKind // 0 = 固定错误，不重试
		wait   time.Duration
	}{
		"太快":            {429, "7", `{"error":{"message":"slow down"}}`, CallBusy, 7 * time.Second},
		"太快，等待写在正文":     {429, "", `{"error":{"message":"You exceeded your current quota","details":[{"retryDelay": "34s"}]}}`, CallBusy, 34 * time.Second},
		"服务器出错且不是 JSON": {503, "", `<html>busy</html>`, CallBusy, 0},
		"额度用完（429）":     {429, "9", `{"error":{"message":"x","code":"insufficient_quota"}}`, CallStop, 0},
		"DeepSeek 余额不足": {402, "", `{"error":{"message":"Insufficient Balance"}}`, CallStop, 0},
		"秘钥无效":          {401, "", `{"error":{"message":"bad key"}}`, CallStop, 0},
		"请求本身不对":        {400, "", `{"error":{"message":"too long"}}`, 0, 0},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if c.retry != "" {
				w.Header().Set("Retry-After", c.retry)
			}
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(c.body))
		}))
		ds := &DeepSeekClient{APIKey: "k", Model: "m", AIProvider: AIProviderOpenAI, BaseURL: srv.URL}
		_, err := ds.ScoreProspectFit("{}")
		srv.Close()
		ce := AsCallError(err)
		if err == nil || (ce == nil) != (c.kind == 0) || (ce != nil && (ce.Kind != c.kind || (c.kind == CallBusy && ce.RetryAfter != c.wait))) {
			t.Errorf("%s: %#v %v", name, ce, err)
		}
	}
	ds := &DeepSeekClient{APIKey: "k", Model: "m", AIProvider: AIProviderOpenAI, BaseURL: "http://127.0.0.1:1"}
	if _, err := ds.ScoreProspectFit("{}"); AsCallError(err) == nil || AsCallError(err).Kind != CallBusy {
		t.Errorf("连不上 AI 应该等会儿再试: %v", err)
	}
}

func TestRetryAfterDate(t *testing.T) {
	now := time.Date(2026, 12, 23, 8, 0, 0, 0, time.UTC)
	h := http.Header{"Retry-After": {now.Add(90 * time.Second).Format(http.TimeFormat)}}
	if d := retryAfter(h, now); d != 90*time.Second {
		t.Fatal(d)
	}
}

// 官网：太忙、出错的过会儿再试，404、拒绝访问、域名不存在这些不反复试。
func TestSiteErrorsAreClassified(t *testing.T) {
	allowLocalSites(t)
	for status, want := range map[int]CallKind{429: CallLater, 503: CallLater, 404: 0, 403: 0} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
		_, err := GradeStore(models.Customer{StoreName: "X", Website: srv.URL}, "", CustomerResearchOptions{BrandURL: "http://127.0.0.1:1/"}, &DeepSeekClient{}, false)
		srv.Close()
		ce := AsCallError(err)
		if !errors.Is(err, ErrGradeSiteDown) || (ce == nil) != (want == 0) || (ce != nil && (ce.Kind != want || ce.Limited != (status == 429))) {
			t.Errorf("%d: %#v %v", status, ce, err)
		}
	}
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer slow.Close()
	if _, err := fetchHTMLWithin(slow.URL, 50*time.Millisecond); AsCallError(err) == nil {
		t.Errorf("超时应该过会儿再试: %v", err)
	}
	if _, err := fetchHTML("http://127.0.0.1:1"); err == nil || AsCallError(err) != nil {
		t.Errorf("拒绝连接是固定错误: %v", err)
	}
}

func TestStoreInfoTellsTemporaryFromBroken(t *testing.T) {
	allowLocalSites(t)
	status := 429
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
	defer srv.Close()
	if info := FindStoreInfo("", srv.URL); info.TryLater == nil || !info.TryLater.Limited {
		t.Fatalf("%+v", info)
	}
	status = 404
	if info := FindStoreInfo("", srv.URL); info.TryLater != nil {
		t.Fatalf("%+v", info)
	}
}
