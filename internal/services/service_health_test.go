package services

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clanreach/internal/models"
)

// 每种失败都说清楚是哪个服务、什么原因、去哪里处理。
func TestSearchTroubleSaysWhichAndWhy(t *testing.T) {
	const places, tavily = svcPlaces, "Tavily 搜索"
	for _, c := range []struct {
		service string
		status  int
		body    string
		want    string // 空 = 不是额度或秘钥问题
	}{
		{places, 403, `{"error":{"message":"Requests from referer \u003cempty\u003e are blocked.","status":"PERMISSION_DENIED"}}`, "Google 地图秘钥限制了使用来源，去 Google Cloud 把这个秘钥的「应用限制」改成「无」或服务器 IP"},
		{places, 403, `{"error":{"message":"Places API (New) has not been used in project 1 before","details":[{"reason":"SERVICE_DISABLED"}]}}`, "Google 地图接口没开通，去 Google Cloud 开通 Places API (New)"},
		{places, 403, `{"error":{"message":"This API method requires billing","details":[{"reason":"BILLING_DISABLED"}]}}`, "Google 地图没开通结算，去 Google Cloud 开通结算"},
		{places, 403, `{"error":{"details":[{"reason":"API_KEY_SERVICE_BLOCKED"}]}}`, "Google 地图秘钥没有勾选这个接口，去 Google Cloud 给这个秘钥勾上 Places API (New)"},
		{places, 400, `{"error":{"message":"API key not valid. Please pass a valid API key.","details":[{"reason":"API_KEY_INVALID"}]}}`, "Google 地图秘钥无效，到设置页改"},
		{places, 429, `{"error":{"message":"Quota exceeded for quota metric 'SearchTextRequest' and limit 'SearchTextRequest per day'"}}`, "Google 地图今天的额度用完了，过了今天会自动恢复"},
		{places, 429, `{"error":{"message":"Quota exceeded ... per minute"}}`, ""},
		{tavily, 401, `{"detail":{"error":"Unauthorized: missing or invalid API key."}}`, "Tavily 搜索秘钥无效，到设置页改，或在设置里换一家搜索服务"},
		{tavily, 432, `{"detail":{"error":"This request exceeds your plan's set usage limit."}}`, "Tavily 搜索额度用完了，去 Tavily 后台充值，或在设置里换一家搜索服务"},
		{tavily, 433, `{}`, "Tavily 搜索额度用完了，去 Tavily 后台充值，或在设置里换一家搜索服务"},
		{tavily, 403, `{}`, "Tavily 搜索拒绝了请求，去 Tavily 后台检查秘钥和权限，或在设置里换一家搜索服务"},
		{tavily, 400, `{}`, ""},
		{tavily, 429, `{}`, ""},
	} {
		ce := AsCallError(apiFailure(c.service, c.status, http.Header{}, []byte(c.body), http.ErrAbortHandler))
		got := ""
		if ce != nil && ce.Kind == CallStop {
			got = ce.Text()
		}
		if got != c.want {
			t.Errorf("%s %d: %q", c.service, c.status, got)
		}
	}
}

type fakeAPIs struct {
	placesStatus, tavilyStatus, places, tavily, ai int
	hit                                            string
}

func startFakeAPIs(t *testing.T) (*fakeAPIs, CustomerResearchOptions, *DeepSeekClient) {
	f := &fakeAPIs{placesStatus: 200, tavilyStatus: 200}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/places":
			f.places++
			w.WriteHeader(f.placesStatus)
			if f.placesStatus == 403 {
				_, _ = w.Write([]byte(`{"error":{"message":"Requests from referer <empty> are blocked. key AIzaSECRET123","status":"PERMISSION_DENIED"}}`))
				return
			}
			_, _ = w.Write([]byte(`{}`))
		case "/tavily":
			f.tavily++
			w.WriteHeader(f.tavilyStatus)
			_, _ = w.Write([]byte(`{"results":[{"title":"` + f.hit + `","url":"https://x.test","content":"shop"}]}`))
		case "/chat/completions":
			f.ai++
			_, _ = w.Write([]byte(goodScore))
		}
	}))
	oldP, oldT := placesTextSearchURL, tavilySearchURL
	placesTextSearchURL, tavilySearchURL = srv.URL+"/places", srv.URL+"/tavily"
	t.Cleanup(func() { placesTextSearchURL, tavilySearchURL = oldP, oldT; srv.Close() })
	return f, CustomerResearchOptions{BrandURL: srv.URL, GooglePlacesAPIKey: "fake", TavilyAPIKey: "fake", SearchProvider: "tavily"},
		&DeepSeekClient{APIKey: "fake", Model: "m", AIProvider: AIProviderOpenAI, BaseURL: srv.URL}
}

