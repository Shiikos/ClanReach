package services

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const monthWords = `jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|june?|july?|aug(?:ust)?|sept?(?:ember)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?`

var (
	reLaterDMY   = regexp.MustCompile(`(?i)\b(\d{1,2})(?:st|nd|rd|th)?\s+(?:of\s+)?(` + monthWords + `)\b(?:,?\s+(20\d\d)\b)?`)
	reLaterMDY   = regexp.MustCompile(`(?i)\b(` + monthWords + `)\.?\s+(\d{1,2})(?:st|nd|rd|th)?\b(?:,?\s+(20\d\d)\b)?`)
	reLaterMonth = regexp.MustCompile(`(?i)\b(?:in|early|until|after|from|by|around)\s+(` + monthWords + `)\b(?:,?\s+(20\d\d)\b)?`)
	reLaterIn    = regexp.MustCompile(`(?i)\bin\s+(?:about\s+)?(\d{1,2}|an?|one|two|three|four|five|six)\s+(day|week|month)s?\b`)
	reLaterCN    = regexp.MustCompile(`(?:(20\d\d)\s*年\s*)?(\d{1,2})\s*月\s*(\d{1,2})\s*[日号]`)
	reQuoteStart = regexp.MustCompile(`(?im)^\s*(?:>|on\s.{5,200}\swrote:|-{2,}\s*original message|from:\s|发件人[:：]|在\s?.{5,200}写道[:：])`)
	numberWords  = map[string]int{"a": 1, "an": 1, "one": 1, "two": 2, "three": 3, "four": 4, "five": 5, "six": 6}
)

// AddMonths 往后推 n 个月；那个月没有这一天时取月底，1 月 31 日的一个月后是 2 月底。
func AddMonths(t time.Time, n int) time.Time {
	first := time.Date(t.Year(), t.Month()+time.Month(n), 1, 0, 0, 0, 0, t.Location())
	last := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(t.Day(), last)-1)
}

// FindLaterDate 从「以后再说」的来信里找对方写明的日期，给设提醒预填。
// 返回日期和信里的原话。引用的旧信不看；分不清月日先后的（05/06/2027）不猜；只取 now 之后一年半以内、信里最先写到的。
func FindLaterDate(body string, received, now time.Time) (day time.Time, words string, ok bool) {
	if loc := reQuoteStart.FindStringIndex(body); loc != nil {
		body = body[:loc[0]]
	}
	if r := []rune(body); len(r) > 5000 {
		body = string(r[:5000])
	}
	received = received.In(now.Location())
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	pos := len(body) + 1
	take := func(at []int, t time.Time) {
		if at[0] < pos && t.After(today) && t.Before(today.AddDate(1, 6, 0)) {
			day, words, pos, ok = t, strings.Join(strings.Fields(body[at[0]:at[1]]), " "), at[0], true
		}
	}
	// 没写年份的，算收信之后最近的那一天。
	date := func(at []int, y string, m time.Month, d int) {
		year := received.Year()
		if y != "" {
			year, _ = strconv.Atoi(y)
		}
		t := time.Date(year, m, d, 0, 0, 0, 0, now.Location())
		if t.Month() != m || t.Day() != d {
			return // 2 月 30 日这种
		}
		if y == "" && t.Before(received.AddDate(0, 0, -1)) {
			t = t.AddDate(1, 0, 0)
		}
		take(at, t)
	}
	group := func(at []int, i int) string {
		if at[2*i] < 0 {
			return ""
		}
		return strings.ToLower(body[at[2*i]:at[2*i+1]])
	}
	num := func(s string) int { n, _ := strconv.Atoi(s); return n }
	for _, at := range reLaterDMY.FindAllStringSubmatchIndex(body, -1) {
		date(at, group(at, 3), monthNames[group(at, 2)], num(group(at, 1)))
	}
	for _, at := range reLaterMDY.FindAllStringSubmatchIndex(body, -1) {
		date(at, group(at, 3), monthNames[group(at, 1)], num(group(at, 2)))
	}
	for _, at := range reISODate.FindAllStringSubmatchIndex(body, -1) {
		date(at, group(at, 1), time.Month(num(group(at, 2))), num(group(at, 3)))
	}
	for _, at := range reLaterCN.FindAllStringSubmatchIndex(body, -1) {
		date(at, group(at, 1), time.Month(num(group(at, 2))), num(group(at, 3)))
	}
	for _, at := range reSlash.FindAllStringSubmatchIndex(body, -1) {
		a, b := num(group(at, 1)), num(group(at, 2))
		switch {
		case a > 12 || a == b:
			date(at, group(at, 3), time.Month(b), a)
		case b > 12:
			date(at, group(at, 3), time.Month(a), b)
		}
	}
	for _, at := range reLaterIn.FindAllStringSubmatchIndex(body, -1) {
		n := numberWords[group(at, 1)]
		if n == 0 {
			n = num(group(at, 1))
		}
		base := time.Date(received.Year(), received.Month(), received.Day(), 0, 0, 0, 0, now.Location())
		switch group(at, 2) {
		case "day":
			take(at, base.AddDate(0, 0, n))
		case "week":
			take(at, base.AddDate(0, 0, 7*n))
		case "month":
			take(at, AddMonths(base, n))
		}
	}
	// 只写了月份的取 1 号；后面跟着几号的上面已经认过，位置更靠后，这里要让开。
	for _, at := range reLaterMonth.FindAllStringSubmatchIndex(body, -1) {
		if reDayAfter.MatchString(body[at[3]:]) {
			continue
		}
		date(at, group(at, 2), monthNames[group(at, 1)], 1)
	}
	return day, words, ok
}

var reDayAfter = regexp.MustCompile(`^\.?\s+\d{1,2}(?:\D|$)`)

// ReminderDay 把「明天、一周后、一个月后」换成日期。
func ReminderDay(preset string, now time.Time) (string, error) {
	switch preset {
	case "tomorrow":
		return now.AddDate(0, 0, 1).Format("2006-01-02"), nil
	case "week":
		return now.AddDate(0, 0, 7).Format("2006-01-02"), nil
	case "month":
		return AddMonths(now, 1).Format("2006-01-02"), nil
	}
	return "", fmt.Errorf("不认识的日期：%s", preset)
}
