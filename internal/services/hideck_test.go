package services

import "testing"

func TestCallNumber(t *testing.T) {
	cases := []struct{ phone, country, want string }{
		{"2135550101", "USA", "+12135550101"},
		{"213-555-0101", "US", "+12135550101"},
		{"(213) 555-0101", "USA", "+12135550101"},
		{"1 2135550101", "USA", "+12135550101"},
		{"12135550101", "", ""}, // 国家没填又没写 +：不再默认 +1，让用户选
		{"2135550101", "", ""},
		{"+1 213 555 0101", "", "+12135550101"},
		{"8613800138000", "USA", "+8613800138000"}, // 美国店里存了没写 + 的中国手机
		{"+86 138 0013 8000", "USA", "+8613800138000"},
		{"0086 138 0013 8000", "", "+8613800138000"},
		{"13800138000", "China", "+8613800138000"},
		{"07700 900123", "UK", "+447700900123"},
		{"+44 (0)7700 900123", "", "+447700900123"},
		{"0412 345 678", "Australia", "+61412345678"},
		{"06 1234 5678", "Italy", "+390612345678"}, // 意大利座机的 0 要留着
		{"030 1234567", "Germany", "+49301234567"},
		{"9123 4567", "Singapore", "+6591234567"},
		{"050 123 4567", "UAE", "+971501234567"},
		{"6041234567", "Canada", "+16041234567"},
		{"+44 20 7946 0000", "USA", "+442079460000"},
		{"020 7946 0000", "United Kingdom", "+442079460000"},
		{"123", "USA", ""},
		{"", "USA", ""},
	}
	for _, c := range cases {
		if got := CallNumber(c.phone, c.country); got != c.want {
			t.Errorf("CallNumber(%q,%q) = %q, want %q", c.phone, c.country, got, c.want)
		}
	}
}

func TestSameNumber(t *testing.T) {
	if !SameNumber("+1 213-555-0101", "2135550101") || !SameNumber("+12135550101", "12135550101") {
		t.Error("same US numbers not matched")
	}
	if SameNumber("+12135550101", "+12135550102") || SameNumber("", "") {
		t.Error("different numbers matched")
	}
}

func TestGuessDialCode(t *testing.T) {
	cases := []struct{ phone, country, want string }{
		{"2135550101", "USA", "1"},
		{"8601234567", "USA", "1"}, // 10 位美国号码，86 开头也还是美国
		{"8613800138000", "US", "86"},
		{"2135550101", "", ""},
		{"2135550101", "Atlantis", ""},
		{"+852 9123 4567", "USA", "852"},
		{"9123 4567", "Hong Kong", "852"},
	}
	for _, c := range cases {
		if got := GuessDialCode(c.phone, c.country); got != c.want {
			t.Errorf("GuessDialCode(%q,%q) = %q, want %q", c.phone, c.country, got, c.want)
		}
	}
	if got := DialNumber("2135550101", "86"); got != "+862135550101" {
		t.Errorf("user-picked code not applied: %q", got)
	}
	if PrettyDial("1", "2135550101") != "+1 213-555-0101" || PrettyDial("86", "13800138000") != "+86 138 0013 8000" || PrettyDial("44", "7700900123") != "+44 7700 900123" {
		t.Error("PrettyDial")
	}
	if countryByName("United States") == nil || countryByName("uae").ISO != "AE" || countryByName("GB").Code != "44" {
		t.Error("countryByName")
	}
}