func TestBrokenPlacesIsNamedPausedAndRecovers(t *testing.T) {
	f, opts, ds := startFakeAPIs(t)
	now := time.Now()
	var saved, log string
	fixed := 0
	opts.Health = NewServiceHealth("", func(s string) { saved = s }, func(text, detail string) { log += text + detail }, func(string) { fixed++ })
	opts.Health.now = func() time.Time { return now }
	f.placesStatus = 403
	shop := models.Customer{StoreName: "KELMAR JEWELRY INC.", State: "FL"}

	_, err := GradeStore(shop, "", opts, ds, false)
	const trouble = "Google 地图秘钥限制了使用来源，去 Google Cloud 把这个秘钥的「应用限制」改成「无」或服务器 IP"
	if err == nil || err.Error() != "没有官网，也没查到这家店的资料；"+trouble {
		t.Fatal(err)
	}
	if !strings.Contains(log, trouble) || strings.Contains(log, "SECRET") {
		t.Fatalf("日志不对：%s", log)
	}

	f.hit = "Kelmar Jewelry - New Smyrna Beach" // 网上不写 INC.，也要认得出
	got, err := GradeStore(shop, "", opts, ds, false)
	if err != nil || got.SearchNote != trouble {
		t.Fatalf("%q %v", got.SearchNote, err)
	}
	if f.places != 1 {
		t.Fatalf("坏了还在反复调用：%d", f.places)
	}
	// 重启后提示还在，并且会真的再试一次；修好了就自动接着用。
	h := NewServiceHealth(saved, nil, nil, func(string) { fixed++ })
	if tr := h.Troubles(); len(tr) != 1 || tr[0] != trouble {
		t.Fatal(tr)
	}
	opts.Health, f.placesStatus = h, 200
	got, err = GradeStore(shop, "", opts, ds, false)
	if err != nil || got.SearchNote != "" || len(h.Troubles()) != 0 || fixed != 1 || f.places != 2 {
		t.Fatalf("%q %v %v %d %d", got.SearchNote, err, h.Troubles(), fixed, f.places)
	}
}

func TestBrokenServiceIsTriedAgainAfterAWhile(t *testing.T) {
	f, opts, ds := startFakeAPIs(t)
	now := time.Now()
	opts.Health = NewServiceHealth("", nil, nil, nil)
	opts.Health.now = func() time.Time { return now }
	f.tavilyStatus = 432
	shop := models.Customer{StoreName: "Some Shop"}
	run := func() { _, _ = GradeStore(shop, "", opts, ds, false) }
	run()
	run()
	if f.tavily != 1 {
		t.Fatal(f.tavily)
	}
	now = now.Add(brokenServiceWait + time.Second)
	run()
	opts.Health.RetryNow()
	run()
	if f.tavily != 3 {
		t.Fatalf("过了一小时、或用户自己点了，都该再试：%d", f.tavily)
	}
}

func TestTrimLegalSuffix(t *testing.T) {
	for in, want := range map[string]string{"KELMAR JEWELRY INC.": "KELMAR JEWELRY", "GOLD CENTER, THE": "GOLD CENTER", "Gallery Inc": "Gallery Inc", "Wire and Wings": "Wire and Wings"} {
		if got := trimLegalSuffix(in); got != want {
			t.Errorf("%q → %q", in, got)
		}
	}
}
