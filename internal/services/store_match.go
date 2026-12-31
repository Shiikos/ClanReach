package services

import (
	"html"
	"regexp"
	"strings"
)

// 核对搜到的是不是同一家店。同名的店很多，店名像只是前提，还要地址、电话、邮编、城市、邮箱里有对得上的。

// StoreClues 是我们手上这家店的资料，用来搜索和核对。
type StoreClues struct {
	Name, Address, State, Zip, Country, Phone, Email, Website string
}

type usPost struct{ state, zip string }

type street struct {
	num    string
	words  []string
	suffix string
	unit   string
}

// clueKeys 是整理好、能直接拿来比的资料；没有或认不出的留空。
type clueKeys struct {
	name                      string
	street                    street
	country, state, zip, city string
	phone, email, domain      string // domain 是官网或公司邮箱的域名
}

// storeFacts 是搜到的那一边的资料：Google 地图的一条，或一个网站的首页和联系页。
type storeFacts struct {
	names   []string // 店名的几种写法
	host    string
	words   []string // 全部文字，按词切好
	phones  map[string]bool
	emails  map[string]bool
	posts   []usPost // 文字里出现过的「GA 30512」
	country string   // 国家代码
	nation  string   // 国家原文
	address bool     // 写了具体地址
	own     bool     // 是同行业的店
}

var (
	zipRe       = regexp.MustCompile(`^\d{4,5}`)
	postRe      = regexp.MustCompile(`\b([A-Z]{2})[\s,.]+(\d{5})(?:-\d{4})?\b`)
	namedPostRe = regexp.MustCompile(`(?i)\b([a-z]+)(?:\s+([a-z]+))?[\s,.]+(\d{5})(?:-\d{4})?\b`)
	phoneTextRe = regexp.MustCompile(`\+?\(?\d[\d\s().\-]{7,}\d`)
	houseNumRe  = regexp.MustCompile(`^\d+[a-z]?$`)
	jsonKeyRe   = regexp.MustCompile(`"@?\w+"\s*:`)
	segmentRe   = regexp.MustCompile(`[,，;；(（)）\n]+`)
)

var addressAbbr = map[string]string{
	"street": "st", "str": "st", "avenue": "ave", "av": "ave", "boulevard": "blvd", "road": "rd", "drive": "dr", "lane": "ln",
	"highway": "hwy", "parkway": "pkwy", "place": "pl", "square": "sq", "court": "ct", "circle": "cir", "plaza": "plz",
	"terrace": "ter", "trail": "trl", "turnpike": "tpke", "north": "n", "south": "s", "east": "e", "west": "w",
	"northeast": "ne", "northwest": "nw", "southeast": "se", "southwest": "sw", "suite": "unit", "ste": "unit", "apt": "unit", "room": "unit", "rm": "unit",
}

var streetSuffixes = wordSet("st ave blvd rd dr ln hwy pkwy pl sq ct cir plz ter trl tpke way broadway")

// 店名里到处都有、分不出是哪家的词。
var genericNameWords = wordSet("jewelry jewellery jeweler jewelers jeweller jewellers jewels inc llc ltd corp co company the and of store shop boutique fine home")

func wordSet(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(s) {
		out[w] = true
	}
	return out
}

func nameWords(s string) []string {
	return strings.Fields(plainWords(strings.NewReplacer("'", "", "’", "", "`", "").Replace(s)))
}

// placeWords 切词，并把 Street / St.、Suite / # 这些写法统一。
func placeWords(s string) []string {
	ws := nameWords(strings.ReplaceAll(s, "#", " unit "))
	for i, w := range ws {
		if a := addressAbbr[w]; a != "" {
			ws[i] = a
		}
	}
	return ws
}

func coreName(s string) []string {
	all := nameWords(s)
	var out []string
	for _, w := range all {
		if !genericNameWords[w] {
			out = append(out, w)
		}
	}
	if len(out) == 0 {
		return all
	}
	return out
}

// sameName：去掉 Jewelry、Inc 这些词以后一样。
func sameName(a, b string) bool {
	x := strings.Join(coreName(a), "")
	return x != "" && x == strings.Join(coreName(b), "")
}

