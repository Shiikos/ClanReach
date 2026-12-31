package services

import (
	"testing"
	"time"
)

func TestFindLaterDate(t *testing.T) {
	loc := time.FixedZone("x", 8*3600)
	now := time.Date(2026, 11, 20, 23, 30, 0, 0, loc)
	for body, want := range map[string]string{
		"Please get back to me on January 15.":      "2027-01-15",
		"Try us again after 3rd of March, 2027":     "2027-03-03",
		"check back 2027-02-01":                     "2027-02-01",
		"Reach out in early spring, maybe in March": "2027-03-01",
		"Contact me in two weeks please":            "2026-12-04",
		"in 3 months":                               "2027-02-20",
		"明年再说，2027年3月5日之后联系":                        "2027-03-05",
		"on 25/01/2027":                             "2027-01-25",
		"on 01/25/2027":                             "2027-01-25",
		"on 05/06/2027":                             "", // 分不清 5 月还是 6 月
		"maybe next year":                           "",
		"We may be interested later":                "",
		"We met on November 3, 2026, not now":       "", // 已经过了
		"after Feb 30":                              "",
		"call me in 2031-01-01":                     "",
		"Later please.\n\nOn Dec 1, 2026 Alex wrote:\n> see you Jan 5": "",
		"Later.\n> meet January 9":                                     "",
		"":                                                             "",
	} {
		day, words, ok := FindLaterDate(body, now.Add(-time.Hour), now)
		got := ""
		if ok {
			got = day.Format("2006-01-02")
		}
		if got != want || ok != (words != "") {
			t.Errorf("%q 得到 %q（%q），要 %q", body, got, words, want)
		}
	}
}

func TestReminderDay(t *testing.T) {
	now := time.Date(2027, 1, 31, 9, 0, 0, 0, time.UTC)
	for k, want := range map[string]string{"tomorrow": "2027-02-01", "week": "2027-02-07", "month": "2027-02-28", "x": ""} {
		if got, err := ReminderDay(k, now); got != want || (err != nil) != (want == "") {
			t.Errorf("%s 得到 %s %v", k, got, err)
		}
	}
	if got := AddMonths(time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC), 2).Format("2006-01-02"); got != "2027-02-28" {
		t.Error(got)
	}
}
