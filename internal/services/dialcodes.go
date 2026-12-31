package services

import (
	"sort"
	"strings"
)

// DialCountry 是打电话时区号下拉框里的一项。
type DialCountry struct {
	ISO   string `json:"iso"`
	Name  string `json:"name"` // 中文名
	Code  string `json:"code"` // 国家区号，不带 +
	Flag  string `json:"flag"`
	Q     string `json:"q"`    // 搜索用的英文名和缩写
	Trunk bool   `json:"-"` // 国内拨打时前面加 0，国际拨打要去掉（英国 07… → +44 7…）
	Min   int    `json:"-"` // 去掉国家区号后号码的位数范围
	Max   int    `json:"-"`
	alias []string
}

// 常见国家，按客户多少大致排序；Name 用中文，alias 是库里 country 字段可能的写法（小写）。
var dialCountries = []DialCountry{
	{ISO: "US", Name: "美国", Code: "1", Min: 10, Max: 10, alias: []string{"usa", "united states", "united states of america", "america", "美国"}},
	{ISO: "CA", Name: "加拿大", Code: "1", Min: 10, Max: 10, alias: []string{"canada", "加拿大"}},
	{ISO: "GB", Name: "英国", Code: "44", Trunk: true, Min: 9, Max: 10, alias: []string{"uk", "united kingdom", "great britain", "britain", "england", "scotland", "wales", "northern ireland", "英国"}},
	{ISO: "AU", Name: "澳大利亚", Code: "61", Trunk: true, Min: 9, Max: 9, alias: []string{"australia", "澳大利亚", "澳洲"}},
	{ISO: "NZ", Name: "新西兰", Code: "64", Trunk: true, Min: 8, Max: 10, alias: []string{"new zealand", "新西兰"}},
	{ISO: "IE", Name: "爱尔兰", Code: "353", Trunk: true, Min: 7, Max: 9, alias: []string{"ireland", "爱尔兰"}},
	{ISO: "DE", Name: "德国", Code: "49", Trunk: true, Min: 6, Max: 11, alias: []string{"germany", "deutschland", "德国"}},
	{ISO: "FR", Name: "法国", Code: "33", Trunk: true, Min: 9, Max: 9, alias: []string{"france", "法国"}},
	{ISO: "IT", Name: "意大利", Code: "39", Min: 6, Max: 11, alias: []string{"italy", "italia", "意大利"}},
	{ISO: "ES", Name: "西班牙", Code: "34", Min: 9, Max: 9, alias: []string{"spain", "españa", "espana", "西班牙"}},
	{ISO: "PT", Name: "葡萄牙", Code: "351", Min: 9, Max: 9, alias: []string{"portugal", "葡萄牙"}},
	{ISO: "NL", Name: "荷兰", Code: "31", Trunk: true, Min: 9, Max: 9, alias: []string{"netherlands", "the netherlands", "holland", "荷兰"}},
	{ISO: "BE", Name: "比利时", Code: "32", Trunk: true, Min: 8, Max: 9, alias: []string{"belgium", "比利时"}},
	{ISO: "LU", Name: "卢森堡", Code: "352", Min: 6, Max: 11, alias: []string{"luxembourg", "卢森堡"}},
	{ISO: "CH", Name: "瑞士", Code: "41", Trunk: true, Min: 9, Max: 9, alias: []string{"switzerland", "瑞士"}},
	{ISO: "AT", Name: "奥地利", Code: "43", Trunk: true, Min: 6, Max: 13, alias: []string{"austria", "奥地利"}},
	{ISO: "DK", Name: "丹麦", Code: "45", Min: 8, Max: 8, alias: []string{"denmark", "丹麦"}},
	{ISO: "SE", Name: "瑞典", Code: "46", Trunk: true, Min: 7, Max: 9, alias: []string{"sweden", "瑞典"}},
	{ISO: "NO", Name: "挪威", Code: "47", Min: 8, Max: 8, alias: []string{"norway", "挪威"}},
	{ISO: "FI", Name: "芬兰", Code: "358", Trunk: true, Min: 6, Max: 11, alias: []string{"finland", "芬兰"}},
	{ISO: "PL", Name: "波兰", Code: "48", Min: 9, Max: 9, alias: []string{"poland", "波兰"}},
	{ISO: "CZ", Name: "捷克", Code: "420", Min: 9, Max: 9, alias: []string{"czech republic", "czechia", "捷克"}},
	{ISO: "GR", Name: "希腊", Code: "30", Min: 10, Max: 10, alias: []string{"greece", "希腊"}},
	{ISO: "TR", Name: "土耳其", Code: "90", Trunk: true, Min: 10, Max: 10, alias: []string{"turkey", "türkiye", "turkiye", "土耳其"}},
	{ISO: "RU", Name: "俄罗斯", Code: "7", Trunk: true, Min: 10, Max: 10, alias: []string{"russia", "russian federation", "俄罗斯"}},
	{ISO: "IL", Name: "以色列", Code: "972", Trunk: true, Min: 8, Max: 9, alias: []string{"israel", "以色列"}},
	{ISO: "AE", Name: "阿联酋", Code: "971", Trunk: true, Min: 8, Max: 9, alias: []string{"uae", "united arab emirates", "emirates", "dubai", "abu dhabi", "阿联酋", "迪拜"}},
	{ISO: "SA", Name: "沙特阿拉伯", Code: "966", Trunk: true, Min: 8, Max: 9, alias: []string{"saudi arabia", "saudi", "ksa", "沙特", "沙特阿拉伯"}},
	{ISO: "QA", Name: "卡塔尔", Code: "974", Min: 8, Max: 8, alias: []string{"qatar", "卡塔尔"}},
	{ISO: "KW", Name: "科威特", Code: "965", Min: 8, Max: 8, alias: []string{"kuwait", "科威特"}},
	{ISO: "CN", Name: "中国", Code: "86", Trunk: true, Min: 10, Max: 11, alias: []string{"china", "prc", "mainland china", "中国", "中国大陆"}},
	{ISO: "HK", Name: "中国香港", Code: "852", Min: 8, Max: 8, alias: []string{"hong kong", "hongkong", "hong kong sar", "香港", "中国香港"}},
	{ISO: "MO", Name: "中国澳门", Code: "853", Min: 8, Max: 8, alias: []string{"macau", "macao", "澳门", "中国澳门"}},
	{ISO: "TW", Name: "中国台湾", Code: "886", Trunk: true, Min: 8, Max: 9, alias: []string{"taiwan", "台湾", "中国台湾"}},
	{ISO: "JP", Name: "日本", Code: "81", Trunk: true, Min: 9, Max: 10, alias: []string{"japan", "日本"}},
	{ISO: "KR", Name: "韩国", Code: "82", Trunk: true, Min: 8, Max: 10, alias: []string{"south korea", "korea", "republic of korea", "韩国"}},
	{ISO: "SG", Name: "新加坡", Code: "65", Min: 8, Max: 8, alias: []string{"singapore", "新加坡"}},
	{ISO: "MY", Name: "马来西亚", Code: "60", Trunk: true, Min: 8, Max: 10, alias: []string{"malaysia", "马来西亚"}},
	{ISO: "TH", Name: "泰国", Code: "66", Trunk: true, Min: 8, Max: 9, alias: []string{"thailand", "泰国"}},
	{ISO: "VN", Name: "越南", Code: "84", Trunk: true, Min: 9, Max: 10, alias: []string{"vietnam", "viet nam", "越南"}},
	{ISO: "PH", Name: "菲律宾", Code: "63", Trunk: true, Min: 8, Max: 10, alias: []string{"philippines", "菲律宾"}},
	{ISO: "ID", Name: "印度尼西亚", Code: "62", Trunk: true, Min: 8, Max: 12, alias: []string{"indonesia", "印尼", "印度尼西亚"}},
	{ISO: "IN", Name: "印度", Code: "91", Trunk: true, Min: 10, Max: 10, alias: []string{"india", "印度"}},
	{ISO: "PK", Name: "巴基斯坦", Code: "92", Trunk: true, Min: 9, Max: 10, alias: []string{"pakistan", "巴基斯坦"}},
	{ISO: "MX", Name: "墨西哥", Code: "52", Min: 10, Max: 10, alias: []string{"mexico", "méxico", "墨西哥"}},
	{ISO: "BR", Name: "巴西", Code: "55", Trunk: true, Min: 10, Max: 11, alias: []string{"brazil", "brasil", "巴西"}},
	{ISO: "AR", Name: "阿根廷", Code: "54", Trunk: true, Min: 10, Max: 11, alias: []string{"argentina", "阿根廷"}},
	{ISO: "CL", Name: "智利", Code: "56", Min: 9, Max: 9, alias: []string{"chile", "智利"}},
	{ISO: "CO", Name: "哥伦比亚", Code: "57", Min: 10, Max: 10, alias: []string{"colombia", "哥伦比亚"}},
	{ISO: "PE", Name: "秘鲁", Code: "51", Min: 8, Max: 9, alias: []string{"peru", "秘鲁"}},
	{ISO: "ZA", Name: "南非", Code: "27", Trunk: true, Min: 9, Max: 9, alias: []string{"south africa", "南非"}},
	{ISO: "EG", Name: "埃及", Code: "20", Trunk: true, Min: 9, Max: 10, alias: []string{"egypt", "埃及"}},
	{ISO: "NG", Name: "尼日利亚", Code: "234", Trunk: true, Min: 8, Max: 10, alias: []string{"nigeria", "尼日利亚"}},
}

