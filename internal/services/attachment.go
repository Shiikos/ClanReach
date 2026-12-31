package services

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net/url"
	"strings"
	"time"

	"clanreach/internal/attach"
)

// MailAttachment 是要随信发出的一个附件。
type MailAttachment struct {
	Name string
	Data []byte
}

// AttachmentError 表示附件不见了或读不出来：这封信不能不带附件就发出去。
type AttachmentError struct {
	Name string
	Err  error
}

func (e *AttachmentError) Error() string {
	return fmt.Sprintf("附件「%s」不见了或读不出来，这封没有发。请到「改这一轮」里去掉它或重新添加，再重试", e.Name)
}

func (e *AttachmentError) Unwrap() error { return e.Err }

// campaignAttachments 取这一轮要带的附件，每批开始时读一次。
func campaignAttachments(store any, campaignID int64) ([]MailAttachment, error) {
	s, ok := store.(interface {
		CampaignAttachments(int64) ([]MailAttachment, error)
	})
	if !ok {
		return nil, nil
	}
	return s.CampaignAttachments(campaignID)
}

func isAttachmentError(err error) bool {
	var e *AttachmentError
	return errors.As(err, &e)
}

// attachFiles 把写好的信包进 multipart/mixed，后面接上附件。没有附件时原样返回。
func attachFiles(msg []byte, files []MailAttachment) ([]byte, error) {
	if len(files) == 0 {
		return msg, nil
	}
	const mark = "MIME-Version: 1.0\r\n"
	i := bytes.Index(msg, []byte(mark))
	if i < 0 {
		return nil, errors.New("信的格式不对，加不了附件")
	}
	i += len(mark)
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	boundary := "mixed-" + hex.EncodeToString(b)

	size := len(msg) + 1024
	for _, f := range files {
		size += len(f.Data)*139/100 + 2048
	}
	var buf bytes.Buffer
	buf.Grow(size)
	buf.Write(msg[:i])
	fmt.Fprintf(&buf, "Content-Type: multipart/mixed; boundary=%q\r\n\r\n--%s\r\n", boundary, boundary)
	buf.Write(msg[i:])
	for _, f := range files {
		name := attach.CleanName(f.Name)
		fmt.Fprintf(&buf, "\r\n--%s\r\n", boundary)
		fmt.Fprintf(&buf, "Content-Type: %s;\r\n name=%s\r\n", attach.ContentType(name), headerName(name))
		buf.WriteString("Content-Transfer-Encoding: base64\r\n")
		if plainASCII(name) {
			fmt.Fprintf(&buf, "Content-Disposition: attachment;\r\n filename=%q\r\n\r\n", name)
		} else { // RFC 2231：各家邮箱都认，中文不乱码
			fmt.Fprintf(&buf, "Content-Disposition: attachment;\r\n filename*=UTF-8''%s\r\n\r\n", strings.ReplaceAll(url.QueryEscape(name), "+", "%20"))
		}
		const line = 57 // 57 字节正好编码成 76 个字符
		out := make([]byte, 78)
		for d := f.Data; len(d) > 0; {
			n := min(line, len(d))
			m := base64.StdEncoding.EncodedLen(n)
			base64.StdEncoding.Encode(out, d[:n])
			copy(out[m:], "\r\n")
			buf.Write(out[:m+2])
			d = d[n:]
		}
	}
	fmt.Fprintf(&buf, "--%s--\r\n", boundary)
	return buf.Bytes(), nil
}

func plainASCII(s string) bool {
	for i := range len(s) {
		if s[i] < 0x20 || s[i] > 0x7e || s[i] == '"' || s[i] == '\\' {
			return false
		}
	}
	return true
}

// headerName 是 Content-Type 里的 name，给不认 RFC 2231 的老邮箱看。
func headerName(name string) string {
	if plainASCII(name) {
		return `"` + name + `"`
	}
	words := strings.ReplaceAll(mime.BEncoding.Encode("utf-8", name), "\r\n", "")
	return `"` + strings.ReplaceAll(words, "?= =?", "?=\r\n =?") + `"`
}

// transferTime 是传 n 字节的大信多给的时间，按每秒 64 KB 算。
func transferTime(n int) time.Duration {
	if n < 1<<20 {
		return 0
	}
	return time.Duration(n/(64<<10)) * time.Second
}
