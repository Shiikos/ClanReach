package services

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/quotedprintable"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const uploadsDir = "uploads"

// maxInlineImageSize 是发信时单张内嵌图片的上限，和 EML 导入的上限一样。
const maxInlineImageSize = 10 << 20 // 10MB

// imageTypes 是能上传、能内嵌的图片扩展名。
var imageTypes = map[string]string{
	".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png", ".gif": "image/gif", ".webp": "image/webp",
}

// uploadNameRe 只认上传功能生成的文件名：小写 UUID 加固定的扩展名。
// .bin 是 EML 里没认出类型的图片，读出来还要看内容是不是图片。
var uploadNameRe = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}\.(jpg|jpeg|png|gif|webp|bin)$`)

type inlineImage struct {
	cid         string
	filename    string
	contentType string
	data        []byte
}

var uploadImgRe = regexp.MustCompile(`(?i)<img[^>]+src=["'](/uploads/[^"']+)["'][^>]*>`)

// SendResult 记录一次发送的结果，用于日志对账。
type SendResult struct {
	MessageID string
	// SentErr 非空表示邮件已发出，但没能写入邮箱的「已发送」。
	SentErr error
	// CC 是实际抄送了的地址；RejectedCC 是被对方服务器拒收、已去掉的抄送地址。
	CC         []string
	RejectedCC []string
}

func SendHTMLWithInlineImages(m *Mailer, to, subject, htmlBody string) error {
	_, err := m.SendHTMLWithResult(to, subject, htmlBody)
	return err
}

func (m *Mailer) SendHTMLWithInlineImages(to, subject, htmlBody string) error {
	return SendHTMLWithInlineImages(m, to, subject, htmlBody)
}

// SendHTMLWithResult 发送测试信之类发给自己的邮件，并在配置了已发送副本时把原文写回邮箱的「已发送」文件夹。
func (m *Mailer) SendHTMLWithResult(to, subject, htmlBody string) (SendResult, error) {
	return m.counted(SendTest, func() (SendResult, error) { return m.sendHTML(to, subject, htmlBody, "") })
}

// SendReply 回复客户。inReplyTo 是我们发出的原信的 Message-ID（可以为空），
// 带上后对方的邮件客户端会把这封信放进同一个对话。
func (m *Mailer) SendReply(to, subject, htmlBody, inReplyTo string) (SendResult, error) {
	extra := ""
	if id := strings.TrimSpace(inReplyTo); id != "" && !strings.ContainsAny(id, "\r\n") {
		extra = fmt.Sprintf("In-Reply-To: %s\r\nReferences: %s\r\n", id, id)
	}
	return m.counted(SendReply, func() (SendResult, error) { return m.sendHTML(to, subject, htmlBody, extra) })
}

// Envelope 是一封信的收件人：一个 TO、零到多个抄送，以及要接上的那封信的 Message-ID。
type Envelope struct {
	To        string
	CC        []string
	InReplyTo string
	// UnsubscribeURL 非空时加上一键退订的信头，邮箱会在信顶上显示「退订」。
	UnsubscribeURL string
	// Attachments 只有第一封信和手动回信才有，自动跟进不带。
	Attachments []MailAttachment
	// Kind 是哪一种信（SendOutreach 等），空着算开发信，受每天的上限限制。
	Kind string
}

// SendMail 发给 TO 并抄送 CC；带 InReplyTo 时放进同一个对话。今天到上限时不发，返回 ErrDailyLimit。
func (m *Mailer) SendMail(env Envelope, subject, htmlBody string) (SendResult, error) {
	return m.counted(env.Kind, func() (SendResult, error) { return m.sendMail(env, subject, htmlBody) })
}

func (m *Mailer) sendMail(env Envelope, subject, htmlBody string) (SendResult, error) {
	extra := ""
	if id := strings.TrimSpace(env.InReplyTo); id != "" && !strings.ContainsAny(id, "\r\n") {
		extra += fmt.Sprintf("In-Reply-To: %s\r\nReferences: %s\r\n", id, id)
	}
	if u := env.UnsubscribeURL; strings.HasPrefix(u, "https://") && !strings.ContainsAny(u, "\r\n<> ") {
		extra += fmt.Sprintf("List-Unsubscribe: <%s>\r\nList-Unsubscribe-Post: List-Unsubscribe=One-Click\r\n", u)
	}
	cc := cleanCC(env.To, env.CC)
	var rejected []string
	for {
		hdr := extra
		if len(cc) > 0 {
			hdr += fmt.Sprintf("Cc: %s\r\n", strings.Join(cc, ", "))
		}
		res, err := m.sendHTMLTo(env.To, cc, subject, htmlBody, hdr, env.Attachments)
		var rj *RecipientRejectedError
		// 抄送里有一个地址被拒收：去掉它再发，不连累 TO。
		if err != nil && errors.As(err, &rj) && !strings.EqualFold(rj.Address, env.To) {
			drop := strings.ToLower(rj.Address)
			next := cc[:0:0]
			for _, a := range cc {
				if strings.ToLower(a) != drop {
					next = append(next, a)
				}
			}
			if len(next) < len(cc) {
				rejected = append(rejected, rj.Address)
				cc = next
				continue
			}
		}
		res.RejectedCC = rejected
		res.CC = cc
		return res, err
	}
}

// cleanCC 去掉空的、带换行的、和 TO 重复的、彼此重复的抄送地址。
func cleanCC(to string, cc []string) []string {
	seen := map[string]bool{strings.ToLower(strings.TrimSpace(to)): true}
	var out []string
	for _, a := range cc {
		a = strings.TrimSpace(a)
		k := strings.ToLower(a)
		if a == "" || seen[k] || strings.ContainsAny(a, "\r\n,;<>") {
			continue
		}
		seen[k] = true
		out = append(out, a)
	}
	return out
}

func (m *Mailer) sendHTML(to, subject, htmlBody, extraHeaders string) (SendResult, error) {
	return m.sendHTMLTo(to, nil, subject, htmlBody, extraHeaders, nil)
}

func (m *Mailer) sendHTMLTo(to string, cc []string, subject, htmlBody, extraHeaders string, files []MailAttachment) (SendResult, error) {
	var result SendResult
	if m.Host == "" || m.From == "" {
		return result, fmt.Errorf("还没有发信邮箱，请先在「我的邮箱」里填写")
	}

	htmlBody, images := extractInlineImages(htmlBody)
	plain := stripHTML(htmlBody)
	result.MessageID = NewMessageID(m.From)

	var msg []byte
	var err error
	if len(images) == 0 {
		msg, err = buildMIMEMessage(m.From, to, subject, plain, htmlBody, result.MessageID, extraHeaders)
	} else {
		msg, err = buildRelatedMIMEMessage(m.From, to, subject, plain, htmlBody, result.MessageID, extraHeaders, images)
	}
	if err == nil {
		msg, err = attachFiles(msg, files)
	}
	if err != nil {
		return result, err
	}

	if err := m.sendSMTP(m.From, append([]string{to}, cc...), msg); err != nil {
		return result, err
	}

	if m.Sent != nil {
		result.SentErr = m.Sent.Append(msg)
	}
	return result, nil
}

// readUploadedImage 读出 uploads 里直接存放的一张图片，返回内容和类型。
// 正文是用户能随意写的，所以名字必须完全符合上传时的格式（不解码），并用 os.Root 保证出不了 uploads。
func readUploadedImage(name string) ([]byte, string, error) {
	if !uploadNameRe.MatchString(name) {
		return nil, "", errors.New("不是上传的图片")
	}
	root, err := os.OpenRoot(uploadsDir)
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	// 符号链接、目录、管道都不读。
	if fi, err := root.Lstat(name); err != nil {
		return nil, "", err
	} else if !fi.Mode().IsRegular() {
		return nil, "", errors.New("不是普通文件")
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxInlineImageSize+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) > maxInlineImageSize {
		return nil, "", errors.New("图片超过 10MB")
	}
	contentType := imageTypes[filepath.Ext(name)]
	if contentType == "" {
		contentType = http.DetectContentType(data)
		if !strings.HasPrefix(contentType, "image/") {
			return nil, "", errors.New("内容不是图片")
		}
	}
	return data, contentType, nil
}

// extractInlineImages 把正文里上传的图片换成 cid 内嵌图片。读不了的图片连标签一起去掉，不影响发信。
func extractInlineImages(html string) (string, []inlineImage) {
	matches := uploadImgRe.FindAllStringSubmatch(html, -1)
	if len(matches) == 0 {
		return html, nil
	}

	seen := make(map[string]inlineImage)
	bad := make(map[string]bool)
	for _, m := range matches {
		src := m[1]
		if _, ok := seen[src]; ok || bad[src] {
			continue
		}
		name := strings.TrimPrefix(src, "/"+uploadsDir+"/")
		data, contentType, err := readUploadedImage(name)
		if err != nil {
			log.Printf("[Mailer] 正文里的图片 %q 没有附上: %v", src, err)
			bad[src] = true
			continue
		}
		cid := fmt.Sprintf("img-%s", strings.TrimSuffix(name, filepath.Ext(name)))
		seen[src] = inlineImage{
			cid:         cid,
			filename:    name,
			contentType: contentType,
			data:        data,
		}
	}

	var images []inlineImage
	out := uploadImgRe.ReplaceAllStringFunc(html, func(tag string) string {
		if bad[uploadImgRe.FindStringSubmatch(tag)[1]] {
			return ""
		}
		return tag
	})
	for src, img := range seen {
		images = append(images, img)
		out = strings.ReplaceAll(out, src, "cid:"+img.cid)
		out = strings.ReplaceAll(out, `"cid:`+img.cid+`"`, `"cid:`+img.cid+`"`)
	}
	return out, images
}

func buildRelatedMIMEMessage(from, to, subject, plain, html, messageID, extraHeaders string, images []inlineImage) ([]byte, error) {
	var buf bytes.Buffer
	relatedBoundary := "related-clanreach-b1"
	altBoundary := "alt-clanreach-b2"

	writeCommonHeaders(&buf, from, to, subject, messageID, extraHeaders)
	buf.WriteString(fmt.Sprintf("Content-Type: multipart/related; boundary=%q\r\n", relatedBoundary))
	buf.WriteString("\r\n")

	writeRaw := func(contentType string, headers textproto.MIMEHeader, body []byte) {
		buf.WriteString(fmt.Sprintf("--%s\r\n", relatedBoundary))
		buf.WriteString(fmt.Sprintf("Content-Type: %s\r\n", contentType))
		for k, vals := range headers {
			for _, v := range vals {
				buf.WriteString(fmt.Sprintf("%s: %s\r\n", k, v))
			}
		}
		buf.WriteString("\r\n")
		buf.Write(body)
		buf.WriteString("\r\n")
	}

	// multipart/alternative nested part
	var alt bytes.Buffer
	alt.WriteString(fmt.Sprintf("--%s\r\n", altBoundary))
	alt.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	alt.WriteString("Content-Transfer-Encoding: quoted-printable\r\n\r\n")
	var qpPlain bytes.Buffer
	w := quotedprintable.NewWriter(&qpPlain)
	_, _ = w.Write([]byte(plain))
	_ = w.Close()
	alt.Write(qpPlain.Bytes())
	alt.WriteString("\r\n")

	alt.WriteString(fmt.Sprintf("--%s\r\n", altBoundary))
	alt.WriteString("Content-Type: text/html; charset=UTF-8\r\n")
	alt.WriteString("Content-Transfer-Encoding: quoted-printable\r\n\r\n")
	var qpHTML bytes.Buffer
	w = quotedprintable.NewWriter(&qpHTML)
	_, _ = w.Write([]byte(html))
	_ = w.Close()
	alt.Write(qpHTML.Bytes())
	alt.WriteString("\r\n")
	alt.WriteString(fmt.Sprintf("--%s--\r\n", altBoundary))

	writeRaw(
		fmt.Sprintf("multipart/alternative; boundary=%q", altBoundary),
		textproto.MIMEHeader{},
		alt.Bytes(),
	)

	for _, img := range images {
		buf.WriteString(fmt.Sprintf("--%s\r\n", relatedBoundary))
		buf.WriteString(fmt.Sprintf("Content-Type: %s\r\n", img.contentType))
		buf.WriteString("Content-Transfer-Encoding: base64\r\n")
		buf.WriteString(fmt.Sprintf("Content-ID: <%s>\r\n", img.cid))
		buf.WriteString("Content-Disposition: inline\r\n\r\n")
		enc := base64.StdEncoding.EncodeToString(img.data)
		for i := 0; i < len(enc); i += 76 {
			end := i + 76
			if end > len(enc) {
				end = len(enc)
			}
			buf.WriteString(enc[i:end] + "\r\n")
		}
	}

	buf.WriteString(fmt.Sprintf("--%s--\r\n", relatedBoundary))
	return buf.Bytes(), nil
}

func SaveUploadedImage(r io.Reader, filename string) (string, string, error) {
	ext := strings.ToLower(filepath.Ext(filename))
	if imageTypes[ext] == "" {
		return "", "", errors.New("仅支持 jpg、png、gif、webp 格式")
	}
	if err := os.MkdirAll(uploadsDir, 0755); err != nil {
		return "", "", err
	}
	id := NewTrackingToken()
	saveName := id + ext
	path := filepath.Join(uploadsDir, saveName)

	f, err := os.Create(path)
	if err != nil {
		return "", "", err
	}
	defer f.Close()

	if _, err := io.Copy(f, r); err != nil {
		return "", "", err
	}
	return "/uploads/" + saveName, id, nil
}

func SaveUploadBytes(data []byte, ext string) (string, error) {
	if err := os.MkdirAll(uploadsDir, 0755); err != nil {
		return "", err
	}
	id := NewTrackingToken()
	saveName := id + ext
	path := filepath.Join(uploadsDir, saveName)
	return path, os.WriteFile(path, data, 0644)
}
