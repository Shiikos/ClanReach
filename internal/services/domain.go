package services

import "strings"

// NormalizeDomain extracts a canonical host from a website URL or bare domain.
func NormalizeDomain(website string) string {
	website = strings.TrimSpace(website)
	if website == "" {
		return ""
	}
	u, err := normalizeURL(website)
	if err != nil {
		return ""
	}
	host := strings.TrimPrefix(strings.TrimPrefix(u, "https://"), "http://")
	if i := strings.Index(host, "/"); i >= 0 {
		host = host[:i]
	}
	host = strings.TrimPrefix(strings.ToLower(host), "www.")
	return host
}

// sharedPlatformHosts 是很多店共用的平台：店铺网址写的是这些平台上的主页时，域名不代表这家店。
// 连同子域名（m.facebook.com、sites.google.com）都算。
var sharedPlatformHosts = map[string]struct{}{
	"facebook.com": {}, "fb.com": {}, "fb.me": {}, "fb.watch": {}, "messenger.com": {},
	"instagram.com": {}, "instagr.am": {}, "threads.net": {}, "threads.com": {},
	"twitter.com": {}, "x.com": {}, "t.co": {}, "tiktok.com": {}, "snapchat.com": {},
	"youtube.com": {}, "youtu.be": {}, "pinterest.com": {}, "pin.it": {}, "linkedin.com": {}, "lnkd.in": {},
	"whatsapp.com": {}, "wa.me": {}, "t.me": {}, "weibo.com": {},
	"linktr.ee": {}, "linkin.bio": {}, "beacons.ai": {}, "bio.link": {}, "lnk.bio": {}, "campsite.bio": {}, "taplink.cc": {}, "bit.ly": {}, "tinyurl.com": {},
	"google.com": {}, "goo.gl": {}, "g.page": {}, "g.co": {}, "bing.com": {}, "apple.com": {}, "mapquest.com": {},
	"yelp.com": {}, "yellowpages.com": {}, "bbb.org": {}, "tripadvisor.com": {}, "foursquare.com": {}, "nextdoor.com": {}, "wikipedia.org": {},
	"amazon.com": {}, "ebay.com": {}, "etsy.com": {}, "faire.com": {},
}

// siteBuilderHosts 是建站平台：平台自己的域名不代表某家店，但 某店.myshopify.com 这样的子域名是一家店自己的。
var siteBuilderHosts = map[string]struct{}{
	"myshopify.com": {}, "wixsite.com": {}, "square.site": {}, "weebly.com": {}, "wordpress.com": {},
	"blogspot.com": {}, "godaddysites.com": {}, "business.site": {}, "squarespace.com": {}, "jewelershowcase.com": {},
}

// IsSharedPlatformHost 为 true 表示这个域名是社交、地图、短链、商城一类的公共平台，不能当店铺官网域名。
func IsSharedPlatformHost(host string) bool {
	host = strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(host)), "www."), ".")
	if i := strings.IndexByte(host, ':'); i >= 0 {
		host = host[:i]
	}
	if _, ok := siteBuilderHosts[host]; ok {
		return true
	}
	for host != "" {
		if _, ok := sharedPlatformHosts[host]; ok {
			return true
		}
		i := strings.IndexByte(host, '.')
		if i < 0 {
			return false
		}
		host = host[i+1:]
	}
	return false
}

// StoreDomain 是能代表一家店的官网域名；网址是 Facebook、Instagram 这类公共平台时返回空串。
// 认店、归店、查重一律用它，不要直接用 NormalizeDomain。
func StoreDomain(website string) string {
	d := NormalizeDomain(website)
	if IsSharedPlatformHost(d) {
		return ""
	}
	return d
}

var freeEmailDomains = map[string]struct{}{
	"gmail.com": {}, "googlemail.com": {}, "yahoo.com": {}, "yahoo.co.uk": {},
	"hotmail.com": {}, "outlook.com": {}, "live.com": {}, "msn.com": {},
	"icloud.com": {}, "me.com": {}, "mac.com": {}, "aol.com": {},
	"protonmail.com": {}, "proton.me": {}, "mail.com": {}, "gmx.com": {},
	"gmx.de": {}, "yandex.com": {}, "yandex.ru": {}, "qq.com": {},
	"163.com": {}, "126.com": {}, "sina.com": {}, "foxmail.com": {},
	"ymail.com": {}, "rocketmail.com": {}, "pm.me": {}, "zoho.com": {}, "hotmail.co.uk": {},
	// 宽带公司送的邮箱，域名是宽带公司的，不是店铺的。
	"comcast.net": {}, "att.net": {}, "sbcglobal.net": {}, "bellsouth.net": {}, "verizon.net": {}, "cox.net": {}, "charter.net": {},
	"earthlink.net": {}, "optonline.net": {}, "optimum.net": {}, "frontier.com": {}, "frontiernet.net": {}, "windstream.net": {}, "centurylink.net": {},
	"centurytel.net": {}, "embarqmail.com": {}, "roadrunner.com": {}, "rr.com": {}, "suddenlink.net": {}, "netzero.net": {}, "juno.com": {},
	"swbell.net": {}, "pacbell.net": {}, "ameritech.net": {}, "tds.net": {}, "mindspring.com": {}, "cableone.net": {}, "sparklight.net": {},
}

// IsFreeEmailDomain returns true for common personal email providers.
func IsFreeEmailDomain(domain string) bool {
	domain = strings.ToLower(strings.TrimSpace(domain))
	_, ok := freeEmailDomains[domain]
	return ok
}

// EmailDomain returns the domain part of an email, or empty if invalid.
func EmailDomain(email string) string {
	email = strings.TrimSpace(strings.ToLower(email))
	at := strings.LastIndex(email, "@")
	if at < 0 || at == len(email)-1 {
		return ""
	}
	return email[at+1:]
}