func init() {
	for i := range dialCountries {
		c := &dialCountries[i]
		c.Flag = flagEmoji(c.ISO)
		c.alias = append(c.alias, strings.ToLower(c.ISO))
		c.Q = strings.Join(c.alias, " ")
	}
}

func flagEmoji(iso string) string {
	if len(iso) != 2 {
		return ""
	}
	return string([]rune{rune(iso[0]-'A') + 0x1F1E6, rune(iso[1]-'A') + 0x1F1E6})
}

// DialCountries 给打电话窗口的区号下拉框用。
func DialCountries() []DialCountry { return dialCountries }

// countryByName 按库里 country 字段（US / USA / United States / 英国 …）找国家；找不到返回 nil。
func countryByName(country string) *DialCountry {
	c := strings.ToLower(strings.TrimSpace(strings.Trim(country, ".")))
	if c == "" {
		return nil
	}
	for i := range dialCountries {
		for _, a := range dialCountries[i].alias {
			if c == a {
				return &dialCountries[i]
			}
		}
	}
	// 写得长一点的，比如 "Los Angeles, United States"
	for i := range dialCountries {
		for _, a := range dialCountries[i].alias {
			if len(a) > 3 && strings.Contains(c, a) {
				return &dialCountries[i]
			}
		}
	}
	return nil
}

