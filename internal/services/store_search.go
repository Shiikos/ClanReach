package services

import (
	"sort"
	"strings"
	"sync"
	"time"
)

// 每家店最多搜几次，控制费用。没搜成功的不计费，也不算在内。
const (
	maxWebSearches   = 2 // 网页搜索（Tavily / DeepSeek 等，按设置里选的）；Google 地图另外最多 1 次
	maxPageFetches   = 1 // 搜到的网站自己打不开时，让 DeepSeek 抓几次（只有选了 DeepSeek 才有）
	maxSitesPerQuery = 3 // 每次搜索最多打开几个搜到的网站，自己打开的，不花钱
)

// 名录、商会这类网站上每家店都有，不是店铺自己的官网。
var directoryHosts = wordSet(`manta.com chamberofcommerce.com dnb.com buzzfile.com superpages.com loc8nearme.com birdeye.com bizapedia.com
	opencorporates.com weddingwire.com theknot.com zoominfo.com crunchbase.com indeed.com glassdoor.com reddit.com local.com citysearch.com hotfrog.com cylex.us.com`)

// SearchMemo 记着刚搜到的结果。对方太忙要重来时，已经搜成功的不用再花一次钱。
type SearchMemo struct {
	mu sync.Mutex
	m  map[string]memoItem
}

type memoItem struct {
	v     any
	until time.Time
}

const searchMemoFor = 30 * time.Minute

