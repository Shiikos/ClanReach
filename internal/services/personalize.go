package services

import (
	"regexp"
	"strings"

	"clanreach/internal/models"
)

// RecipientProfile 是写信时可以换进信里的客户资料。
type RecipientProfile struct {
	Email   string
	Name    string // 对方名字（原样）
	Store   string
	Country string
	City    string
	Website string
}

// 写信页的占位符。英文写法也认，方便直接贴英文模板。
var (
	fieldNameRe    = regexp.MustCompile(`(?i)\{\s*(?:名字|first[\s_-]*name)\s*\}`)
	fieldStoreRe   = regexp.MustCompile(`(?i)\{\s*(?:店名|store[\s_-]*name|company)\s*\}`)
	fieldCountryRe = regexp.MustCompile(`(?i)\{\s*(?:国家|country)\s*\}`)
	fieldIntroRe   = regexp.MustCompile(`(?i)\{\s*(?:个性化开头|opener|personal[\s_-]*intro)\s*\}`)
	emptyParaRe    = regexp.MustCompile(`<p>\s*(?:<br\s*/?>)?\s*</p>\s*`)
)

// HasIntroField 判断正文里有没有「个性化开头」占位符。
func HasIntroField(body string) bool { return fieldIntroRe.MatchString(body) }

// MergeFields 把 {名字} {店名} {国家} {个性化开头} 换成这位收件人的资料。
// 没有名字时称呼用 "there"（Hi there,）；intro 为空时去掉占位符所在的空段落。
func MergeFields(body string, p RecipientProfile, intro string) string {
	first := FirstName(p.Name)
	if first == "" {
		first = "there"
	}
	body = fieldNameRe.ReplaceAllLiteralString(body, first)
	store := strings.TrimSpace(p.Store)
	if store == "" || store == "未命名店铺" {
		store = "your store"
	}
	body = fieldStoreRe.ReplaceAllLiteralString(body, store)
	body = fieldCountryRe.ReplaceAllLiteralString(body, strings.TrimSpace(p.Country))
	body = fieldIntroRe.ReplaceAllLiteralString(body, strings.TrimSpace(intro))
	if strings.TrimSpace(intro) == "" {
		body = emptyParaRe.ReplaceAllString(body, "")
	}
	return body
}

// SendHooks 让发送流程拿到客户资料、AI 开头、签名和退订链接。由 handlers 在启动时接上。
type SendHooks struct {
	Profile func(email string) RecipientProfile
	Intro   func(p RecipientProfile) string
	Footer  func(r models.Recipient) string
	// Unsubscribe 返回信头里的一键退订链接，不用带时返回空。r.Email 要是实际的 TO。
	Unsubscribe func(r models.Recipient) string
	// MaySend 在每封信发出前检查这一轮还能不能发。
	MaySend func(campaignID int64) error
}

var Hooks SendHooks

func unsubscribeURL(r models.Recipient) string {
	if Hooks.Unsubscribe == nil {
		return ""
	}
	return Hooks.Unsubscribe(r)
}

// PersonalizeForSend 发送前对一封信做最后处理：换占位符、加签名和退订链接。
func PersonalizeForSend(body string, r models.Recipient) string {
	p := RecipientProfile{Email: r.Email, Name: r.Name, Website: r.Website}
	if Hooks.Profile != nil {
		prof := Hooks.Profile(r.Email)
		prof.Email = r.Email
		if strings.TrimSpace(prof.Name) == "" {
			prof.Name = r.Name
		}
		if prof.Website == "" {
			prof.Website = r.Website
		}
		p = prof
	}
	intro := ""
	if HasIntroField(body) && Hooks.Intro != nil {
		intro = Hooks.Intro(p)
	}
	body = MergeFields(body, p, intro)
	if Hooks.Footer != nil {
		if f := Hooks.Footer(r); f != "" {
			body = appendBeforeBodyEnd(body, f)
		}
	}
	return body
}

func appendBeforeBodyEnd(body, extra string) string {
	lower := strings.ToLower(body)
	if i := strings.LastIndex(lower, "</body>"); i >= 0 {
		return body[:i] + extra + body[i:]
	}
	return body + extra
}

var freeMailDomains = map[string]bool{
	"gmail.com": true, "googlemail.com": true, "yahoo.com": true, "hotmail.com": true, "outlook.com": true, "live.com": true, "icloud.com": true, "me.com": true,
	"aol.com": true, "gmx.de": true, "gmx.net": true, "web.de": true, "qq.com": true, "163.com": true, "126.com": true, "msn.com": true, "proton.me": true, "protonmail.com": true,
	"libero.it": true, "orange.fr": true, "wanadoo.fr": true, "free.fr": true, "t-online.de": true, "bigpond.com": true, "comcast.net": true, "att.net": true, "verizon.net": true,
}

// GuessWebsiteFromEmail 用企业邮箱的域名猜店铺网站；免费邮箱返回空。
func GuessWebsiteFromEmail(email string) string {
	at := strings.LastIndexByte(email, '@')
	if at < 0 {
		return ""
	}
	d := strings.ToLower(strings.TrimSpace(email[at+1:]))
	if d == "" || freeMailDomains[d] {
		return ""
	}
	return d
}

// IsFreeMailDomain 是 gmail、outlook 这类个人邮箱域名。
func IsFreeMailDomain(d string) bool { return freeMailDomains[strings.ToLower(strings.TrimSpace(d))] }
