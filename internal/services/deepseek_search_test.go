package services

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clanreach/internal/models"
)

// 两家搜索走同一套：搜到、额度用完、秘钥无效、太频繁、没填秘钥，行为都一样。
func TestBothSearchServicesBehaveTheSame(t *testing.T) {
	for provider, name := range map[string]string{"tavily": "Tavily 搜索", SearchDeepSeek: "DeepSeek 搜索"} {
		t.Run(provider, func(t *testing.T) {
			status, calls, other := 200, 0, 0
			var auth string
			mux := http.NewServeMux()
			answer := func(mine bool) http.HandlerFunc {
				return func(w http.ResponseWriter, r *http.Request) {
					if !mine {
						other++
					}
					calls++
					auth = r.Header.Get("Authorization")
					w.WriteHeader(status)
					_, _ = w.Write([]byte(`{"results":[{"title":"Moon Shop","url":"https://moon.test","content":"text","snippet":"短","summary":"text"}]}`))
				}
			}
			mux.HandleFunc("/tavily", answer(provider == "tavily"))
			mux.HandleFunc("/tools/search", answer(provider == SearchDeepSeek))
			mux.HandleFunc("/chat/completions", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(goodScore)) })
			srv := httptest.NewServer(mux)
			defer srv.Close()
			oldT, oldD := tavilySearchURL, deepseekToolsURL
			tavilySearchURL, deepseekToolsURL = srv.URL+"/tavily", srv.URL+"/tools"
			defer func() { tavilySearchURL, deepseekToolsURL = oldT, oldD }()

			ds := &DeepSeekClient{APIKey: "ai", Model: "m", AIProvider: AIProviderOpenAI, BaseURL: srv.URL}
			opts := func() CustomerResearchOptions {
				return CustomerResearchOptions{BrandURL: srv.URL, SearchProvider: provider, TavilyAPIKey: "t-key", DeepSeekSearchKey: "d-key", Health: NewServiceHealth("", nil, nil, nil)}
			}
			shop := models.Customer{StoreName: "Moon Shop"}
			got, err := GradeStore(shop, "", opts(), ds, false)
			if err != nil || got.SearchNote != "" || got.FitScore != 8 || calls != 2 {
				t.Fatalf("%+v %v 搜了 %d 次", got, err, calls)
			}
			if provider == SearchDeepSeek && auth != "Bearer d-key" {
				t.Fatal("秘钥没带对")
			}
			for code, want := range map[int]string{
				401: name + "秘钥无效，到设置页改，或在设置里换一家搜索服务",
				402: name + "余额不足，去 " + strings.Fields(name)[0] + " 后台充值，或在设置里换一家搜索服务",
			} {
				status, calls = code, 0
				o := opts()
				_, err := GradeStore(shop, "", o, ds, false)
				if err == nil || !strings.HasSuffix(err.Error(), want) || calls != 1 || o.Health.Troubles()[0] != want {
					t.Errorf("%d: %v（%d 次）", code, err, calls)
				}
			}
			status = 429
			if _, err := GradeStore(shop, "", opts(), ds, false); AsCallError(err) == nil || AsCallError(err).Kind != CallBusy || !AsCallError(err).Limited {
				t.Errorf("429 应该放慢重试：%v", err)
			}
			if other != 0 {
				t.Errorf("出错时偷偷换了另一家：%d 次", other)
			}
			o := opts()
			o.TavilyAPIKey, o.DeepSeekSearchKey, o.SerperAPIKey = "", "", "s-key"
			if NewWebSearchProvider(o) != nil {
				t.Error("选的那家没秘钥时，不该换成别家")
			}
			if _, err := GradeStore(shop, "", o, ds, false); err == nil || !strings.Contains(err.Error(), name+"还没填秘钥") {
				t.Error(err)
			}
		})
	}
}

// 官网自己打不开时，选了 DeepSeek 才用它抓；抓不到、被拒绝是这个网页的事，不算服务坏了。
func TestDeepSeekFetchesSiteWeCannotOpen(t *testing.T) {
	status, fetched, asked := 200, 0, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/tools/fetch":
			fetched++
			var in struct{ URL string }
			_ = json.NewDecoder(r.Body).Decode(&in)
			asked = in.URL
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"title":"Moon Shop | Jewelry","content":"Handmade necklaces. hello@moon.test https://www.instagram.com/moonshop"}`))
		case "/tools/search":
			_, _ = w.Write([]byte(`{"results":[]}`))
		case "/chat/completions":
			_, _ = w.Write([]byte(goodScore))
		}
	}))
	defer srv.Close()
	old := deepseekToolsURL
	deepseekToolsURL = srv.URL + "/tools"
	defer func() { deepseekToolsURL = old }()
	allowLocalSites(t)
	const site = "http://127.0.0.1:1"
	ds := &DeepSeekClient{APIKey: "ai", Model: "m", AIProvider: AIProviderOpenAI, BaseURL: srv.URL}
	o := CustomerResearchOptions{BrandURL: srv.URL, SearchProvider: SearchDeepSeek, DeepSeekSearchKey: "d", Health: NewServiceHealth("", nil, nil, nil)}
	shop := models.Customer{StoreName: "Moon Shop", Website: site}
	if _, err := GradeStore(shop, "", o, ds, false); err != nil || fetched != 1 || asked != site {
		t.Fatalf("%v %d %s", err, fetched, asked)
	}
	info := FindStoreInfoWith("", site, o.PageFetcher())
	if info.StoreName != "Moon Shop" || info.Instagram == "" || info.TryLater != nil {
		t.Fatalf("%+v", info)
	}
	for _, status = range []int{403, 404} {
		if _, err := GradeStore(shop, "", o, ds, false); err == nil || err.Error() != "官网打不开" || len(o.Health.Troubles()) != 0 {
			t.Fatalf("%d: %v %v", status, err, o.Health.Troubles())
		}
	}
	o.SearchProvider = "tavily"
	if o.PageFetcher() != nil {
		t.Fatal("选 Tavily 时应该和原来一样")
	}
}
