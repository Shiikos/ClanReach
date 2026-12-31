package services

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// StoreInfo 是从店铺官网上找到的信息。找不到的留空，不编。
type StoreInfo struct {
	Website        string   `json:"website"`
	StoreName      string   `json:"store_name"`
	Country        string   `json:"country"`
	City           string   `json:"city"`
	StoreType      string   `json:"store_type"`
	Instagram      string   `json:"instagram"`
	PersonalEmails []string `json:"personal_emails"`
	// Note 说明没找到的原因，给用户看。
	Note string `json:"note,omitempty"`
	// TryLater 不为空时官网只是暂时打不开（超时、太忙），过会儿再查可能就有了。
	TryLater *CallError `json:"-"`
	// NoSearch：想搜，但没设置搜索服务。Unsettled：搜索没成功，不能算查过。
	NoSearch, Unsettled bool `json:"-"`
	// Private：网址指向内网，没打开。
	Private bool `json:"-"`
}

const (
	storeTypeJewelry = "珠宝首饰店"
	storeTypeBridal  = "婚嫁 / 订婚戒指"
)

var (
	ogSiteNameRe = regexp.MustCompile(`(?i)<meta[^>]+property=["']og:site_name["'][^>]+content=["']([^"']+)["']`)
	ogSiteName2  = regexp.MustCompile(`(?i)<meta[^>]+content=["']([^"']+)["'][^>]+property=["']og:site_name["']`)
	pageTitleRe  = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	ldCountryRe  = regexp.MustCompile(`"addressCountry"\s*:\s*(?:\{[^}]*"name"\s*:\s*)?"([^"]{2,40})"`)
	ldCityRe     = regexp.MustCompile(`"addressLocality"\s*:\s*"([^"]{2,60})"`)
	igHandleRe   = regexp.MustCompile(`(?i)instagram\.com/([A-Za-z0-9_.]{2,30})`)
)

// 国家代码顶级域名，只认常见的。
var tldCountry = map[string]string{
	"it": "Italy", "de": "Germany", "fr": "France", "es": "Spain", "uk": "United Kingdom", "ca": "Canada",
	"au": "Australia", "nl": "Netherlands", "be": "Belgium", "ch": "Switzerland", "at": "Austria", "jp": "Japan",
	"nz": "New Zealand", "ie": "Ireland", "se": "Sweden", "dk": "Denmark", "no": "Norway", "pt": "Portugal",
	"pl": "Poland", "mx": "Mexico", "br": "Brazil", "fi": "Finland", "gr": "Greece", "sg": "Singapore",
	"ae": "United Arab Emirates", "za": "South Africa", "kr": "South Korea", "cz": "Czech Republic", "hu": "Hungary",
}

// 店铺类型：按官网文字里的关键词判断，命中最多的那类；都没命中就留空。
var storeTypeWords = []struct {
	label string
	words []string
}{
	{storeTypeJewelry, []string{"jewelry", "jewellery", "jeweler", "jeweller", "bijoux", "bijouterie", "gioielli", "gioielleria", "joyería", "joyeria", "schmuck", "sieraden", "necklace", "earrings", "bracelet", "engagement ring"}},
	{storeTypeBridal, []string{"bridal", "wedding band", "engagement", "diamond ring"}},
	{"服装精品店", []string{"boutique", "clothing", "apparel", "dresses", "fashion", "womenswear"}},
	{"礼品店", []string{"gift shop", "gifts", "giftware", "souvenir"}},
	{"钟表店", []string{"watches", "watchmaker", "horology", "rolex", "omega"}},
	{"百货 / 生活方式店", []string{"homeware", "lifestyle store", "concept store", "department store", "home decor"}},
}

// ClassifyStoreType 按文字判断店铺类型。
func ClassifyStoreType(text string) string {
	t := strings.ToLower(text)
	best, bestN := "", 0
	for _, st := range storeTypeWords {
		n := 0
		for _, w := range st.words {
			n += strings.Count(t, w)
		}
		if n > bestN {
			best, bestN = st.label, n
		}
	}
	if bestN < 2 {
		return ""
	}
	return best
}