// similarName 放宽一点：只差一两个字母，或一边的词另一边全都有。只有街道地址、电话、邮箱也对上时才够用。
func similarName(a, b string) bool {
	if sameName(a, b) {
		return true
	}
	p, q := strings.Join(coreName(a), ""), strings.Join(coreName(b), "")
	if min(len(p), len(q)) >= 6 && float64(levenshtein(p, q))/float64(max(len(p), len(q))) <= 0.15 {
		return true
	}
	x, y := coreName(a), coreName(b)
	if len(x) > len(y) {
		x, y = y, x
	}
	if len(x) == 0 || len(strings.Join(x, "")) < 3 {
		return false
	}
	have := map[string]bool{}
	for _, w := range y {
		have[w] = true
	}
	for _, w := range x {
		if !have[w] {
			return false
		}
	}
	return true
}

// hostHasName 看域名里有没有店名，比如 Norwood Jewelry 和 norwoodjewelers.com。
func hostHasName(host, name string) bool {
	label := strings.NewReplacer("-", "", ".", "").Replace(strings.TrimPrefix(host, "www."))
	core := strings.Join(coreName(name), "")
	return len(core) >= 4 && strings.Contains(label, core)
}

func parseStreet(address string) street {
	var s street
	for _, seg := range segmentRe.Split(address, -1) {
		ws := placeWords(seg)
		for i := 0; s.num == "" && i+1 < len(ws); i++ {
			if !houseNumRe.MatchString(ws[i]) || (i > 0 && usStateTZ[strings.ToUpper(ws[i-1])] != "") {
				continue // 「GA 30512 USA」里的不是门牌号
			}
			var words []string
			suffix := ""
			for _, w := range ws[i+1:] {
				if w == "unit" || len(words) == 3 {
					break
				}
				if streetSuffixes[w] && len(words) > 0 {
					suffix = w
					break
				}
				words = append(words, w)
				if w == "broadway" {
					break
				}
			}
			if strings.ContainsFunc(strings.Join(words, ""), func(r rune) bool { return r > '9' }) {
				s = street{num: ws[i], words: words, suffix: suffix}
			}
		}
	}
	ws := placeWords(address)
	for i := 0; i+1 < len(ws); i++ {
		if ws[i] == "unit" && ws[i+1] != "unit" {
			s.unit = ws[i+1]
			break
		}
	}
	return s
}

// find 在文字里找这个门牌号和街名，返回那里写的房号。
func (s street) find(words []string) (ok bool, unit string) {
	if s.num == "" {
		return false, ""
	}
	want := append([]string{s.num}, s.words...)
	for i := 0; i+len(want) <= len(words); i++ {
		if !hasWordsAt(words, i, want) {
			continue
		}
		rest := words[i+len(want):]
		if len(rest) > 0 && streetSuffixes[rest[0]] {
			if s.suffix != "" && rest[0] != s.suffix {
				continue // Oak St 和 Oak Ave 不是一条街
			}
			rest = rest[1:]
		}
		for len(rest) > 1 && rest[0] == "unit" {
			if rest = rest[1:]; rest[0] != "unit" {
				return true, rest[0]
			}
		}
		return true, ""
	}
	return false, ""
}

func hasWordsAt(words []string, i int, want []string) bool {
	for j, w := range want {
		if words[i+j] != w {
			return false
		}
	}
	return true
}

func hasWords(words, want []string) bool {
	for i := 0; len(want) > 0 && i+len(want) <= len(words); i++ {
		if hasWordsAt(words, i, want) {
			return true
		}
	}
	return false
}

func zipKey(s string) string {
	z := zipRe.FindString(strings.TrimSpace(s))
	if len(z) == 4 { // 表格里丢了开头的 0
		z = "0" + z
	}
	return z
}

func postsIn(text string) []usPost {
	var out []usPost
	for _, m := range postRe.FindAllStringSubmatch(text, -1) {
		if usStateTZ[m[1]] != "" {
			out = append(out, usPost{m[1], m[2]})
		}
	}
	for _, m := range namedPostRe.FindAllStringSubmatch(text, -1) { // Georgia 30512、New York 10001
		for _, n := range []string{m[1] + " " + m[2], m[2], m[1]} {
			if m[2] != "" && n == m[1] {
				continue
			}
			if st := usStateNames[normPlace(n)]; st != "" {
				out = append(out, usPost{st, m[3]})
				break
			}
		}
	}
	return out
}

func matchPhone(p string) string {
	t := phoneTail(p)
	if t == "" || strings.Trim(t, t[:1]) == "" { // 0000000000 这种占位的
		return ""
	}
	return t
}