// countryByCode 按区号找第一个国家（+1 返回美国）。
func countryByCode(code string) *DialCountry {
	for i := range dialCountries {
		if dialCountries[i].Code == code {
			return &dialCountries[i]
		}
	}
	return nil
}

// DialCodeValid 区号是不是下拉框里有的。
func DialCodeValid(code string) bool { return countryByCode(code) != nil }

var codesLongestFirst = func() []string {
	seen := map[string]bool{}
	var out []string
	for _, c := range dialCountries {
		if !seen[c.Code] {
			seen[c.Code] = true
			out = append(out, c.Code)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return out
}()

// nationalFits 号码（不含区号）的位数是不是像这个区号的国家的号码。
func nationalFits(code, n string) bool {
	c := countryByCode(code)
	if c == nil || n == "" {
		return false
	}
	if len(n) < c.Min || len(n) > c.Max {
		return false
	}
	switch code {
	case "1": // 北美：区号和局号都不以 0、1 开头
		return n[0] >= '2' && n[3] >= '2'
	case "86": // 中国：11 位手机 1 开头；10–11 位座机不带 0
		return (len(n) == 11 && n[0] == '1') || n[0] != '0'
	}
	return !c.Trunk || n[0] != '0' // 意大利等座机本来就以 0 开头
}

func stripTrunk(code, n string) string {
	if c := countryByCode(code); c != nil && c.Trunk {
		return strings.TrimLeft(n, "0")
	}
	return n
}

func explicitIntl(phone string) (digits string, ok bool) {
	phone = strings.TrimSpace(phone)
	digits = extractDigits(phone)
	if strings.HasPrefix(phone, "+") {
		return digits, true
	}
	if strings.HasPrefix(digits, "00") && len(digits) > 4 {
		return digits[2:], true
	}
	return digits, false
}

// GuessDialCode 推这个号码的国家区号：号码自己带了 +区号 就用它，否则按店铺的国家推；
// 号码明显是别国的（比如美国店里存了 86 开头的 13 位中国手机）就按号码本身判断。推不出来返回空，让用户自己选。
func GuessDialCode(phone, country string) string {
	digits, intl := explicitIntl(phone)
	if digits == "" {
		return ""
	}
	if intl {
		for _, code := range codesLongestFirst {
			if strings.HasPrefix(digits, code) && len(digits) > len(code)+5 {
				return code
			}
		}
		return ""
	}
	if c := countryByName(country); c != nil {
		code := c.Code
		if nationalFits(code, stripTrunk(code, digits)) {
			return code
		}
		if strings.HasPrefix(digits, code) && nationalFits(code, digits[len(code):]) {
			return code
		}
		if g := codeFromDigits(digits, code); g != "" {
			return g
		}
		return code
	}
	return codeFromDigits(digits, "")
}

// codeFromDigits 没写 + 但号码前面就是某国区号、后面位数也对得上（只在 11 位以上时猜，免得把本地号码猜错）。
func codeFromDigits(digits, skip string) string {
	if len(digits) < 11 {
		return ""
	}
	for _, code := range codesLongestFirst {
		if code == skip || code == "1" {
			continue
		}
		if strings.HasPrefix(digits, code) && nationalFits(code, digits[len(code):]) {
			return code
		}
	}
	return ""
}

// NationalNumber 按选定的区号，取出号码里区号后面那一段（去掉重复的区号、国内拨号用的 0）。
func NationalNumber(phone, code string) string {
	digits, intl := explicitIntl(phone)
	if digits == "" || code == "" {
		return digits
	}
	if intl {
		if strings.HasPrefix(digits, code) {
			return stripTrunk(code, digits[len(code):])
		}
		return digits
	}
	n := stripTrunk(code, digits)
	if nationalFits(code, n) {
		return n
	}
	if strings.HasPrefix(digits, code) {
		return stripTrunk(code, digits[len(code):])
	}
	return n
}

// DialNumber 拼成拨号用的完整号码 +区号号码；位数不合理时返回空。
func DialNumber(phone, code string) string {
	code = extractDigits(code)
	if code == "" {
		return ""
	}
	n := NationalNumber(phone, code)
	full := validateE164(code + n)
	if full == "" || len(n) < 4 {
		return ""
	}
	return "+" + full
}

// PrettyDial 显示用：+1 213-555-0101、+44 7700 900123、+86 138 0013 8000。
func PrettyDial(code, national string) string {
	n := national
	switch {
	case code == "1" && len(n) == 10:
		return "+1 " + n[:3] + "-" + n[3:6] + "-" + n[6:]
	case code == "86" && len(n) == 11:
		return "+86 " + n[:3] + " " + n[3:7] + " " + n[7:]
	case len(n) > 6:
		return "+" + code + " " + n[:len(n)-6] + " " + n[len(n)-6:]
	}
	return "+" + code + " " + n
}

// DialCountryFor 区号对应的国家：几个国家共用区号（美国、加拿大都是 +1）时优先店铺所在的国家；没有返回 nil。
func DialCountryFor(code, country string) *DialCountry {
	if c := countryByName(country); c != nil && (code == "" || c.Code == code) {
		return c
	}
	return countryByCode(code)
}

// IsIntlNumber 号码自己带了国际区号（+52… 或 0052…）。
func IsIntlNumber(phone string) bool {
	_, ok := explicitIntl(phone)
	return ok
}
