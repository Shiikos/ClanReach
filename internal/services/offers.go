package services

import (
	"html"
	"regexp"
	"strings"
)

// 报价诱饵库：几句常用的开场条件（样品、低起订量……），写信时一键插入，
// 系统按收件人统计每条诱饵带来的回复率。

type Offer struct {
	Name string // 简短名字，也是统计用的键
	Text string // 插进信里的整句
}

// DefaultOfferLibrary 是没设置时的默认诱饵库，每行「名字：整句」。
const DefaultOfferLibrary = `样品：Happy to send a few samples first, on us, so you can check the quality before ordering.
低起订量：Our minimum order is low, so you can start with a small test order.
一件代发：We can also dropship single pieces straight to your customers.`

// ParseOffers 解析诱饵库文本，每行一条，「名字：整句」或「名字: 整句」。
func ParseOffers(text string) []Offer {
	var out []Offer
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		i := strings.IndexAny(line, "：:")
		if i <= 0 {
			continue
		}
		name := strings.TrimSpace(line[:i])
		_, size := firstRuneAt(line, i)
		body := strings.TrimSpace(line[i+size:])
		if name == "" || body == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, Offer{Name: name, Text: body})
	}
	return out
}

func firstRuneAt(s string, i int) (rune, int) {
	for _, r := range s[i:] {
		return r, len(string(r))
	}
	return 0, 0
}

var reTags = regexp.MustCompile(`<[^>]+>`)
var reSpaces = regexp.MustCompile(`\s+`)

func normalizeForMatch(s string) string {
	s = html.UnescapeString(reTags.ReplaceAllString(s, " "))
	s = strings.ReplaceAll(s, "\u00a0", " ")
	return strings.ToLower(reSpaces.ReplaceAllString(s, " "))
}

// DetectOffer 返回邮件正文里用到的诱饵名字（用到多条时用最先出现的一条）。没用到返回空。
func DetectOffer(htmlBody string, offers []Offer) string {
	body := normalizeForMatch(htmlBody)
	best, bestAt := "", -1
	for _, o := range offers {
		at := strings.Index(body, normalizeForMatch(o.Text))
		if at >= 0 && (bestAt < 0 || at < bestAt) {
			best, bestAt = o.Name, at
		}
	}
	return best
}
