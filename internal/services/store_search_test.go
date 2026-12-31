package services

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

// fakeWeb 是本地模拟的互联网：几个网站、两家网页搜索和 Google 地图。不连外网，秘钥都是假的。
type fakeWeb struct {
	sites   map[string]string // 域名 → 首页；没有的都打不开（403）
	results []SearchResult    // 网页搜索的结果
	places  []PlaceResult
	fetches map[string]string // DeepSeek 能代抓的网页
	status  int               // 网页搜索的状态码，0 = 200
	mapCode int               // 地图的状态码，0 = 200

	mu  sync.Mutex // 管 log：官网的几个页面是同时打开的
	log webLog
}

// webLog 记着假服务器收到过什么。测试里用 seen 读，不要直接读 w.log。
type webLog struct {
	queries []string
	maps    []string
	fetched []string
	opened  map[string]bool
	wrong   int // 用错了搜索服务
}

// note 在锁里记一笔，不要在里面写响应。
func (w *fakeWeb) note(f func(l *webLog)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	f(&w.log)
}

// seen 返回到现在为止的记录，是拷贝。
func (w *fakeWeb) seen() webLog {
	w.mu.Lock()
	defer w.mu.Unlock()
	l := w.log
	l.queries, l.maps, l.fetched, l.opened = slices.Clone(l.queries), slices.Clone(l.maps), slices.Clone(l.fetched), maps.Clone(l.opened)
	return l
}

// forget 清掉搜索和地图的记录，重新数。
func (w *fakeWeb) forget() {
	w.note(func(l *webLog) { l.queries, l.maps = nil, nil })
}

func newFakeWeb(t *testing.T, provider string) (*fakeWeb, CustomerResearchOptions) {
	t.Helper()
	w := &fakeWeb{sites: map[string]string{}, fetches: map[string]string{}, log: webLog{opened: map[string]bool{}}}
	search := func(name string) http.HandlerFunc {
		return func(rw http.ResponseWriter, r *http.Request) {
			var in struct{ Query string }
			_ = json.NewDecoder(r.Body).Decode(&in)
			w.note(func(l *webLog) {
				if name != provider {
					l.wrong++
				}
				l.queries = append(l.queries, in.Query)
			})
			if w.status != 0 {
				rw.WriteHeader(w.status)
				return
			}
			var list []map[string]string
			for _, x := range w.results {
				list = append(list, map[string]string{"title": x.Title, "url": x.Link, "content": x.Snippet, "summary": x.Snippet})
			}
			_ = json.NewEncoder(rw).Encode(map[string]any{"results": list})
		}
	}
	api := http.NewServeMux()
	api.HandleFunc("/tavily", search("tavily"))
	api.HandleFunc("/tools/search", search(SearchDeepSeek))
	api.HandleFunc("/tools/fetch", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ URL string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		w.note(func(l *webLog) { l.fetched = append(l.fetched, in.URL) })
		text, ok := w.fetches[in.URL]
		if !ok {
			rw.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(rw).Encode(map[string]string{"title": "t", "content": text})
	})
	api.HandleFunc("/places", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ TextQuery string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		w.note(func(l *webLog) { l.maps = append(l.maps, in.TextQuery) })
		if w.mapCode != 0 {
			rw.WriteHeader(w.mapCode)
			return
		}
		var list []map[string]any
		for _, p := range w.places {
			list = append(list, map[string]any{"displayName": map[string]string{"text": p.Name}, "formattedAddress": p.Address,
				"nationalPhoneNumber": p.Phone, "websiteUri": p.Website, "types": p.Types})
		}
		_ = json.NewEncoder(rw).Encode(map[string]any{"places": list})
	})
	apiSrv := httptest.NewServer(api)
	web := httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		host := strings.TrimPrefix(r.Host, "www.")
		w.note(func(l *webLog) { l.opened[host] = true })
		page, ok := w.sites[host]
		switch {
		case !ok:
			rw.WriteHeader(http.StatusForbidden)
		case page == "down":
			rw.WriteHeader(http.StatusServiceUnavailable)
		case r.URL.Path != "" && r.URL.Path != "/":
			rw.WriteHeader(http.StatusNotFound)
		default:
			_, _ = rw.Write([]byte("<html>" + page + "</html>"))
		}
	}))
	local := &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, web.Listener.Addr().String())
		},
	}}
	oldT, oldD, oldP, oldS := tavilySearchURL, deepseekToolsURL, placesTextSearchURL, siteClient
	tavilySearchURL, deepseekToolsURL, placesTextSearchURL = apiSrv.URL+"/tavily", apiSrv.URL+"/tools", apiSrv.URL+"/places"
	siteClient = local
	t.Cleanup(func() {
		tavilySearchURL, deepseekToolsURL, placesTextSearchURL, siteClient = oldT, oldD, oldP, oldS
		apiSrv.Close()
		web.Close()
		if n := w.seen().wrong; n != 0 {
			t.Errorf("用了没选的搜索服务 %d 次", n)
		}
	})
	return w, CustomerResearchOptions{SearchProvider: provider, TavilyAPIKey: "fake", DeepSeekSearchKey: "fake", Memo: &SearchMemo{}, Health: NewServiceHealth("", nil, nil, nil)}
}

