package services

import (
	"sort"
	"strings"
	"unicode"
)

type DialCodeOption struct {
	Label string
	Code  string
}

// DialCodeOptions 是店铺信息里的区号选项：常用的在前，其余国家跟在后面。
func DialCodeOptions() []DialCodeOption {
	out := commonDialCodes()
	seen := map[string]bool{}
	for _, o := range out {
		seen[o.Code] = true
	}
	for _, c := range dialCountries {
		if !seen[c.Code] {
			seen[c.Code] = true
			out = append(out, DialCodeOption{Label: "+" + c.Code + " (" + c.ISO + ")", Code: c.Code})
		}
	}
	return out
}

func commonDialCodes() []DialCodeOption {
	return []DialCodeOption{
		{Label: "+1 (US/CA)", Code: "1"},
		{Label: "+44 (UK)", Code: "44"},
		{Label: "+61 (AU)", Code: "61"},
		{Label: "+64 (NZ)", Code: "64"},
		{Label: "+49 (DE)", Code: "49"},
		{Label: "+33 (FR)", Code: "33"},
		{Label: "+39 (IT)", Code: "39"},
		{Label: "+34 (ES)", Code: "34"},
		{Label: "+31 (NL)", Code: "31"},
		{Label: "+32 (BE)", Code: "32"},
		{Label: "+353 (IE)", Code: "353"},
		{Label: "+86 (CN)", Code: "86"},
		{Label: "+852 (HK)", Code: "852"},
		{Label: "+65 (SG)", Code: "65"},
		{Label: "+81 (JP)", Code: "81"},
		{Label: "+82 (KR)", Code: "82"},
		{Label: "+91 (IN)", Code: "91"},
		{Label: "+971 (AE)", Code: "971"},
		{Label: "+966 (SA)", Code: "966"},
		{Label: "+52 (MX)", Code: "52"},
		{Label: "+55 (BR)", Code: "55"},
	}
}

func ParsePhoneForEdit(phone, country string) (dialCode, local string) {
	phone = strings.TrimSpace(phone)
	if phone == "" {
		return defaultDialCode(country), ""
	}

	digits := extractDigits(phone)
	if digits == "" {
		return defaultDialCode(country), ""
	}

	if strings.HasPrefix(phone, "+") || strings.HasPrefix(digits, "00") {
		if strings.HasPrefix(digits, "00") && len(digits) > 2 {
			digits = digits[2:]
		}
		if code, rest := splitDialCode(digits); code != "" && rest != "" {
			return code, rest
		}
	}

	code := defaultDialCode(country)
	if code != "" && strings.HasPrefix(digits, code) && len(digits) > len(code)+5 {
		return code, digits[len(code):]
	}

	if strings.HasPrefix(digits, "0") {
		digits = strings.TrimLeft(digits, "0")
	}
	return code, digits
}

func CombinePhone(dialCode, local string) string {
	dialCode = extractDigits(dialCode)
	local = extractDigits(local)
	if dialCode == "" && local == "" {
		return ""
	}
	if local == "" {
		return ""
	}
	if dialCode == "" {
		return "+" + local
	}
	return "+" + dialCode + local
}

func defaultDialCode(country string) string {
	return countryDialCode(country)
}

func splitDialCode(digits string) (code, local string) {
	codes := knownDialCodes()
	sort.Slice(codes, func(i, j int) bool { return len(codes[i]) > len(codes[j]) })
	for _, c := range codes {
		if strings.HasPrefix(digits, c) && len(digits) > len(c)+5 {
			return c, digits[len(c):]
		}
	}
	return "", digits
}

func knownDialCodes() []string {
	seen := map[string]bool{}
	var codes []string
	for _, o := range DialCodeOptions() {
		if !seen[o.Code] {
			seen[o.Code] = true
			codes = append(codes, o.Code)
		}
	}
	return codes
}

func FormatWhatsAppNumber(phone, country string) string {
	phone = strings.TrimSpace(phone)
	if phone == "" {
		return ""
	}

	hasPlus := strings.HasPrefix(phone, "+")
	digits := extractDigits(phone)
	if digits == "" {
		return ""
	}

	if strings.HasPrefix(digits, "00") && len(digits) > 2 {
		digits = digits[2:]
	}

	if hasPlus {
		return validateE164(digits)
	}

	dialCode := countryDialCode(country)
	if dialCode == "" {
		return validateE164(digits)
	}

	// Already starts with known country code (e.g. 44..., 1...)
	if strings.HasPrefix(digits, dialCode) && len(digits) > len(dialCode)+6 {
		return validateE164(digits)
	}

	// UK/AU/etc. local numbers often start with 0
	if strings.HasPrefix(digits, "0") {
		digits = strings.TrimLeft(digits, "0")
	}

	// US/CA: 10-digit local number
	if dialCode == "1" && len(digits) == 10 {
		return validateE164(dialCode + digits)
	}

	// China mobile: 11 digits starting with 1
	if dialCode == "86" && len(digits) == 11 && strings.HasPrefix(digits, "1") {
		return validateE164(dialCode + digits)
	}

	if len(digits) >= 8 {
		return validateE164(dialCode + digits)
	}

	return ""
}

func WhatsAppURL(phone, country string) string {
	n := FormatWhatsAppNumber(phone, country)
	if n == "" {
		return ""
	}
	return "https://wa.me/" + n
}

func extractDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func validateE164(digits string) string {
	if len(digits) < 8 || len(digits) > 15 {
		return ""
	}
	return digits
}

func countryDialCode(country string) string {
	c := strings.ToLower(strings.TrimSpace(country))
	if c == "" {
		return ""
	}
	switch {
	case c == "us" || strings.Contains(c, "united states") || strings.Contains(c, "usa") || strings.Contains(c, "america"):
		return "1"
	case c == "ca" || strings.Contains(c, "canada"):
		return "1"
	case c == "uk" || c == "gb" || strings.Contains(c, "united kingdom") || strings.Contains(c, "england") ||
		strings.Contains(c, "scotland") || strings.Contains(c, "wales"):
		return "44"
	case c == "au" || strings.Contains(c, "australia"):
		return "61"
	case c == "nz" || strings.Contains(c, "new zealand"):
		return "64"
	case c == "de" || strings.Contains(c, "germany"):
		return "49"
	case c == "fr" || strings.Contains(c, "france"):
		return "33"
	case c == "it" || strings.Contains(c, "italy"):
		return "39"
	case c == "es" || strings.Contains(c, "spain"):
		return "34"
	case c == "nl" || strings.Contains(c, "netherlands"):
		return "31"
	case c == "be" || strings.Contains(c, "belgium"):
		return "32"
	case c == "ie" || strings.Contains(c, "ireland"):
		return "353"
	case c == "cn" || strings.Contains(c, "china") || strings.Contains(c, "中国"):
		return "86"
	case c == "hk" || strings.Contains(c, "hong kong"):
		return "852"
	case c == "sg" || strings.Contains(c, "singapore"):
		return "65"
	case c == "jp" || strings.Contains(c, "japan"):
		return "81"
	case c == "kr" || strings.Contains(c, "korea"):
		return "82"
	case c == "in" || strings.Contains(c, "india"):
		return "91"
	case c == "ae" || strings.Contains(c, "emirates") || strings.Contains(c, "dubai"):
		return "971"
	case c == "sa" || strings.Contains(c, "saudi"):
		return "966"
	case c == "mx" || strings.Contains(c, "mexico"):
		return "52"
	case c == "br" || strings.Contains(c, "brazil"):
		return "55"
	default:
		return ""
	}
}