func isPlaceholderName(name, domain, email string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	local, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(email)), "@")
	return isEmptyStoreName(name) || strings.Contains(n, "@") || n == domain || n == EmailDomain(email) || n == local
}

func (c StoreClues) keys() clueKeys {
	k := clueKeys{email: strings.ToLower(strings.TrimSpace(c.Email)), phone: matchPhone(c.Phone), domain: StoreDomain(c.Website), street: parseStreet(c.Address)}
	if d := EmailDomain(c.Email); k.domain == "" && !IsFreeEmailDomain(d) && !IsSharedPlatformHost(d) {
		k.domain = d
	}
	if !isPlaceholderName(c.Name, k.domain, c.Email) {
		k.name = trimLegalSuffix(c.Name)
	}
	k.country, k.state = RegionOf(c.Country, c.State, c.Address)
	if k.country != "US" {
		k.city, k.state = k.state, ""
		return k
	}
	if usStateTZ[k.state] == "" {
		k.state = ""
	}
	k.zip = zipKey(c.Zip)
	posts := postsIn(c.Address)
	if len(posts) > 0 {
		if k.state == "" {
			k.state = posts[0].state
		}
		if k.zip == "" {
			k.zip = posts[0].zip
		}
	}
	k.city = cityIn(c.Address, k.state, k.street)
	if k.city == "" && usCityState[normPlace(c.State)] != "" {
		k.city = c.State
	}
	return k
}

// cityIn 从「193 Main St, Hudson Falls, NY 12839」里取城市。
func cityIn(address, state string, st street) string {
	if state == "" {
		return ""
	}
	loc := regexp.MustCompile(`\b` + state + `\b[\s,.]*(?:\d{5}|$)`).FindStringIndex(address)
	if loc == nil {
		return ""
	}
	segs := segmentRe.Split(strings.TrimRight(address[:loc[0]], " ,，"), -1)
	city := strings.TrimSpace(segs[len(segs)-1])
	if ws := placeWords(city); st.suffix != "" && len(ws) > 0 { // 没有逗号：街名后面的就是城市
		for i := len(ws) - 1; i >= 0; i-- {
			if ws[i] == st.suffix && i > 0 && hasWords(ws[:i], st.words) {
				city = strings.Join(ws[i+1:], " ")
				break
			}
		}
	}
	if strings.ContainsAny(city, "0123456789") {
		return ""
	}
	return city
}

func placeFacts(p PlaceResult) storeFacts {
	f := newFacts(p.Address)
	f.names, f.host = []string{p.Name}, StoreDomain(p.Website)
	if t := matchPhone(p.Phone); t != "" {
		f.phones[t] = true
	}
	segs := segmentRe.Split(p.Address, -1)
	f.nation = strings.TrimSpace(segs[len(segs)-1])
	f.country = countryISO(f.nation)
	f.address = f.address || parseStreet(p.Address).num != ""
	f.own = CurrentIndustry().ownPlace(p.Name, p.Types)
	return f
}

// countryISO 认不出的返回空。
func countryISO(s string) string {
	if IsUSCountry(s) {
		return "US"
	}
	if c := countryByName(s); c != nil {
		return c.ISO
	}
	return ""
}

func newFacts(text string) storeFacts {
	f := storeFacts{words: placeWords(text), posts: postsIn(text), phones: map[string]bool{}, emails: map[string]bool{}}
	f.address = len(f.posts) > 0
	for _, e := range emailRegex.FindAllString(text, -1) {
		f.emails[strings.ToLower(e)] = true
	}
	for _, m := range phoneTextRe.FindAllString(text, -1) {
		if t := matchPhone(m); t != "" {
			f.phones[t] = true
		}
	}
	return f
}

// pageFacts 从网站的几页里取资料。网页文字只拿来比对，不会执行，也不发给 AI。
func pageFacts(host string, pages []string) storeFacts {
	var text []string
	for _, p := range pages {
		for _, m := range jsonLDScriptRegex.FindAllStringSubmatch(p, -1) {
			text = append(text, jsonKeyRe.ReplaceAllString(m[1], " "))
		}
		text = append(text, html.UnescapeString(tagRegex.ReplaceAllString(scriptStyleRegex.ReplaceAllString(p, " "), " ")))
	}
	all := strings.Join(text, "\n")
	f := newFacts(all)
	f.host = host
	ex := ExtractContactsFromHTML(strings.Join(pages, "\n"))
	for _, p := range ex.Phones {
		if t := matchPhone(p); t != "" {
			f.phones[t] = true
		}
	}
	for _, e := range ex.Emails {
		f.emails[e] = true
	}
	if len(pages) > 0 {
		f.names = siteNames(pages[0])
		if m := ldCountryRe.FindStringSubmatch(pages[0]); m != nil {
			f.nation, f.country = m[1], countryISO(m[1])
		}
	}
	f.own = CurrentIndustry().ownShop(ClassifyStoreType(all), all)
	return f
}

