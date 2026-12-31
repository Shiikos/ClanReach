package services

import (
	"strings"
	"unicode"
)

var storeNameNoise = []string{
	"jewelry", "jewellery", "boutique", "store", "shop", "inc", "llc", "ltd", "co",
	"company", "the", "and", "&",
}

const defaultNameSimilarity = 0.85

// NormalizeStoreName strips noise for fuzzy account matching.
func NormalizeStoreName(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	var b strings.Builder
	for _, r := range name {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	s := b.String()
	for _, noise := range storeNameNoise {
		s = strings.ReplaceAll(s, noise, "")
	}
	return s
}

// StoreNameSimilarity returns 0..1 similarity between two store names.
func StoreNameSimilarity(a, b string) float64 {
	a = NormalizeStoreName(a)
	b = NormalizeStoreName(b)
	if a == "" || b == "" {
		return 0
	}
	if a == b {
		return 1
	}
	dist := levenshtein(a, b)
	maxLen := len(a)
	if len(b) > maxLen {
		maxLen = len(b)
	}
	if maxLen == 0 {
		return 0
	}
	return 1 - float64(dist)/float64(maxLen)
}

func levenshtein(a, b string) int {
	if len(a) == 0 {
		return len(b)
	}
	if len(b) == 0 {
		return len(a)
	}
	prev := make([]int, len(b)+1)
	curr := make([]int, len(b)+1)
	for j := 0; j <= len(b); j++ {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		curr[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			curr[j] = min3(curr[j-1]+1, prev[j]+1, prev[j-1]+cost)
		}
		prev, curr = curr, prev
	}
	return prev[len(b)]
}

func min3(a, b, c int) int {
	if a <= b && a <= c {
		return a
	}
	if b <= c {
		return b
	}
	return c
}

// CountriesCompatible returns true when countries match or one is empty.
func CountriesCompatible(a, b string) bool {
	a = strings.TrimSpace(strings.ToLower(a))
	b = strings.TrimSpace(strings.ToLower(b))
	if a == "" || b == "" {
		return true
	}
	return a == b
}

// MatchAccountByFuzzyName finds the best account id by store name + country.
func MatchAccountByFuzzyName(storeName, country string, candidates []FuzzyAccountCandidate, threshold float64) (int64, string, float64) {
	if threshold <= 0 {
		threshold = defaultNameSimilarity
	}
	storeName = strings.TrimSpace(storeName)
	if storeName == "" {
		return 0, "", 0
	}
	var bestID int64
	var bestScore float64
	for _, c := range candidates {
		if !CountriesCompatible(country, c.Country) {
			continue
		}
		score := StoreNameSimilarity(storeName, c.DisplayName)
		if score >= threshold && score > bestScore {
			bestScore = score
			bestID = c.AccountID
		}
	}
	if bestID == 0 {
		return 0, "", 0
	}
	return bestID, "fuzzy_name_country", bestScore
}

type FuzzyAccountCandidate struct {
	AccountID   int64
	DisplayName string
	Country     string
}

// StoreIdentity 是判断两条资料是不是同一家店要看的几项。
type StoreIdentity struct {
	Website string
	Phone   string
	Address string
	State   string
	Country string
}

// StoresConflict 为 true 表示两边都填了、但对不上：官网、电话、地址、州、国家任何一项不同都算。
// 有一边没填的不算冲突。
func StoresConflict(a, b StoreIdentity) bool {
	if x, y := StoreDomain(a.Website), StoreDomain(b.Website); x != "" && y != "" && x != y {
		return true
	}
	if x, y := phoneTail(a.Phone), phoneTail(b.Phone); x != "" && y != "" && x != y {
		return true
	}
	if x, y := NormalizeAddressForMatch(a.Address), NormalizeAddressForMatch(b.Address); x != "" && y != "" && !SameAddress(a.Address, b.Address) {
		return true
	}
	ca, sa := RegionOf(a.Country, a.State, a.Address)
	cb, sb := RegionOf(b.Country, b.State, b.Address)
	return (ca != "" && cb != "" && ca != cb) || (sa != "" && sb != "" && sa != sb)
}

// SameAddress 比较两个地址：一样，或者一个是另一个开头的完整几个词（只写了街道的那种）。
func SameAddress(a, b string) bool {
	x, y := strings.Fields(NormalizeAddressForMatch(addressWords(a))), strings.Fields(NormalizeAddressForMatch(addressWords(b)))
	if len(x) > len(y) {
		x, y = y, x
	}
	if len(x) == 0 || (len(x) < 3 && len(x) != len(y)) {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

// addressWords 把逗号、句号换成空格，免得「AVE,LAKE」粘成一个词。
func addressWords(s string) string {
	return strings.NewReplacer(",", " ", ".", " ", "#", " ", "\n", " ").Replace(s)
}

// phoneTail 取号码最后 10 位来比，带不带国家码都一样；太短的不比。
func phoneTail(phone string) string {
	d := extractDigits(phone)
	if len(d) < 7 {
		return ""
	}
	if len(d) > 10 {
		d = d[len(d)-10:]
	}
	return d
}

// NormalizePhoneForMatch returns digits-only E.164-ish form for matching.
func NormalizePhoneForMatch(phone string) string {
	return FormatWhatsAppNumber(phone, "")
}
