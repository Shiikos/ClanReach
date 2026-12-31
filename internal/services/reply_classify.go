package services

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// 回信分类。外出和退订由系统自动处理，不再提醒用户。
const (
	ReplyInterested    = "interested"
	ReplyPricing       = "pricing"
	ReplyLater         = "later"
	ReplyNotInterested = "not_interested"
	ReplyOutOfOffice   = "out_of_office"
	ReplyUnsubscribe   = "unsubscribe"
	ReplyOther         = "other"
)

// ReplyCategoryLabel 是给用户看的分类名。
func ReplyCategoryLabel(c string) string {
	switch c {
	case ReplyInterested:
		return "有兴趣"
	case ReplyPricing:
		return "要价格/样品"
	case ReplyLater:
		return "以后再说"
	case ReplyNotInterested:
		return "不感兴趣"
	case ReplyOutOfOffice:
		return "外出自动回复"
	case ReplyUnsubscribe:
		return "退订"
	case ReplyOther:
		return "其他"
	}
	return "未分类"
}

// ReplyCategoryNeedsAttention：这几类值得人去回。
func ReplyCategoryNeedsAttention(c string) bool {
	return c == ReplyInterested || c == ReplyPricing || c == ReplyOther || c == ""
}

// ReplyClass 是一封回信的分类结果。
type ReplyClass struct {
	Category string
	// 外出回复里写明的回来日期；没写时为空，由调用方按默认天数顺延。
	BackOn *time.Time
	// 分类依据：rule 规则、ai AI。
	By string
}

var (
	oooPatterns = []string{
		"out of office", "out of the office", "automatic reply", "auto-reply", "autoreply", "auto reply",
		"on vacation", "on holiday", "on annual leave", "away from the office", "away until", "currently away",
		"limited access to email", "i am travelling", "i'm travelling", "i am traveling", "i'm traveling",
		"abwesenheit", "absence du bureau", "réponse automatique", "fuera de la oficina", "respuesta automática",
		"自动回复", "休假", "不在办公室",
	}
	unsubPatterns = []string{
		"unsubscribe", "remove me", "take me off", "stop emailing", "stop sending", "do not contact",
		"don't contact", "do not email", "don't email", "no more emails", "opt out", "opt-out",
		"remove my email", "remove us from", "退订", "不要再发",
	}
	notInterestedPatterns = []string{
		"not interested", "no thank you", "no thanks", "we are not looking", "we're not looking",
		"not a good fit", "we already have a supplier", "we have our own", "please don't", "not at this time",
	}
	pricingPatterns = []string{
		"price list", "pricelist", "price sheet", "wholesale price", "catalog", "catalogue", "line sheet", "linesheet",
		"moq", "minimum order", "how much", "pricing", "quote", "quotation", "send me prices", "samples",
	}
	laterPatterns = []string{
		"maybe later", "next season", "next year", "in a few months", "not right now", "reach out again",
		"contact me in", "check back", "after the holidays", "after christmas", "early next",
	}
	interestedPatterns = []string{
		"interested", "tell me more", "sounds good", "love to see", "would like to see", "let's talk", "lets talk",
		"call me", "schedule a call", "send more", "more information", "more info",
	}
	monthNames = map[string]time.Month{
		"jan": 1, "january": 1, "feb": 2, "february": 2, "mar": 3, "march": 3, "apr": 4, "april": 4, "may": 5,
		"jun": 6, "june": 6, "jul": 7, "july": 7, "aug": 8, "august": 8, "sep": 9, "sept": 9, "september": 9,
		"oct": 10, "october": 10, "nov": 11, "november": 11, "dec": 12, "december": 12,
	}
	reDayMonth = regexp.MustCompile(`(?i)\b(\d{1,2})(?:st|nd|rd|th)?\s+(jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|june?|july?|aug(?:ust)?|sept?(?:ember)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?)\b`)
	reMonthDay = regexp.MustCompile(`(?i)\b(jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|june?|july?|aug(?:ust)?|sept?(?:ember)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?)\s+(\d{1,2})(?:st|nd|rd|th)?\b`)
	reISODate  = regexp.MustCompile(`\b(20\d\d)-(\d{1,2})-(\d{1,2})\b`)
	reSlash    = regexp.MustCompile(`\b(\d{1,2})[./](\d{1,2})[./](20\d\d)\b`)
)

