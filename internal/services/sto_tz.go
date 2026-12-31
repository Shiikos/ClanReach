package services

import (
	"regexp"
	"strings"
	"time"
	_ "time/tzdata" // 时区数据打进程序里，不依赖系统装没装 tzdata
)

// 美国各州所在时区（跨时区的州按人口多的一边）。
var usStateTZ = map[string]string{
	"CT": "America/New_York", "DE": "America/New_York", "FL": "America/New_York", "GA": "America/New_York",
	"ME": "America/New_York", "MD": "America/New_York", "MA": "America/New_York", "NH": "America/New_York",
	"NJ": "America/New_York", "NY": "America/New_York", "NC": "America/New_York", "OH": "America/New_York",
	"PA": "America/New_York", "RI": "America/New_York", "SC": "America/New_York", "VT": "America/New_York",
	"VA": "America/New_York", "WV": "America/New_York", "DC": "America/New_York", "MI": "America/Detroit",
	"IN": "America/Indiana/Indianapolis", "KY": "America/New_York",
	"AL": "America/Chicago", "AR": "America/Chicago", "IL": "America/Chicago", "IA": "America/Chicago",
	"LA": "America/Chicago", "MN": "America/Chicago", "MS": "America/Chicago", "MO": "America/Chicago",
	"OK": "America/Chicago", "WI": "America/Chicago", "TX": "America/Chicago", "KS": "America/Chicago",
	"NE": "America/Chicago", "SD": "America/Chicago", "ND": "America/Chicago", "TN": "America/Chicago",
	"CO": "America/Denver", "MT": "America/Denver", "NM": "America/Denver", "UT": "America/Denver",
	"WY": "America/Denver", "ID": "America/Boise", "AZ": "America/Phoenix",
	"CA": "America/Los_Angeles", "NV": "America/Los_Angeles", "OR": "America/Los_Angeles", "WA": "America/Los_Angeles",
	"AK": "America/Anchorage", "HI": "Pacific/Honolulu", "PR": "America/Puerto_Rico",
}

var usStateNames = map[string]string{
	"alabama": "AL", "alaska": "AK", "arizona": "AZ", "arkansas": "AR", "california": "CA", "colorado": "CO",
	"connecticut": "CT", "delaware": "DE", "florida": "FL", "georgia": "GA", "hawaii": "HI", "idaho": "ID",
	"illinois": "IL", "indiana": "IN", "iowa": "IA", "kansas": "KS", "kentucky": "KY", "louisiana": "LA",
	"maine": "ME", "maryland": "MD", "massachusetts": "MA", "michigan": "MI", "minnesota": "MN",
	"mississippi": "MS", "missouri": "MO", "montana": "MT", "nebraska": "NE", "nevada": "NV",
	"new hampshire": "NH", "new jersey": "NJ", "new mexico": "NM", "new york": "NY", "north carolina": "NC",
	"north dakota": "ND", "ohio": "OH", "oklahoma": "OK", "oregon": "OR", "pennsylvania": "PA",
	"rhode island": "RI", "south carolina": "SC", "south dakota": "SD", "tennessee": "TN", "texas": "TX",
	"utah": "UT", "vermont": "VT", "virginia": "VA", "washington": "WA", "west virginia": "WV",
	"wisconsin": "WI", "wyoming": "WY", "district of columbia": "DC", "puerto rico": "PR",
}

// 填在「州」一栏里的常见城市名。
var usCityState = map[string]string{
	"miami": "FL", "orlando": "FL", "tampa": "FL", "new york city": "NY", "nyc": "NY", "brooklyn": "NY",
	"los angeles": "CA", "san francisco": "CA", "san diego": "CA", "chicago": "IL", "houston": "TX",
	"dallas": "TX", "austin": "TX", "atlanta": "GA", "boston": "MA", "seattle": "WA", "las vegas": "NV",
	"phoenix": "AZ", "denver": "CO", "philadelphia": "PA",
}

var caProvTZ = map[string]string{
	"BC": "America/Vancouver", "AB": "America/Edmonton", "SK": "America/Regina", "MB": "America/Winnipeg",
	"ON": "America/Toronto", "QC": "America/Toronto", "NB": "America/Halifax", "NS": "America/Halifax",
	"PE": "America/Halifax", "NL": "America/St_Johns",
	"british columbia": "America/Vancouver", "alberta": "America/Edmonton", "ontario": "America/Toronto",
	"quebec": "America/Toronto", "nova scotia": "America/Halifax", "manitoba": "America/Winnipeg",
}

var auStateTZ = map[string]string{
	"NSW": "Australia/Sydney", "VIC": "Australia/Melbourne", "QLD": "Australia/Brisbane", "WA": "Australia/Perth",
	"SA": "Australia/Adelaide", "TAS": "Australia/Hobart", "ACT": "Australia/Sydney", "NT": "Australia/Darwin",
	"new south wales": "Australia/Sydney", "victoria": "Australia/Melbourne", "queensland": "Australia/Brisbane",
	"western australia": "Australia/Perth", "south australia": "Australia/Adelaide", "tasmania": "Australia/Hobart",
}