func bothSearches(t *testing.T, f func(t *testing.T, w *fakeWeb, o CustomerResearchOptions)) {
	for _, p := range []string{"tavily", SearchDeepSeek} {
		t.Run(p, func(t *testing.T) {
			w, o := newFakeWeb(t, p)
			f(t, w, o)
		})
	}
}

const (
	norwoodHome = `<title>Norwood Jewelry | Fine jewelry in Fairbrook</title><p>Necklace, earrings, bracelet, engagement ring.</p>
		<footer>417 Cedar Hollow Street, Suite E, Fairbrook, GA 30512 &middot; (706) 555-0127</footer><a href="https://www.instagram.com/norwoodjewelry">ig</a><a href="mailto:bob@norwoodjewelry.test">bob</a>`
	otherNorwood = `<title>Norwood Jewelry</title><p>jewelry necklace</p><footer>90 Oak Ave, Dallas, TX 75201 (214) 555-0101</footer>`
)

func norwood() StoreClues {
	return StoreClues{Name: "Norwood Jewelry, Inc.", Address: "417 Cedar Hollow St, Ste E, Fairbrook, GA 30512", State: "GA", Zip: "30512", Country: "USA", Phone: "7065550127"}
}

func result(host, title, text string) SearchResult {
	return SearchResult{Title: title, Link: "https://" + host + "/some/page", Snippet: text}
}

// 没有邮箱、公共邮箱、宽带公司邮箱：都用店名加地址搜到官网。Facebook 和名录网站不当官网。
func TestFindStoreByNameAndAddress(t *testing.T) {
	bothSearches(t, func(t *testing.T, w *fakeWeb, o CustomerResearchOptions) {
		w.sites["norwoodjewelry.test"] = norwoodHome
		w.sites["manta.com"], w.sites["facebook.com"], w.sites["bigdirectory.test"] = norwoodHome, norwoodHome, `<title>Big Directory</title>Find any store near you`
		w.results = []SearchResult{result("www.facebook.com", "Norwood Jewelry", "417 Cedar Hollow St, Fairbrook, GA 30512"), result("manta.com", "Norwood Jewelry", "417 Cedar Hollow St, Fairbrook, GA 30512"),
			result("bigdirectory.test", "Norwood Jewelry - Fairbrook, GA", "417 Cedar Hollow St, Fairbrook, GA 30512 (706) 555-0127"), result("norwoodjewelry.test", "Norwood Jewelry", "")}
		for _, email := range []string{"", "norwoodgems@gmail.com", "norwoodgems@bellsouth.net"} {
			w.forget()
			o.Memo = &SearchMemo{}
			c := norwood()
			c.Email = email
			info := FindStore(c, o, false)
			if info.Website != "https://norwoodjewelry.test" || info.StoreType != storeTypeJewelry || info.Instagram != "https://instagram.com/norwoodjewelry" || info.Country != "USA" || info.City != "GA" {
				t.Fatalf("%q: %+v", email, info)
			}
			if len(info.PersonalEmails) != 0 {
				t.Fatal("搜来的网站上的邮箱不能拿来换收件人")
			}
			if len(w.seen().queries) != 1 {
				t.Fatalf("找到了还接着搜：%q", w.seen().queries)
			}
			if q := w.seen().queries[0]; !strings.Contains(q, `"Norwood Jewelry"`) || !strings.Contains(q, "417 Cedar Hollow St") || !strings.Contains(q, "30512") || strings.Contains(q, "@") {
				t.Fatalf("搜索词不对：%s", q)
			}
		}
		if w.seen().opened["facebook.com"] || w.seen().opened["manta.com"] {
			t.Fatal("打开了平台或名录网站")
		}
	})
}

