package services

import (
	"regexp"
	"strings"
	"unicode"
)

// 收件人姓名占位符：[First Name] / {{first_name}} / <Contact Name> 等写法。
const recipientNameTokens = `first[\s_-]*name|full[\s_-]*name|contact[\s_-]*name|recipient[\s_-]*name|customer[\s_-]*name|prospect[\s_-]*name|their[\s_-]*name|name`

const senderNameTokens = `my[\s_-]*name|your[\s_-]*name|sender[\s_-]*name|your[\s_-]*full[\s_-]*name`

func placeholderPattern(tokens string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)(?:\[\s*(?:` + tokens + `)\s*\]|\{\{\s*(?:` + tokens + `)\s*\}\}|\{\s*(?:` + tokens + `)\s*\}|<\s*(?:` + tokens + `)\s*>)`)
}

var (
	namePlaceholderRe   = placeholderPattern(recipientNameTokens)
	senderPlaceholderRe = placeholderPattern(senderNameTokens)
	// 只匹配不跨越 HTML 标签的称呼行，如 <p>Hi Yuki Team,</p>
	greetingRe = regexp.MustCompile(`(?i)\b(Hi|Hello|Hey|Dear|Greetings)\b([^,，<>]{0,80})([,，])`)
	titleRe    = regexp.MustCompile(`(?i)^(mr|mrs|ms|miss|dr|prof|sir|madam)\.?\s+`)
)

// 公司名特征词：出现这些词说明 name 字段存的是公司而不是联系人。
var companyNameHints = []string{
	"inc", "inc.", "llc", "l.l.c", "ltd", "ltd.", "limited", "co", "co.", "corp", "corp.",
	"corporation", "company", "group", "team", "store", "stores", "shop", "boutique",
	"jewelers", "jewellers", "jewelry", "jewellery", "gmbh", "pty", "pte", "bv", "nv",
	"sarl", "enterprises", "enterprise", "trading", "studio", "gallery", "collection",
}

// 常见的岗位/邮箱别名占位，不是真实姓名。
var nonPersonNames = map[string]bool{
	"owner": true, "manager": true, "sales": true, "info": true, "contact": true,
	"admin": true, "support": true, "team": true, "service": true, "purchasing": true,
	"director": true, "ceo": true, "founder": true, "buyer": true, "customer": true,
	"there": true, "friend": true, "n/a": true, "na": true, "unknown": true,
}

func hasCJK(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) ||
			unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
			return true
		}
	}
	return false
}

func looksLikeCompany(name string) bool {
	fields := strings.Fields(strings.ToLower(name))
	for _, f := range fields {
		f = strings.Trim(f, ".,&")
		for _, hint := range companyNameHints {
			if f == strings.Trim(hint, ".") {
				return true
			}
		}
	}
	return false
}

// FirstName 从 CRM 的联系人姓名中取出可用于称呼的名字。
// 无法判断为真实人名时返回空串，调用方应回退到 "there"。
func FirstName(raw string) string {
	name := strings.TrimSpace(raw)
	if name == "" || strings.Contains(name, "@") {
		return ""
	}
	if namePlaceholderRe.MatchString(name) {
		return ""
	}
	name = titleRe.ReplaceAllString(name, "")
	if idx := strings.IndexAny(name, ",，"); idx >= 0 {
		name = strings.TrimSpace(name[:idx])
	}
	if name == "" || looksLikeCompany(name) {
		return ""
	}
	// 中日韩姓名不按空格拆分，整体作为称呼。
	if hasCJK(name) {
		return name
	}

	fields := strings.Fields(name)
	if len(fields) == 0 {
		return ""
	}
	first := strings.Trim(fields[0], ".,;:'\"()")
	if nonPersonNames[strings.ToLower(first)] {
		return ""
	}

	letters := 0
	for _, r := range first {
		if unicode.IsLetter(r) {
			letters++
		}
	}
	if letters < 2 {
		return ""
	}
	if first == strings.ToUpper(first) {
		runes := []rune(strings.ToLower(first))
		runes[0] = unicode.ToUpper(runes[0])
		first = string(runes)
	}
	return first
}

// NormalizeGreeting 修正 AI 生成邮件里的称呼：
// 有姓名时把开头的称呼统一成收件人名字（消除 "Hi Acme Team," 这类公司称呼），
// 没有姓名时把残留的占位符称呼改成 "Hi there,"，并清掉正文其余的姓名占位符。
func NormalizeGreeting(text, firstName string) string {
	if text == "" {
		return text
	}
	out := rewriteGreeting(text, firstName)
	return namePlaceholderRe.ReplaceAllString(out, firstName)
}

// ReplaceSenderPlaceholders 用发信人姓名替换 [My Name] 一类落款占位符。
func ReplaceSenderPlaceholders(text, senderName string) string {
	return senderPlaceholderRe.ReplaceAllString(text, senderName)
}

// MergePlaceholders 在发送前把收件人姓名合并进主题和正文，
// 同时纠正已经生成入库的错误称呼。
func MergePlaceholders(text, name string) string {
	return NormalizeGreeting(text, FirstName(name))
}

// 称呼只可能出现在正文开头，限制搜索范围避免误改正文里的 "Dear customers," 之类表述。
const greetingSearchLimit = 400

func rewriteGreeting(text, firstName string) string {
	head := text
	if len(head) > greetingSearchLimit {
		head = head[:greetingSearchLimit]
	}
	m := greetingRe.FindStringSubmatchIndex(head)
	if m == nil {
		return text
	}

	word := text[m[2]:m[3]]
	target := strings.TrimSpace(text[m[4]:m[5]])
	comma := text[m[6]:m[7]]

	var replacement string
	switch {
	case firstName != "":
		if target == firstName {
			return text
		}
		replacement = word + " " + firstName + comma
	case namePlaceholderRe.MatchString(target):
		replacement = "Hi there" + comma
	default:
		// 没有姓名又不是占位符时保留 AI 写的称呼，避免误伤合理的写法。
		return text
	}

	return text[:m[0]] + replacement + text[m[1]:]
}