// memoized 有刚搜到的就直接用，没有才调用；只记成功的。
func memoized[T any](m *SearchMemo, key string, call func() (T, error)) (T, error) {
	if m == nil {
		return call()
	}
	now := time.Now()
	m.mu.Lock()
	it, ok := m.m[key]
	m.mu.Unlock()
	if ok && now.Before(it.until) {
		return it.v.(T), nil
	}
	v, err := call()
	if err != nil {
		return v, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.m == nil {
		m.m = map[string]memoItem{}
	}
	for k, x := range m.m {
		if now.After(x.until) {
			delete(m.m, k)
		}
	}
	m.m[key] = memoItem{v, now.Add(searchMemoFor)}
	return v, nil
}

// CanSearch 看有没有能用的搜索：设置里选的网页搜索，或 Google 地图。
func (o CustomerResearchOptions) CanSearch() bool {
	return NewWebSearchProvider(o) != nil || strings.TrimSpace(o.GooglePlacesAPIKey) != ""
}

// FindStore 补一家店的资料：先看填的官网或邮箱域名的网站；没有或打不开，再用店名、地址去搜，核对得上才用。
// searchNow 为假时，官网只是暂时打不开就先不搜，等会儿再来，省得白花钱。
func FindStore(c StoreClues, o CustomerResearchOptions, searchNow bool) StoreInfo {
	k := c.keys()
	fetch := o.PageFetcher()
	if fetch != nil {
		raw := fetch
		fetch = func(u string) (string, string, error) {
			p, err := memoized(o.Memo, "fetch|"+u, func() ([2]string, error) {
				title, text, err := raw(u)
				return [2]string{title, text}, err
			})
			return p[0], p[1], err
		}
	}
	website := c.Website
	if StoreDomain(website) == "" { // Facebook 主页这类不是官网
		website = ""
	}
	info, pages := openKnownSite(c.Email, website, fetch)
	if len(pages) > 0 {
		f := pageFacts(k.domain, pages)
		if website != "" || !k.regionConflict(f) || k.check(f) == matchYes {
			return info
		}
		info = StoreInfo{Note: "邮箱域名的网站和这家店的地址对不上"}
	} else if info.TryLater != nil && !searchNow {
		return info
	}
	if !o.CanSearch() {
		info.NoSearch = true
		info.Note = joinNotes(info.Note, []string{"还没设置搜索服务，没法用店名、地址去搜"})
		return info
	}
	if why := k.cannotCheck(); why != "" {
		info.Note = why
		return info
	}
	s := &storeSearch{o: o, c: c, k: k, fetch: fetch, tried: map[string]bool{}}
	if found, ok := s.run(); ok {
		return found
	}
	info.Note = s.note()
	if ce := AsCallError(s.err); ce != nil && ce.Kind == CallBusy {
		info.TryLater = ce
	}
	info.Unsettled = s.err != nil
	return info
}

// cannotCheck：搜到了也没法核对的，就不花钱去搜，返回原因。
func (k clueKeys) cannotCheck() string {
	hasPlace := k.zip != "" || k.city != ""
	switch {
	case k.phone != "" || k.email != "" || k.domain != "":
		if k.name == "" && k.phone == "" && (k.street.num == "" || !hasPlace) {
			return "没有店名，地址也不全，没法搜"
		}
		return ""
	case k.name == "" && (k.street.num == "" || !hasPlace):
		return "没有店名，地址也不全，没法搜"
	case k.street.num == "" && !hasPlace:
		return "只有店名，没有地址、电话或邮箱可以核对，同名的店太多"
	}
	return ""
}

type storeSearch struct {
	o       CustomerResearchOptions
	c       StoreClues
	k       clueKeys
	fetch   func(string) (string, string, error)
	fetched int
	tried   map[string]bool // 打开过的网站
	best    verdict
	crowded bool   // 这个地址有好几家
	err     error  // 搜索没成功，结论不算数
	service string // 用的是哪家搜索
}

func (s *storeSearch) note() string {
	switch {
	case s.err != nil:
		return failureText(s.service, s.err)
	case s.crowded:
		return "这个地址有好几家" + CurrentIndustry().ShopZh + "，分不清是哪一家"
	case s.best == matchConflict:
		return "搜到了同名的店，但地址或电话对不上"
	case s.best == matchUnsure:
		return "搜到了同名的店，但没有地址、电话能核对，拿不准"
	case s.k.name == "":
		return "按地址没搜到对得上的" + CurrentIndustry().ShopZh
	}
	return "用店名和地址没搜到对得上的店"
}

func (s *storeSearch) run() (StoreInfo, bool) {
	info, ok, placesErr := s.searchPlaces()
	if ok || s.crowded {
		return info, ok
	}
	// 地图没搜成功不要紧，还有网页搜索；只有地图时才算没搜成。
	p := NewWebSearchProvider(s.o)
	if p == nil {
		s.err, s.service = placesErr, svcPlaces
		return StoreInfo{}, false
	}
	s.service = searchServiceName(p.Name())
	for _, q := range s.queries() {
		results, err := memoized(s.o.Memo, "web|"+p.Name()+"|"+q, func() ([]SearchResult, error) { return s.o.SearchWeb(p, q, 5) })
		if err != nil {
			s.err = err
			return StoreInfo{}, false
		}
		if info, ok := s.pick(results); ok {
			return info, true
		}
	}
	return StoreInfo{}, false
}

// location 把地址拼完整，地址里已经写了的不重复。
func (s *storeSearch) location() string {
	loc := strings.Join(strings.Fields(s.c.Address), " ")
	for _, x := range []string{s.c.State, s.k.zip, s.c.Country} {
		if x = strings.TrimSpace(x); x != "" && !hasWords(nameWords(loc), nameWords(x)) {
			loc = strings.TrimSpace(loc + " " + x)
		}
	}
	return loc
}

// queries 是要搜的词：先店名加地址，再店名加城市和电话；都没有才用邮箱。
func (s *storeSearch) queries() []string {
	in := CurrentIndustry()
	name := s.k.name
	if name != "" {
		name = `"` + strings.ReplaceAll(name, `"`, "") + `"`
	}
	loc, phone := s.location(), strings.TrimSpace(s.c.Phone)
	hasPlace := s.k.street.num != "" || s.k.city != "" || s.k.zip != "" || s.k.state != ""
	var qs []string
	add := func(parts ...string) {
		q := strings.Join(strings.Fields(strings.Join(parts, " ")), " ")
		for _, old := range qs {
			if old == q {
				return
			}
		}
		if len(qs) < maxWebSearches {
			qs = append(qs, q)
		}
	}
	if hasPlace {
		add(name, in.Shop, loc)
	}
	area := strings.TrimSpace(s.k.city + " " + s.k.state)
	switch {
	case s.k.phone != "":
		add(name, in.Goods, phone, area)
	case !hasPlace && s.k.domain != "":
		add(name, in.Goods, s.k.domain)
	case !hasPlace && s.k.email != "":
		add(name, in.Goods, `"`+s.k.email+`"`)
	case name != "":
		add(name, in.Goods, "official website", area)
	}
	return qs
}

func (s *storeSearch) placeQuery() string {
	loc := s.location()
	if loc == "" {
		return ""
	}
	return strings.TrimSpace(s.k.name + " " + CurrentIndustry().Shop + " " + loc)
}

// searchPlaces 查一次 Google 地图，返回核对得上的那一家。
func (s *storeSearch) searchPlaces() (StoreInfo, bool, error) {
	q := s.placeQuery()
	if strings.TrimSpace(s.o.GooglePlacesAPIKey) == "" || q == "" {
		return StoreInfo{}, false, nil
	}
	places, err := memoized(s.o.Memo, "places|"+q, func() ([]PlaceResult, error) {
		if err := s.o.Health.skip(svcPlaces); err != nil {
			return nil, err
		}
		list, err := (&GooglePlacesClient{APIKey: s.o.GooglePlacesAPIKey}).placesTextSearch(q, 5)
		s.o.Health.Report(svcPlaces, err)
		return list, err
	})
	if err != nil {
		return StoreInfo{}, false, err
	}
	var hits []PlaceResult
	sameStreet := 0
	for _, p := range places {
		f := placeFacts(p)
		if ok, _ := s.k.street.find(f.words); ok {
			sameStreet++
		}
		v := s.k.check(f)
		s.best = max(s.best, v)
		if v != matchYes {
			continue
		}
		if s.k.phone != "" && f.phones[s.k.phone] { // 电话也对得上，不会是隔壁那家
			return s.fromPlace(p, f), true, nil
		}
		hits = append(hits, p)
	}
	if s.k.name == "" && (len(hits) > 1 || (s.k.street.unit == "" && sameStreet > 1)) {
		s.crowded = true
		return StoreInfo{}, false, nil
	}
	if len(hits) == 0 {
		return StoreInfo{}, false, nil
	}
	return s.fromPlace(hits[0], placeFacts(hits[0])), true, nil
}

func (s *storeSearch) fromPlace(p PlaceResult, f storeFacts) StoreInfo {
	var info StoreInfo
	if f.host != "" && !isDirectoryHost(f.host) {
		if info, _ = s.open(f.host); info.Website == "" {
			info.Website = "https://" + f.host
		}
	}
	info.StoreName = strings.TrimSpace(p.Name)
	if info.StoreType == "" && f.own && CurrentIndustry().Key == IndustryJewelry {
		info.StoreType = storeTypeJewelry
	}
	return s.finish(info, f)
}

// open 打开搜到的网站，读首页和联系页。
func (s *storeSearch) open(host string) (StoreInfo, []string) {
	s.tried[host] = true
	info, pages := openSite("", host, "", nil)
	if len(pages) == 0 && !info.Private && s.fetch != nil && s.fetched < maxPageFetches {
		s.fetched++
		info, pages = fetchSite("https://"+host, host, "", s.fetch)
	}
	return info, pages
}

// pick 从网页搜索结果里找出核对得上的那一家。
func (s *storeSearch) pick(results []SearchResult) (StoreInfo, bool) {
	type site struct {
		host, title, text string
	}
	var sites []site
	seen := map[string]bool{}
	for _, r := range results {
		host := StoreDomain(r.Link)
		if host == "" || seen[host] || s.tried[host] || isDirectoryHost(host) {
			continue
		}
		seen[host] = true
		sites = append(sites, site{host, r.Title, r.Title + "\n" + r.Snippet})
	}
	likely := func(host string) bool { return host == s.k.domain || hostHasName(host, s.k.name) }
	sort.SliceStable(sites, func(i, j int) bool { return likely(sites[i].host) && !likely(sites[j].host) })
	if len(sites) > maxSitesPerQuery {
		sites = sites[:maxSitesPerQuery]
	}
	var hits []StoreInfo
	for _, x := range sites {
		info, pages := s.open(x.host)
		var f storeFacts
		v := matchNone
		if len(pages) > 0 {
			// 只看这个网站自己的首页和联系页。名录网站的首页上不会有这家店的地址，自然对不上。
			f = pageFacts(x.host, pages)
			v = s.k.check(f)
		} else if likely(x.host) && s.k.name != "" {
			// 网站打不开（很多店会拦）：域名里有店名时，用搜索结果里的文字核对。
			f = newFacts(x.text)
			f.host = x.host
			same := false
			for _, t := range titleParts(x.title) {
				same = same || sameName(s.k.name, t)
			}
			v = s.k.judge(f, same, hostHasName(x.host, s.k.name))
			info = StoreInfo{Website: "https://" + x.host, StoreType: ClassifyStoreType(x.text)}
		}
		s.best = max(s.best, v)
		if v != matchYes {
			continue
		}
		info = s.finish(info, f)
		if s.k.name != "" {
			return info, true
		}
		hits = append(hits, info)
	}
	if len(hits) > 1 {
		s.crowded = true
		return StoreInfo{}, false
	}
	if len(hits) == 1 {
		return hits[0], true
	}
	return StoreInfo{}, false
}

// finish 用核对过的地址补国家和州。搜来的网站上的邮箱不拿来换收件人。
func (s *storeSearch) finish(info StoreInfo, f storeFacts) StoreInfo {
	info.PersonalEmails, info.TryLater, info.Note = nil, nil, ""
	if s.k.regionConflict(f) { // 靠电话认出来的，写的是别处的地址
		info.Country, info.City = "", ""
	} else if len(f.posts) > 0 {
		info.Country = "USA"
		info.City = s.k.state
		for _, p := range f.posts {
			if info.City == "" {
				info.City = p.state
			} else if s.k.state == "" && p.state != info.City { // 几个州都有店，说不准是哪个
				info.City = ""
				break
			}
		}
	} else if info.Country == "" && f.country != "" {
		info.Country = f.nation
	}
	return info
}

func isDirectoryHost(host string) bool {
	for h := host; h != ""; {
		if directoryHosts[h] {
			return true
		}
		_, rest, ok := strings.Cut(h, ".")
		if !ok {
			return false
		}
		h = rest
	}
	return false
}
