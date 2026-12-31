package services

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"regexp"
	"strings"
	"time"
)

type Mailer struct {
	Host     string
	Port     int
	User     string
	Password string
	From     string
	Security string // starttls | ssl | none
	AuthType string // auto | login | plain
	// Sent 非空时，发送成功的邮件会被写回邮箱的「已发送」文件夹。
	Sent *SentAppender
	// Counter 非空时每封信都计数，开发信受每天的上限限制，见 send_limit.go。
	Counter SendCounter
}

func NewMailer(host string, port int, user, pass, from, security, authType string) *Mailer {
	return &Mailer{
		Host:     host,
		Port:     port,
		User:     user,
		Password: pass,
		From:     from,
		Security: security,
		AuthType: authType,
	}
}

func (m *Mailer) SendHTML(to, subject, htmlBody string) error {
	return m.SendHTMLWithInlineImages(to, subject, htmlBody)
}

// NewMessageID 生成 RFC 5322 的 Message-ID，域名取发件地址的域。
func NewMessageID(from string) string {
	domain := "localhost"
	if i := strings.LastIndex(from, "@"); i >= 0 {
		if d := strings.Trim(from[i+1:], "<> \t"); d != "" {
			domain = d
		}
	}
	return fmt.Sprintf("<%s@%s>", NewTrackingToken(), domain)
}

func writeCommonHeaders(buf *bytes.Buffer, from, to, subject, messageID, extraHeaders string) {
	buf.WriteString(fmt.Sprintf("From: %s\r\n", from))
	buf.WriteString(fmt.Sprintf("To: %s\r\n", to))
	buf.WriteString(fmt.Sprintf("Subject: %s\r\n", mime.QEncoding.Encode("utf-8", subject)))
	buf.WriteString(fmt.Sprintf("Date: %s\r\n", time.Now().Format(time.RFC1123Z)))
	buf.WriteString(fmt.Sprintf("Message-ID: %s\r\n", messageID))
	buf.WriteString(extraHeaders)
	buf.WriteString("MIME-Version: 1.0\r\n")
}

func buildMIMEMessage(from, to, subject, plain, html, messageID, extraHeaders string) ([]byte, error) {
	var buf bytes.Buffer
	boundary := "boundary-clanreach-7f3a9b2c"

	writeCommonHeaders(&buf, from, to, subject, messageID, extraHeaders)
	buf.WriteString(fmt.Sprintf("Content-Type: multipart/alternative; boundary=%q\r\n", boundary))
	buf.WriteString("\r\n")

	writePart := func(contentType, body string) {
		buf.WriteString(fmt.Sprintf("--%s\r\n", boundary))
		buf.WriteString(fmt.Sprintf("Content-Type: %s; charset=UTF-8\r\n", contentType))
		buf.WriteString("Content-Transfer-Encoding: quoted-printable\r\n\r\n")
		var qp bytes.Buffer
		w := quotedprintable.NewWriter(&qp)
		_, _ = w.Write([]byte(body))
		_ = w.Close()
		buf.Write(qp.Bytes())
		buf.WriteString("\r\n")
	}

	writePart("text/plain", plain)
	writePart("text/html", html)

	buf.WriteString(fmt.Sprintf("--%s--\r\n", boundary))
	return buf.Bytes(), nil
}

var htmlTagRe = regexp.MustCompile(`<[^>]*>`)

func stripHTML(html string) string {
	text := htmlTagRe.ReplaceAllString(html, "")
	text = strings.ReplaceAll(text, "&nbsp;", " ")
	text = strings.ReplaceAll(text, "&amp;", "&")
	text = strings.ReplaceAll(text, "&lt;", "<")
	text = strings.ReplaceAll(text, "&gt;", ">")
	lines := strings.Split(text, "\n")
	var cleaned []string
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" {
			cleaned = append(cleaned, line)
		}
	}
	if len(cleaned) == 0 {
		return "请使用 HTML 邮件客户端查看此邮件。"
	}
	return strings.Join(cleaned, "\n")
}

// EncodeSubject for non-ASCII subjects (helper if needed).
func EncodeSubject(s string) string {
	return "=?UTF-8?B?" + base64.StdEncoding.EncodeToString([]byte(s)) + "?="
}