// siteNames 是网站上写的店名：og:site_name，和标题里的每一段。
func siteNames(page string) []string {
	var out []string
	for _, re := range []*regexp.Regexp{ogSiteNameRe, ogSiteName2} {
		if m := re.FindStringSubmatch(page); m != nil {
			out = append(out, html.UnescapeString(m[1]))
		}
	}
	if m := pageTitleRe.FindStringSubmatch(page); m != nil {
		out = append(out, titleParts(html.UnescapeString(m[1]))...)
	}
	return out
}

func titleParts(title string) []string {
	return strings.FieldsFunc(strings.NewReplacer(" - ", "|", " – ", "|", " — ", "|", " · ", "|", " :: ", "|", ": ", "|").Replace(title), func(r rune) bool { return r == '|' })
}

type verdict int

const (
	matchNone     verdict = iota // 不是这家
	matchUnsure                  // 店名一样，但没有能核对的
	matchConflict                // 店名一样，但地址或电话对不上
	matchYes
)

// regionConflict：两边都写了州或国家，但不一样。
func (k clueKeys) regionConflict(f storeFacts) bool {
	if len(f.posts) > 0 {
		if k.country != "" && k.country != "US" {
			return true
		}
		if k.state != "" {
			for _, p := range f.posts {
				if p.state == k.state {
					return false
				}
			}
			return true
		}
	}
	return k.country != "" && f.country != "" && k.country != f.country
}

func (k clueKeys) zipOrCity(f storeFacts) bool {
	for _, p := range f.posts {
		if k.zip != "" && p.zip == k.zip {
			return true
		}
	}
	city := placeWords(k.city)
	if len(strings.Join(city, "")) < 3 {
		return false
	}
	if k.country != "US" {
		return hasWords(f.words, city)
	}
	if k.state == "" {
		return false
	}
	for name, code := range usStateNames {
		if code == k.state && hasWords(f.words, append(append([]string{}, city...), placeWords(name)...)) {
			return true
		}
	}
	return hasWords(f.words, append(city, strings.ToLower(k.state)))
}

// check 判断搜到的 f 是不是我们这家店。
func (k clueKeys) check(f storeFacts) verdict {
	same, similar := false, hostHasName(f.host, k.name)
	for _, n := range f.names {
		same = same || sameName(k.name, n)
		similar = similar || similarName(k.name, n)
	}
	return k.judge(f, same, similar)
}

func (k clueKeys) judge(f storeFacts, same, similar bool) verdict {
	conflict := k.regionConflict(f)
	phone := k.phone != "" && f.phones[k.phone]
	mail := k.email != "" && f.emails[k.email]
	ownSite := k.domain != "" && f.host == k.domain
	street, unit := k.street.find(f.words)
	near := k.zipOrCity(f)
	for _, p := range f.posts {
		near = near || (k.state != "" && p.state == k.state && street)
	}
	hasRegion := k.zip != "" || k.city != "" || k.state != ""
	street = street && !conflict && (near || !hasRegion)
	few := len(f.phones) <= 3 // 商会、商场那种一页列很多家的不算

	if k.name == "" {
		switch {
		case conflict || (!f.own && CurrentIndustry().strict()):
			return matchNone
		case ownSite || mail || (phone && few):
			return matchYes
		case street && near && few && unit == k.street.unit && f.own: // 只有地址对得上时，要确定是同行业才算
			return matchYes
		}
		return matchNone
	}
	switch {
	case similar && (phone || mail):
		return matchYes
	case ownSite && !conflict:
		return matchYes
	case similar && street:
		return matchYes
	case phone && street && few: // 登记的公司名和招牌不一样
		return matchYes
	case !same:
		return matchNone
	case conflict:
		return matchConflict
	case k.street.num != "" && f.address: // 两边都写了地址，但不是同一个
		return matchConflict
	case near:
		return matchYes
	}
	return matchUnsure
}