// 官网或公司邮箱的网站能打开，就不搜，一分钱不花。
func TestKnownSiteNeedsNoSearch(t *testing.T) {
	w, o := newFakeWeb(t, "tavily")
	o.GooglePlacesAPIKey = "fake"
	w.sites["norwoodjewelry.test"] = norwoodHome
	c := norwood()
	c.Email = "info@norwoodjewelry.test"
	info := FindStore(c, o, false)
	if info.Website != "https://norwoodjewelry.test" || len(info.PersonalEmails) != 1 {
		t.Fatalf("%+v", info)
	}
	c.Email, c.Website = "", "norwoodjewelry.test"
	if info := FindStore(c, o, false); info.StoreType == "" {
		t.Fatalf("%+v", info)
	}
	if len(w.seen().queries)+len(w.seen().maps) != 0 {
		t.Fatal("不该搜索")
	}
	// 邮箱域名的网站写的是别的州的店：不用它，改去搜。
	w.sites["group.test"] = otherNorwood
	c.Email, c.Website = "a@group.test", ""
	if info := FindStore(c, o, false); info.Website != "" || len(w.seen().queries) == 0 {
		t.Fatalf("%+v", info)
	}
}

// 同名的店：地址不同、只有州一样、什么都核对不了，都不写入；而且每家最多搜 2 次网页、1 次地图。
func TestSameNameIsNotEnough(t *testing.T) {
	bothSearches(t, func(t *testing.T, w *fakeWeb, o CustomerResearchOptions) {
		o.GooglePlacesAPIKey = "fake"
		page := func(foot string) string { return `<title>Norwood Jewelry</title>jewelry necklace ` + foot }
		for i, tc := range []struct {
			foot, note string
			change     func(*StoreClues)
		}{
			{"90 Oak Ave, Dallas, TX 75201 (214) 555-0101", "地址或电话对不上", nil},
			{"12 Main St, Fairbrook, GA 30512", "地址或电话对不上", nil}, // 同城同邮编，街道不同
			{"417 Cedar Hollow Ave, Fairbrook, GA 30512", "地址或电话对不上", nil},
			{"Proudly serving Georgia", "拿不准", func(*StoreClues) {}},
			{"90 Oak Ave, Atlanta, GA 30301", "拿不准", func(c *StoreClues) { c.Address, c.Zip, c.Email = "", "", "x@gmail.com"; c.Phone = "" }}, // 只有州一样
		} {
			w.forget()
			o.Memo = &SearchMemo{}
			host := fmt.Sprintf("norwoodjewelry%d.test", i)
			w.sites[host] = page(tc.foot)
			w.results = []SearchResult{result(host, "Norwood Jewelry", tc.foot)}
			w.places = []PlaceResult{{Name: "Norwood Jewelry", Address: "90 Oak Ave, Dallas, TX 75201, USA", Phone: "(214) 555-0101", Website: "https://" + host, Types: []string{"jewelry_store"}}}
			c := norwood()
			if tc.change != nil {
				tc.change(&c)
				w.places = nil
			}
			info := FindStore(c, o, false)
			if info.Website+info.StoreName+info.StoreType+info.Country+info.City+info.Instagram != "" || !strings.Contains(info.Note, tc.note) || info.Unsettled {
				t.Errorf("%s: %+v", tc.foot, info)
			}
			if len(w.seen().queries) != maxWebSearches || len(w.seen().maps) != 1 {
				t.Errorf("%s: 网页搜了 %d 次，地图 %d 次", tc.foot, len(w.seen().queries), len(w.seen().maps))
			}
		}
	})
}

