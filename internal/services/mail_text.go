package services

import (
	"html"
	"regexp"
	"strings"
)

var (
	reMailDrop  = regexp.MustCompile(`(?is)<!--.*?-->|<(style|script|head|title)\b.*?</(?:style|script|head|title)\s*>`)
	reMailBreak = regexp.MustCompile(`(?i)<br\s*/?>|</(?:p|div|tr|li|h[1-6]|blockquote|table)\s*>`)
	reMailPara  = regexp.MustCompile(`(?i)</p\s*>\n`)
	reMailBlank = regexp.MustCompile(`\n{3,}`)
)

// MailText 把一封 HTML 信变成好读的纯文本，保留分段。链接和图片只留文字。结果还要按纯文本转义后才能放进页面或信里。
func MailText(s string) string {
	s = reMailDrop.ReplaceAllString(s, "")
	s = strings.Join(strings.Fields(s), " ")
	s = reMailBreak.ReplaceAllString(s, "$0\n")
	s = reMailPara.ReplaceAllString(s, "\n\n")
	s = html.UnescapeString(htmlTagRe.ReplaceAllString(s, ""))
	lines := strings.Split(strings.ReplaceAll(s, "\u00a0", " "), "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	return strings.TrimSpace(reMailBlank.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
}