func cleanSiteName(s string) string {
	s = strings.TrimSpace(html.UnescapeString(s))
	s = strings.Join(strings.Fields(s), " ")
	for _, sep := range []string{" | ", " – ", " — ", " - ", " · ", " :: "} {
		if i := strings.Index(s, sep); i > 0 {
			s = strings.TrimSpace(s[:i])
		}
	}
	low := strings.ToLower(s)
	if low == "" || low == "home" || low == "homepage" || strings.HasPrefix(low, "welcome") || len([]rune(s)) > 60 {
		return ""
	}
	return s
}

// SiteNameFromHTML 从网页里取店名：先 og:site_name，再 <title> 的第一段。
func SiteNameFromHTML(page string) string {
	for _, re := range []*regexp.Regexp{ogSiteNameRe, ogSiteName2} {
		if m := re.FindStringSubmatch(page); m != nil {
			if n := cleanSiteName(m[1]); n != "" {
				return n
			}
		}
	}
	if m := pageTitleRe.FindStringSubmatch(page); m != nil {
		return cleanSiteName(m[1])
	}
	return ""
}

func instagramFromSocial(social []string, page string) string {
	cands := append([]string{}, social...)
	cands = append(cands, igHandleRe.FindAllString(page, 5)...)
	for _, s := range cands {
		m := igHandleRe.FindStringSubmatch(s)
		if m == nil {
			continue
		}
		h := strings.ToLower(strings.TrimRight(m[1], "."))
		switch h {
		case "p", "reel", "reels", "explore", "stories", "accounts", "tv", "instagram":
			continue
		}
		return "https://instagram.com/" + h
	}
	return ""
}

// FindStoreInfo 按邮箱域名找到官网，再从官网上读店名、国家城市、店铺类型、Instagram 和个人邮箱。
func FindStoreInfo(email, website string) StoreInfo { return FindStoreInfoWith(email, website, nil) }

// FindStoreInfoWith 自己打不开官网时，用 fetch（可以为空）再抓一次首页。只看已知的官网，不搜索。
func FindStoreInfoWith(email, website string, fetch func(string) (title, content string, err error)) StoreInfo {
	info, _ := openKnownSite(email, website, fetch)
	return info
}

// openKnownSite 打开填的官网；没填就用邮箱域名。返回读到的信息和几页原文，打不开时原文为空。
func openKnownSite(email, website string, fetch func(string) (title, content string, err error)) (StoreInfo, []string) {
	domain := NormalizeDomain(website)
	if domain == "" {
		domain = EmailDomain(email)
		switch {
		case domain == "":
			return StoreInfo{Note: "没有官网，也没有邮箱"}, nil
		case IsFreeEmailDomain(domain) || IsSharedPlatformHost(domain):
			return StoreInfo{Note: "用的是免费邮箱，找不到官网"}, nil
		}
	}
	return openSite(website, domain, email, fetch)
}

// openSite 打开一个网站，读店名、国家城市、店铺类型、Instagram 和个人邮箱。website 为空时按域名打开。
func openSite(website, domain, email string, fetch func(string) (title, content string, err error)) (StoreInfo, []string) {
	var info StoreInfo
	var home string
	for _, u := range []string{website, "https://" + domain, "https://www." + domain} {
		if strings.TrimSpace(u) == "" {
			continue
		}
		page, err := fetchHTMLWithin(u, 8*time.Second)
		if ce := AsCallError(err); ce != nil && (info.TryLater == nil || ce.Limited) {
			info.TryLater = ce
		}
		info.Private = info.Private || errors.Is(err, errPrivateHost)
		if err == nil && strings.Contains(strings.ToLower(page), "<html") {
			home, info.Website = page, "https://"+domain
			if website != "" {
				info.Website = website
			}
			break
		}
	}
	if home != "" {
		pages, contacts := quickContactPages(info.Website, home)
		var text []string
		for _, p := range pages {
			text = append(text, htmlToText(p))
		}
		return describeSite(info.Website, domain, email, home, strings.Join(text, "\n"), contacts), pages
	}
	if info.Private { // 再试也一样，也不把内网的网址交给别人去抓
		info.TryLater, info.Note = nil, errPrivateHost.Err
		return info, nil
	}
	if fetch != nil {
		site := website
		if strings.TrimSpace(site) == "" {
			site = "https://" + domain
		}
		if found, pages := fetchSite(site, domain, email, fetch); len(pages) > 0 {
			return found, pages
		}
	}
	info.Note = "官网打不开"
	return info, nil
}