// 只有店名：没有能核对的就不花钱去搜；有电话、城市或邮箱时，用它们核对。
func TestNameOnly(t *testing.T) {
	bothSearches(t, func(t *testing.T, w *fakeWeb, o CustomerResearchOptions) {
		w.sites["norwoodjewelry.test"] = norwoodHome
		w.results = []SearchResult{result("norwoodjewelry.test", "Norwood Jewelry", "")}
		for _, c := range []StoreClues{{Name: "Norwood Jewelry"}, {Name: "Norwood Jewelry", State: "GA", Country: "USA"}} {
			if info := FindStore(c, o, false); info.Website != "" || !strings.Contains(info.Note, "只有店名") || len(w.seen().queries) != 0 {
				t.Fatalf("%+v %q", info, w.seen().queries)
			}
		}
		for _, c := range []StoreClues{
			{Name: "Norwood Jewelers", Phone: "+1 706-555-0127"},
			{Name: "Norwood Jewelry", Zip: "30512", State: "GA"},
			{Name: "Norwood Jewelry", Email: "bob@norwoodjewelry.test"},
		} {
			if info := FindStore(c, o, false); info.Website != "https://norwoodjewelry.test" {
				t.Errorf("%+v: %+v", c, info)
			}
		}
		if info := FindStore(StoreClues{Name: "Norwood Jewelry", Phone: "0000000000", Email: "zz@gmail.com"}, o, false); info.Website != "" {
			t.Errorf("占位号码不能算对上：%+v", info)
		}
	})
}

// 只有地址：先找出这个地址的珠宝店，连店名一起补；同一个地址有好几家就不写。
func TestAddressOnly(t *testing.T) {
	bothSearches(t, func(t *testing.T, w *fakeWeb, o CustomerResearchOptions) {
		w.sites["norwoodjewelry.test"] = norwoodHome
		w.sites["bakery.test"] = `<title>Blue Bakery</title>bread 417 Cedar Hollow St, Ste E, Fairbrook, GA 30512`
		w.results = []SearchResult{result("bakery.test", "Blue Bakery", ""), result("norwoodjewelry.test", "Norwood Jewelry", "")}
		c := StoreClues{Name: "未命名店铺", Address: "417 Cedar Hollow St, Ste E, Fairbrook, GA 30512", Email: "x@gmail.com"}
		if info := FindStore(c, o, false); info.Website != "https://norwoodjewelry.test" || info.StoreName != "Norwood Jewelry" || !strings.HasPrefix(w.seen().queries[0], "jewelry store 417 Cedar Hollow St") {
			t.Fatalf("%+v %q", info, w.seen().queries)
		}
		for _, bad := range []string{"417 Cedar Hollow St", "Fairbrook, GA 30512"} {
			w.forget()
			if info := FindStore(StoreClues{Address: bad}, o, false); info.Website != "" || len(w.seen().queries) != 0 {
				t.Errorf("%s: 地址不全不该搜 %+v", bad, info)
			}
		}
		// 珠宝大楼
		o.GooglePlacesAPIKey, o.Memo = "fake", &SearchMemo{}
		w.forget()
		gem := func(name, unit string) PlaceResult {
			return PlaceResult{Name: name, Address: "22 W 47th St" + unit + ", New York, NY 10036, USA", Website: "https://norwoodjewelry.test", Types: []string{"jewelry_store"}}
		}
		w.places = []PlaceResult{gem("A Gems", " #5"), gem("B Gems", " #12")}
		if info := FindStore(StoreClues{Address: "22 West 47th Street, New York, NY 10036"}, o, false); info.StoreName != "" || !strings.Contains(info.Note, "好几家") || len(w.seen().queries) != 0 {
			t.Errorf("%+v", info)
		}
		if info := FindStore(StoreClues{Address: "22 West 47th Street, Suite 12, New York, NY 10036"}, o, false); info.StoreName != "B Gems" {
			t.Errorf("%+v", info)
		}
	})
}

