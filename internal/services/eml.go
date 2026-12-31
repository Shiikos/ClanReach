package services

import (
	"fmt"
	"html"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/jhillyerd/enmime"
)

type EMLParseResult struct {
	HTML string `json:"html"`
}

var cidRefRe = regexp.MustCompile(`(?i)cid:([^"'\s>]+)`)

func ParseEML(path string) (*EMLParseResult, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("打开 EML 失败: %w", err)
	}
	defer f.Close()

	env, err := enmime.ReadEnvelope(f)
	if err != nil {
		return nil, fmt.Errorf("解析 EML 失败: %w", err)
	}

	body := env.HTML
	if strings.TrimSpace(body) == "" {
		text := strings.TrimSpace(env.Text)
		if text == "" {
			return nil, fmt.Errorf("EML 中没有可用的正文内容")
		}
		paras := strings.Split(text, "\n")
		var b strings.Builder
		for _, p := range paras {
			p = strings.TrimSpace(p)
			if p != "" {
				b.WriteString("<p>" + html.EscapeString(p) + "</p>")
			}
		}
		body = b.String()
	}

	cidMap := make(map[string]string)
	for _, part := range append(env.Inlines, env.Attachments...) {
		if part.ContentID == "" {
			continue
		}
		cid := strings.Trim(part.ContentID, "<>")
		ext := extFromContentType(part.ContentType)
		if ext == ".bin" {
			// 有的邮件把图片类型写成 octet-stream，按内容再认一次。
			ext = extFromContentType(http.DetectContentType(part.Content))
		}
		savePath, err := SaveUploadBytes(part.Content, ext)
		if err != nil {
			continue
		}
		cidMap[cid] = "/uploads/" + filepath.Base(savePath)
	}

	body = cidRefRe.ReplaceAllStringFunc(body, func(match string) string {
		parts := cidRefRe.FindStringSubmatch(match)
		if len(parts) < 2 {
			return match
		}
		if url, ok := cidMap[parts[1]]; ok {
			return url
		}
		return match
	})

	body = stripOuterHTML(body)
	return &EMLParseResult{HTML: body}, nil
}

func extFromContentType(ct string) string {
	ct = strings.ToLower(ct)
	switch {
	case strings.Contains(ct, "jpeg"), strings.Contains(ct, "jpg"):
		return ".jpg"
	case strings.Contains(ct, "png"):
		return ".png"
	case strings.Contains(ct, "gif"):
		return ".gif"
	case strings.Contains(ct, "webp"):
		return ".webp"
	default:
		return ".bin"
	}
}

func stripOuterHTML(body string) string {
	lower := strings.ToLower(body)
	if strings.Contains(lower, "<body") {
		re := regexp.MustCompile(`(?is)<body[^>]*>(.*)</body>`)
		if m := re.FindStringSubmatch(body); len(m) > 1 {
			return strings.TrimSpace(m[1])
		}
	}
	return strings.TrimSpace(body)
}
