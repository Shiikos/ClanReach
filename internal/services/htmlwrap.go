package services

import (
	"strings"
)

func WrapEmailHTML(body string) string {
	body = strings.TrimSpace(body)
	lower := strings.ToLower(body)
	if strings.Contains(lower, "<html") {
		return body
	}
	return "<!DOCTYPE html><html><head><meta charset=\"UTF-8\"></head><body>" + body + "</body></html>"
}

// ExtractBodyHTML 取出 <body> 里的内容，给编辑器用。
func ExtractBodyHTML(doc string) string {
	lower := strings.ToLower(doc)
	i := strings.Index(lower, "<body")
	if i < 0 {
		return doc
	}
	j := strings.Index(lower[i:], ">")
	if j < 0 {
		return doc
	}
	start := i + j + 1
	end := strings.LastIndex(lower, "</body>")
	if end < start {
		end = len(doc)
	}
	return strings.TrimSpace(doc[start:end])
}