// 地图上对得上就不再搜网页；地图坏了照样用网页搜，也算查过。
func TestPlacesFirst(t *testing.T) {
	w, o := newFakeWeb(t, "tavily")
	o.GooglePlacesAPIKey = "fake"
	w.places = []PlaceResult{
		{Name: "Norwood Jewelry", Address: "90 Oak Ave, Dallas, TX 75201, USA", Website: "https://wrong.test"},
		{Name: "Norwood Jewelers", Address: "417 Cedar Hollow St suite e, Fairbrook, GA 30512, USA", Website: "https://www.facebook.com/norwood", Types: []string{"jewelry_store"}},
	}
	info := FindStore(norwood(), o, false)
	if info.Website != "" || info.StoreType != storeTypeJewelry || info.City != "GA" || info.Country != "USA" || len(w.seen().queries) != 0 {
		t.Fatalf("%+v %q", info, w.seen().queries)
	}
	w.mapCode, o.Memo = 403, &SearchMemo{}
	if info := FindStore(norwood(), o, false); info.Unsettled || len(w.seen().queries) != 2 {
		t.Fatalf("%+v %q", info, w.seen().queries)
	}
	o.SearchProvider, o.TavilyAPIKey, o.Memo = "tavily", "", &SearchMemo{}
	if info := FindStore(norwood(), o, false); !info.Unsettled || !strings.Contains(info.Note, "Google 地图") {
		t.Fatalf("只有地图、又坏了，不能算查过：%+v", info)
	}
}

// 店铺网站拦着打不开：域名里有店名、搜索结果里的地址也对得上才算；选了 DeepSeek 时最多代抓一次。
func TestSiteThatBlocksUs(t *testing.T) {
	bothSearches(t, func(t *testing.T, w *fakeWeb, o CustomerResearchOptions) {
		const text = "jewelry necklace 417 Cedar Hollow St, Fairbrook, GA 30512"
		w.results = []SearchResult{result("listing.test", "Norwood Jewelry", text), result("norwoodjewelry.test", "Norwood Jewelry", text)}
		if info := FindStore(norwood(), o, false); info.Website != "https://norwoodjewelry.test" {
			t.Fatalf("%+v", info)
		}
		if want := 0; o.SearchProvider == SearchDeepSeek {
			want = maxPageFetches
			if len(w.seen().fetched) != want {
				t.Fatalf("代抓了 %q", w.seen().fetched)
			}
		} else if len(w.seen().fetched) != want {
			t.Fatal("没选 DeepSeek 不该用它")
		}
		o.Memo = &SearchMemo{}
		w.results = []SearchResult{result("norwoodjewelry.test", "Norwood Jewelry", "90 Oak Ave, Dallas, TX 75201")}
		if info := FindStore(norwood(), o, false); info.Website != "" {
			t.Fatalf("%+v", info)
		}
	})
}