// 只有一个主要时区的国家（名字和两位代码都认）。
var countryTZ = map[string]string{
	"uk": "Europe/London", "gb": "Europe/London", "united kingdom": "Europe/London", "england": "Europe/London",
	"scotland": "Europe/London", "wales": "Europe/London", "great britain": "Europe/London",
	"ie": "Europe/Dublin", "ireland": "Europe/Dublin", "fr": "Europe/Paris", "france": "Europe/Paris",
	"de": "Europe/Berlin", "germany": "Europe/Berlin", "it": "Europe/Rome", "italy": "Europe/Rome",
	"es": "Europe/Madrid", "spain": "Europe/Madrid", "nl": "Europe/Amsterdam", "netherlands": "Europe/Amsterdam",
	"be": "Europe/Brussels", "belgium": "Europe/Brussels", "ch": "Europe/Zurich", "switzerland": "Europe/Zurich",
	"at": "Europe/Vienna", "austria": "Europe/Vienna", "se": "Europe/Stockholm", "sweden": "Europe/Stockholm",
	"no": "Europe/Oslo", "norway": "Europe/Oslo", "dk": "Europe/Copenhagen", "denmark": "Europe/Copenhagen",
	"fi": "Europe/Helsinki", "finland": "Europe/Helsinki", "pl": "Europe/Warsaw", "poland": "Europe/Warsaw",
	"pt": "Europe/Lisbon", "portugal": "Europe/Lisbon", "gr": "Europe/Athens", "greece": "Europe/Athens",
	"cz": "Europe/Prague", "czech republic": "Europe/Prague", "czechia": "Europe/Prague",
	"tr": "Europe/Istanbul", "turkey": "Europe/Istanbul", "il": "Asia/Jerusalem", "israel": "Asia/Jerusalem",
	"ae": "Asia/Dubai", "uae": "Asia/Dubai", "united arab emirates": "Asia/Dubai", "dubai": "Asia/Dubai",
	"sa": "Asia/Riyadh", "saudi arabia": "Asia/Riyadh", "qa": "Asia/Qatar", "qatar": "Asia/Qatar",
	"kw": "Asia/Kuwait", "kuwait": "Asia/Kuwait", "in": "Asia/Kolkata", "india": "Asia/Kolkata",
	"sg": "Asia/Singapore", "singapore": "Asia/Singapore", "hk": "Asia/Hong_Kong", "hong kong": "Asia/Hong_Kong",
	"jp": "Asia/Tokyo", "japan": "Asia/Tokyo", "kr": "Asia/Seoul", "south korea": "Asia/Seoul", "korea": "Asia/Seoul",
	"cn": "Asia/Shanghai", "china": "Asia/Shanghai", "tw": "Asia/Taipei", "taiwan": "Asia/Taipei",
	"my": "Asia/Kuala_Lumpur", "malaysia": "Asia/Kuala_Lumpur", "th": "Asia/Bangkok", "thailand": "Asia/Bangkok",
	"ph": "Asia/Manila", "philippines": "Asia/Manila", "nz": "Pacific/Auckland", "new zealand": "Pacific/Auckland",
	"za": "Africa/Johannesburg", "south africa": "Africa/Johannesburg",
	"mx": "America/Mexico_City", "mexico": "America/Mexico_City", "br": "America/Sao_Paulo", "brazil": "America/Sao_Paulo",
	"ar": "America/Argentina/Buenos_Aires", "argentina": "America/Argentina/Buenos_Aires",
	"cl": "America/Santiago", "chile": "America/Santiago", "co": "America/Bogota", "colombia": "America/Bogota",
}

var usAddrStateRe = regexp.MustCompile(`\b([A-Z]{2})\s+\d{5}(?:-\d{4})?\b`)

func normPlace(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, ".", "")
	return strings.Join(strings.Fields(s), " ")
}

func isUS(c string) bool {
	switch c {
	case "us", "usa", "united states", "united states of america", "america", "美国":
		return true
	}
	return false
}

// GuessTimezone 按店铺的国家、州和地址猜对方时区。猜不出返回 nil。
func GuessTimezone(country, state, address string) *time.Location {
	c := normPlace(country)
	st := strings.TrimSpace(state)
	stN := normPlace(state)
	addrState := ""
	if m := usAddrStateRe.FindStringSubmatch(address); m != nil {
		addrState = m[1]
	}

	usCode := func() string {
		if code := strings.ToUpper(st); usStateTZ[code] != "" {
			return code
		}
		if code := usStateNames[stN]; code != "" {
			return code
		}
		if code := usCityState[stN]; code != "" {
			return code
		}
		if usStateTZ[addrState] != "" {
			return addrState
		}
		return ""
	}

	name := ""
	switch {
	case isUS(c):
		if code := usCode(); code != "" {
			name = usStateTZ[code]
		} else {
			// 不知道哪个州：用美国中部时间，东西两岸都还在上班时间附近。
			name = "America/Chicago"
		}
	case c == "ca" || c == "canada":
		name = caProvTZ[strings.ToUpper(st)]
		if name == "" {
			name = caProvTZ[stN]
		}
		if name == "" {
			name = "America/Toronto"
		}
	case c == "au" || c == "australia":
		name = auStateTZ[strings.ToUpper(st)]
		if name == "" {
			name = auStateTZ[stN]
		}
		if name == "" {
			name = "Australia/Sydney"
		}
	case c == "":
		// 没填国家，但州或地址明显是美国的。
		if code := usCode(); code != "" {
			name = usStateTZ[code]
		}
	default:
		name = countryTZ[c]
	}
	if name == "" {
		return nil
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil
	}
	return loc
}