func containsAny(s string, pats []string) bool {
	for _, p := range pats {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

// RuleClassifyReply 用关键词分类。外出和退订靠规则就很准，AI 不可用时其他类也能粗分。
// ok=false 表示规则判断不了，交给 AI。
func RuleClassifyReply(subject, body string, received time.Time) (ReplyClass, bool) {
	sub := strings.ToLower(subject)
	text := strings.ToLower(subject + "\n" + body)
	if containsAny(sub, oooPatterns) || (containsAny(text, oooPatterns) && len([]rune(body)) < 1500) {
		return ReplyClass{Category: ReplyOutOfOffice, BackOn: findReturnDate(body, received), By: "rule"}, true
	}
	if containsAny(text, unsubPatterns) {
		return ReplyClass{Category: ReplyUnsubscribe, By: "rule"}, true
	}
	if containsAny(text, notInterestedPatterns) {
		return ReplyClass{Category: ReplyNotInterested, By: "rule"}, true
	}
	switch {
	case containsAny(text, pricingPatterns):
		return ReplyClass{Category: ReplyPricing, By: "rule"}, false
	case containsAny(text, laterPatterns):
		return ReplyClass{Category: ReplyLater, By: "rule"}, false
	case containsAny(text, interestedPatterns):
		return ReplyClass{Category: ReplyInterested, By: "rule"}, false
	}
	return ReplyClass{Category: ReplyOther, By: "rule"}, false
}

// findReturnDate 从外出回复里找回来的日期，只取收信之后 60 天内的。
func findReturnDate(body string, received time.Time) *time.Time {
	if received.IsZero() {
		received = time.Now()
	}
	var cands []time.Time
	year := received.Year()
	add := func(y int, m time.Month, d int) {
		if m < 1 || m > 12 || d < 1 || d > 31 {
			return
		}
		t := time.Date(y, m, d, 9, 0, 0, 0, time.UTC)
		if y == year && t.Before(received.AddDate(0, 0, -1)) {
			t = t.AddDate(1, 0, 0) // 12 月收到写「Jan 5」的，是明年
		}
		cands = append(cands, t)
	}
	for _, m := range reDayMonth.FindAllStringSubmatch(body, -1) {
		var d int
		fmt.Sscan(m[1], &d)
		add(year, monthNames[strings.ToLower(m[2])], d)
	}
	for _, m := range reMonthDay.FindAllStringSubmatch(body, -1) {
		var d int
		fmt.Sscan(m[2], &d)
		add(year, monthNames[strings.ToLower(m[1])], d)
	}
	for _, m := range reISODate.FindAllStringSubmatch(body, -1) {
		var y, mo, d int
		fmt.Sscan(m[1], &y)
		fmt.Sscan(m[2], &mo)
		fmt.Sscan(m[3], &d)
		add(y, time.Month(mo), d)
	}
	for _, m := range reSlash.FindAllStringSubmatch(body, -1) {
		var a, b, y int
		fmt.Sscan(m[1], &a)
		fmt.Sscan(m[2], &b)
		fmt.Sscan(m[3], &y)
		add(y, time.Month(b), a) // 欧洲写法 日/月/年 更常见
	}
	var best *time.Time
	for i := range cands {
		t := cands[i]
		if t.Before(received) || t.After(received.AddDate(0, 0, 60)) {
			continue
		}
		if best == nil || t.After(*best) {
			best = &t
		}
	}
	return best
}

// ClassifyReply 用 AI 给回信分类，AI 不可用或出错时退回到规则结果。
func (c *DeepSeekClient) ClassifyReply(subject, body string, received time.Time) ReplyClass {
	rule, sure := RuleClassifyReply(subject, body, received)
	if sure || c == nil || c.APIKey == "" {
		return rule
	}
	b := []rune(body)
	if len(b) > 3000 {
		b = b[:3000]
	}
	prompt := `You classify a reply to a B2B cold email from a wholesale supplier to a business customer.
Pick exactly one category:
- interested: wants to talk, learn more, or see products
- pricing: asks for prices, catalogue, line sheet, MOQ, samples or terms
- later: not now but open in the future
- not_interested: declines
- out_of_office: automatic away / vacation reply
- unsubscribe: asks to stop emailing or be removed
- other: anything else (wrong person, forwarded, question unrelated)
Answer only with JSON like {"category":"pricing"}.

Subject: ` + subject + "\n\nReply:\n" + string(b)
	out, err := c.chat(prompt, c.modelName())
	if err != nil {
		return rule
	}
	out = strings.TrimSpace(out)
	if i := strings.Index(out, "{"); i >= 0 {
		if j := strings.LastIndex(out, "}"); j > i {
			out = out[i : j+1]
		}
	}
	var r struct {
		Category string `json:"category"`
	}
	if json.Unmarshal([]byte(out), &r) != nil {
		return rule
	}
	switch r.Category {
	case ReplyInterested, ReplyPricing, ReplyLater, ReplyNotInterested, ReplyOther:
		return ReplyClass{Category: r.Category, By: "ai"}
	case ReplyOutOfOffice:
		return ReplyClass{Category: r.Category, BackOn: findReturnDate(body, received), By: "ai"}
	case ReplyUnsubscribe:
		return ReplyClass{Category: r.Category, By: "ai"}
	}
	return rule
}