// 搜索太忙：等会儿重来，成功过的那次不再花钱；额度用完：说清楚是哪家，不算查过。
func TestSearchTroubleIsNotLookedUp(t *testing.T) {
	bothSearches(t, func(t *testing.T, w *fakeWeb, o CustomerResearchOptions) {
		w.status = 429
		if info := FindStore(norwood(), o, false); info.TryLater == nil || info.TryLater.Kind != CallBusy || !info.Unsettled || len(w.seen().queries) != 1 {
			t.Fatalf("%+v %d", info, len(w.seen().queries))
		}
		w.status = 0
		w.forget()
		for i := 0; i < 3; i++ {
			if info := FindStore(norwood(), o, false); info.Unsettled || info.TryLater != nil {
				t.Fatalf("%+v", info)
			}
		}
		if len(w.seen().queries) != maxWebSearches {
			t.Fatalf("重来又花了钱：%d 次", len(w.seen().queries))
		}
		w.status, o.Memo = 402, &SearchMemo{}
		w.forget()
		if info := FindStore(norwood(), o, false); !info.Unsettled || info.TryLater != nil || !strings.Contains(info.Note, "余额不足") || len(w.seen().queries) != 1 {
			t.Fatalf("%+v", info)
		}
		o.TavilyAPIKey, o.DeepSeekSearchKey = "", ""
		if info := FindStore(norwood(), o, false); !info.NoSearch || info.Unsettled {
			t.Fatalf("%+v", info)
		}
	})
}

// 官网只是暂时打不开时先不搜；到最后一次才搜。
func TestSiteDownSearchesOnlyAtTheEnd(t *testing.T) {
	w, o := newFakeWeb(t, "tavily")
	w.sites["old.test"], w.sites["norwoodjewelry.test"] = "down", norwoodHome
	w.results = []SearchResult{result("norwoodjewelry.test", "Norwood Jewelry", "")}
	c := norwood()
	c.Email = "info@old.test"
	if info := FindStore(c, o, false); info.TryLater == nil || len(w.seen().queries) != 0 {
		t.Fatalf("%+v %q", info, w.seen().queries)
	}
	if info := FindStore(c, o, true); info.TryLater != nil || info.Website != "https://norwoodjewelry.test" {
		t.Fatalf("%+v", info)
	}
}

func TestFoundSitesMustBePublic(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	for _, u := range []string{srv.URL, "http://192.168.1.10/", "http://10.0.0.1/", "http://169.254.169.254/", "http://[::1]/"} {
		if _, err := publicOnlyClient().Get(u); !errors.Is(err, error(errPrivateHost)) {
			t.Errorf("%s 应该拒绝：%v", u, err)
		}
	}
}

func TestStoreKeys(t *testing.T) {
	for _, tc := range []struct{ addr, state, city, zip, street, unit string }{
		{"100 OCEAN BLVD,HOLLYWOOD,FL 33020-4525,USA", "FL", "hollywood", "33020", "100 ocean blvd", ""},
		{"12 Main St Hudson Falls NY 12839", "NY", "hudson falls", "12839", "12 main st", ""},
		{"200 Maple Rd #109, Suamico, WI 54313", "WI", "suamico", "54313", "200 maple rd", "109"},
		{"300 Cedar Ave（Food Emporium Shopping Center）, Albertson, NY 11507", "NY", "albertson", "11507", "300 cedar ave", ""},
		{"40 Garden Park Square, Los Alamos, NM 87544", "NM", "los alamos", "87544", "40 garden park sq", ""},
		{"P.O. Box 12, Reno, NV 89501", "NV", "reno", "89501", "", ""},
	} {
		k := StoreClues{Address: tc.addr}.keys()
		s := ""
		if k.street.num != "" {
			s = strings.TrimSpace(k.street.num + " " + strings.Join(k.street.words, " ") + " " + k.street.suffix)
		}
		if k.state != tc.state || !strings.EqualFold(k.city, tc.city) || k.zip != tc.zip || s != tc.street || k.street.unit != tc.unit {
			t.Errorf("%s: %+v", tc.addr, k)
		}
	}
	for _, tc := range []struct {
		a, b string
		same bool
	}{{"Odell's Fine Jewelry", "ODELLS JEWELERS", true}, {"Kessler's Jewelers", "Kesslers Jewelry", true}, {"Diamond Jewelers", "Diamonds Direct", false}, {"Moon Gems", "Noon Gems Co", false}, {"Fine Jewelry", "Norwood Jewelry", false}} {
		if sameName(tc.a, tc.b) != tc.same {
			t.Errorf("%s / %s", tc.a, tc.b)
		}
	}
}