// fetchSite 让搜索服务代抓一次首页。
func fetchSite(site, domain, email string, fetch func(string) (title, content string, err error)) (StoreInfo, []string) {
	title, text, err := fetch(site)
	if err != nil {
		return StoreInfo{Note: "官网打不开"}, nil
	}
	home := "<html><title>" + html.EscapeString(title) + "</title></html>"
	text = title + "\n" + text
	return describeSite(site, domain, email, home+text, text, ExtractContactsFromHTML(text)), []string{home, text}
}

// describeSite 从首页和几页文字里整理出店铺信息。
func describeSite(site, domain, email, home, text string, contacts ExtractedContacts) StoreInfo {
	info := StoreInfo{Website: site, StoreName: SiteNameFromHTML(home)}
	if m := ldCountryRe.FindStringSubmatch(home); m != nil {
		info.Country = strings.TrimSpace(m[1])
	}
	if m := ldCityRe.FindStringSubmatch(home); m != nil {
		info.City = strings.TrimSpace(m[1])
	}
	if info.Country == "" {
		parts := strings.Split(domain, ".")
		info.Country = tldCountry[parts[len(parts)-1]]
	}
	info.StoreType = ClassifyStoreType(text)
	info.Instagram = instagramFromSocial(contacts.Social, home)
	seen := map[string]bool{strings.ToLower(email): true}
	for _, e := range contacts.Emails {
		e = strings.ToLower(strings.TrimSpace(e))
		if seen[e] || EmailDomain(e) != domain || IsRoleAddress(e) || isNoiseEmail(e) {
			continue
		}
		seen[e] = true
		info.PersonalEmails = append(info.PersonalEmails, e)
	}
	sort.Strings(info.PersonalEmails)
	return info
}

// fetchHTMLWithin 和 fetchHTML 一样取网页，只是超时短，补全一大批店时不会卡太久。
func fetchHTMLWithin(rawURL string, d time.Duration) (string, error) {
	u, err := normalizeURL(rawURL)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")
	resp, err := siteClient.Do(req)
	if err != nil {
		return "", siteUnreachable(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return "", siteStatus(resp, fmt.Errorf("HTTP status %d", resp.StatusCode))
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	return string(b), err
}

// quickContactPages 同时看首页和几个联系 / 关于页面，每页最多等 6 秒。返回打开了的几页，首页在最前。
func quickContactPages(site, home string) ([]string, ExtractedContacts) {
	paths := []string{"/contact", "/pages/contact", "/pages/contact-us", "/contact-us", "/about", "/pages/about-us"}
	pages := make([]string, len(paths))
	if base, err := normalizeURL(site); err == nil {
		base = strings.TrimRight(base, "/")
		var wg sync.WaitGroup
		for i, p := range paths {
			wg.Add(1)
			go func(i int, p string) {
				defer wg.Done()
				if page, err := fetchHTMLWithin(base+p, 6*time.Second); err == nil {
					pages[i] = page
				}
			}(i, p)
		}
		wg.Wait()
	}
	var got []string
	var out ExtractedContacts
	seenE, seenS := map[string]bool{}, map[string]bool{}
	for _, pg := range append([]string{home}, pages...) {
		if pg == "" {
			continue
		}
		got = append(got, pg)
		ex := ExtractContactsFromHTML(pg)
		for _, e := range ex.Emails {
			if !seenE[e] {
				seenE[e] = true
				out.Emails = append(out.Emails, e)
			}
		}
		for _, x := range ex.Social {
			if !seenS[x] {
				seenS[x] = true
				out.Social = append(out.Social, x)
			}
		}
	}
	return got, out
}
