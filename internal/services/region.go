package services

import (
	"regexp"
	"strings"
)

// RegionBlank 是筛选里「没填」的取值。
const RegionBlank = "-"

// 「FL-R2」这类写法：州代码后面跟着自己分的片区。
var statePrefixRe = regexp.MustCompile(`^([A-Z]{2})\s*-`)

// CountryKey 把国家的各种写法归成一个：US / USA / United States / 美国 都是 US。
// 不认识的国家用大写原文，空的返回空串。
func CountryKey(country string) string {
	country = strings.ReplaceAll(country, ".", "") // U.S.A.
	if IsUSCountry(country) {
		return "US"
	}
	if c := countryByName(country); c != nil {
		return c.ISO
	}
	return strings.ToUpper(strings.Join(strings.Fields(country), " "))
}

// CountryLabel 是 CountryKey 对应的中文名；不认识的原样返回。
func CountryLabel(key string) string {
	if c := countryByName(key); c != nil {
		return c.Name
	}
	return key
}

// USStateKey 把美国的州归成两位代码：fl、Florida、FL-R2 都是 FL；认不出返回空串。
func USStateKey(state string) string {
	code := strings.ToUpper(strings.TrimSpace(state))
	if m := statePrefixRe.FindStringSubmatch(code); m != nil {
		code = m[1]
	}
	if usStateTZ[code] != "" {
		return code
	}
	n := normPlace(state)
	if c := usStateNames[n]; c != "" {
		return c
	}
	return usCityState[n]
}

// RegionOf 返回一家店用来筛选的国家和州。州没填或认不出时从地址里的「FL 33101」找；
// 国家没填但州明显是美国的，算美国。只用来筛选，不改库里的数据。
func RegionOf(country, state, address string) (countryKey, stateKey string) {
	countryKey = CountryKey(country)
	if countryKey == "PUERTO RICO" { // 有人把波多黎各写成国家
		return "US", "PR"
	}
	if countryKey == "" || countryKey == "US" {
		st := USStateKey(state)
		if st == "" {
			if m := usAddrStateRe.FindStringSubmatch(address); m != nil && usStateTZ[m[1]] != "" {
				st = m[1]
			}
		}
		if st != "" {
			return "US", st
		}
	}
	return countryKey, strings.ToUpper(strings.Join(strings.Fields(state), " "))
}
