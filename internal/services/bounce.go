package services

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"regexp"
	"strings"
	"unicode"
)

// 认出邮件服务器事后寄回来的退信通知。
// 有标准格式（multipart/report 里的 message/delivery-status）就按它读；没有的按常见写法从正文里找。
// 退信通知谁都能伪造，这里只管读，是不是我们真的发过的信由 ReplyPoller 核对。

const (
	BounceUnknown   = "unknown"   // 看不出是不是永久失败，不改状态
	BounceTemporary = "temporary" // 4.x.x、延迟投递
	BouncePermanent = "permanent" // 5.x.x
)

// BounceFailure 是退信里说的一个收件地址。
type BounceFailure struct {
	Addresses []string // 同一个人的几种写法（最终地址、原地址），小写
	Kind      string
	Reason    string
	Weak      bool // 正文里同时提到好几个地址，分不清说的是谁
}

// BounceNotice 是一封退信通知。
type BounceNotice struct {
	MessageIDs []string // 可能是原信的 Message-ID
	Failures   []BounceFailure
}

var bounceSenders = map[string]bool{"mailer-daemon": true, "postmaster": true, "mail-daemon": true, "mailerdaemon": true, "mdaemon": true}

func isBounceSender(from string) bool {
	local, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(from)), "@")
	return bounceSenders[local] || strings.HasPrefix(local, "microsoftexchange")
}

// looksLikeBounce 只看信封和几个信头，决定要不要把信取下来当退信读。
func looksLikeBounce(m IncomingMail) bool {
	if isBounceSender(m.From) {
		return true
	}
	ct := strings.ToLower(m.ContentType)
	return strings.HasPrefix(strings.TrimSpace(ct), "multipart/report") && strings.Contains(ct, "delivery-status")
}

var (
	msgIDRe      = regexp.MustCompile(`<[^<>\s]{3,250}>`)
	quotedIDRe   = regexp.MustCompile(`(?im)^[ \t>]*Message-ID:[ \t]*\r?\n?[ \t]*(<[^<>\s]{3,250}>)`)
	mailAddrRe   = regexp.MustCompile(`[A-Za-z0-9.!#$%&'*+/=?^_{|}~-]+@[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?(?:\.[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?)+`)
	enhancedRe   = regexp.MustCompile(`[0-9.]*[0-9]`)
	enhancedOne  = regexp.MustCompile(`^([245])\.\d{1,3}\.\d{1,3}$`)
	smtpCodeRe   = regexp.MustCompile(`(?:^|[^0-9.])(421|450|451|452|454|471|501|511|521|541|550|551|552|553|554|556)(?:[^0-9.]|$)`)
	originalMark = regexp.MustCompile(`(?i)^[ \t>]*(?:-{2,}.*(?:original|copy|below|returned|原).*|.*original message headers.*|.*original message follows.*|received:\s.*|return-path:\s.*|message-id:\s.*|.*原(?:始)?邮件.*)$`)

	// 明说还在重试的，不管里面有没有 5xx 都不算退信。
	retryPhrases = []string{"delivery delayed", "has been delayed", "message delayed", "will be retried", "will retry", "keep trying", "still trying",
		"not need to resend", "no need to resend", "延迟", "继续尝试", "稍后重试"}
	temporaryPhrases = []string{"delayed", "delivery incomplete", "temporary problem", "temporarily", "暂时"}
	permanentPhrases = []string{"user unknown", "unknown user", "no such user", "does not exist", "doesn't exist", "address not found", "address rejected",
		"mailbox unavailable", "invalid recipient", "recipient not found", "permanent error", "permanent fatal", "permanently", "user not found",
		"地址不存在", "用户不存在", "账号不存在", "收件人不存在", "邮箱不存在", "永久"}
)

const maxBounceIDs = 50

// normalizeMessageIDs 从信头里取出 Message-ID，小写、带尖括号、去重。
func normalizeMessageIDs(headers ...string) []string {
	var out []string
	seen := map[string]bool{}
	for _, h := range headers {
		for _, id := range msgIDRe.FindAllString(h, -1) {
			id = strings.ToLower(id)
			if !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	return out
}

// ParseBounce 读一封信；不是退信通知时 ok 为 false。
func ParseBounce(raw []byte) (n BounceNotice, ok bool) {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return n, false
	}
	body, _ := io.ReadAll(msg.Body)
	p := &bounceParts{}
	p.walk(msg.Header.Get("Content-Type"), msg.Header.Get("Content-Transfer-Encoding"), body, 0)
	text := mailText(raw)

	ids := p.ids
	for _, s := range []string{string(body), text} {
		for _, m := range quotedIDRe.FindAllStringSubmatch(s, maxBounceIDs) {
			ids = append(ids, m[1])
		}
	}
	ids = append(ids, msg.Header.Get("In-Reply-To"), msg.Header.Get("References"))
	n.MessageIDs = normalizeMessageIDs(ids...)
	if len(n.MessageIDs) > maxBounceIDs {
		n.MessageIDs = n.MessageIDs[:maxBounceIDs]
	}

	for _, s := range p.status {
		n.Failures = append(n.Failures, parseDeliveryStatus(s)...)
	}
	if len(p.status) > 0 && len(n.Failures) > 0 {
		return n, true
	}
	if p.receipt {
		return n, false // 已读回执，不是退信
	}
	n.Failures = parseBounceText(text, msg.Header["X-Failed-Recipients"])
	return n, len(n.Failures) > 0
}

type bounceParts struct {
	status  []string // message/delivery-status 的内容
	ids     []string // 附带的原信的 Message-ID
	receipt bool
	n       int
}

func (p *bounceParts) walk(contentType, encoding string, body []byte, depth int) {
	if p.n++; depth > 5 || p.n > 50 {
		return
	}
	mt, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return
	}
	switch {
	case strings.HasPrefix(mt, "multipart/") && params["boundary"] != "":
		if strings.EqualFold(params["report-type"], "disposition-notification") {
			p.receipt = true
		}
		r := multipart.NewReader(bytes.NewReader(body), params["boundary"])
		for {
			part, err := r.NextRawPart()
			if err != nil {
				return
			}
			// 只取了前几 MB 时最后一段不完整，读到多少算多少。
			b, _ := io.ReadAll(part)
			p.walk(part.Header.Get("Content-Type"), part.Header.Get("Content-Transfer-Encoding"), b, depth+1)
		}
	case mt == "message/delivery-status" || mt == "message/global-delivery-status":
		p.status = append(p.status, string(decodeTransfer(encoding, body)))
	case mt == "message/rfc822" || mt == "message/global" || mt == "text/rfc822-headers" || mt == "message/rfc822-headers" || mt == "message/global-headers":
		head := decodeTransfer(encoding, body)
		if i := bytes.Index(head, []byte("\n\n")); i >= 0 {
			head = head[:i]
		}
		if i := bytes.Index(head, []byte("\r\n\r\n")); i >= 0 {
			head = head[:i]
		}
		if m := quotedIDRe.FindSubmatch(head); m != nil {
			p.ids = append(p.ids, string(m[1]))
		}
	}
}

func decodeTransfer(encoding string, body []byte) []byte {
	var r io.Reader
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "base64":
		r = base64.NewDecoder(base64.StdEncoding, bytes.NewReader(body))
	case "quoted-printable":
		r = quotedprintable.NewReader(bytes.NewReader(body))
	default:
		return body
	}
	out, _ := io.ReadAll(r)
	return out
}

// parseDeliveryStatus 读 RFC 3464：第一段是整封信的，后面每段一个收件地址。
func parseDeliveryStatus(s string) []BounceFailure {
	var out []BounceFailure
	group := map[string]string{}
	last := ""
	flush := func() {
		if f, ok := statusFailure(group); ok && len(out) < 100 {
			out = append(out, f)
		}
		group, last = map[string]string{}, ""
	}
	sc := bufio.NewScanner(strings.NewReader(s))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		l := strings.TrimRight(sc.Text(), "\r")
		if strings.TrimSpace(l) == "" {
			flush()
			continue
		}
		if (l[0] == ' ' || l[0] == '\t') && last != "" {
			group[last] += " " + strings.TrimSpace(l)
			continue
		}
		if k, v, ok := strings.Cut(l, ":"); ok {
			last = strings.ToLower(strings.TrimSpace(k))
			group[last] = strings.TrimSpace(v)
		}
	}
	flush()
	return out
}

func statusFailure(g map[string]string) (BounceFailure, bool) {
	var f BounceFailure
	for _, k := range []string{"original-recipient", "final-recipient"} {
		if a := strings.ToLower(mailAddrRe.FindString(g[k])); a != "" && (len(f.Addresses) == 0 || f.Addresses[0] != a) {
			f.Addresses = append(f.Addresses, a)
		}
	}
	action := strings.ToLower(g["action"])
	if i := strings.IndexAny(action, " ;("); i > 0 {
		action = action[:i]
	}
	if len(f.Addresses) == 0 && action == "" {
		return f, false // 整封信的那一段
	}
	diag := g["diagnostic-code"]
	f.Reason = bounceReason(g["status"], diag)
	switch action {
	case "delivered", "relayed", "expanded":
		return f, false
	case "delayed":
		f.Kind = BounceTemporary
		return f, true
	}
	switch status := enhancedCode(g["status"]); {
	case strings.HasPrefix(status, "4"):
		f.Kind = BounceTemporary
	case status == "5.0.0" && codeKind(diag) == BounceTemporary:
		f.Kind = BounceTemporary // 5.0.0 只是「没写清楚」，对方服务器给的是临时错误
	case strings.HasPrefix(status, "5"):
		f.Kind = BouncePermanent
	default:
		f.Kind = codeKind(diag)
	}
	return f, true
}

// enhancedCode 找第一个 5.1.1 这样的状态码；IP 地址不算。
func enhancedCode(s string) string {
	for _, t := range enhancedRe.FindAllString(s, -1) {
		if enhancedOne.MatchString(t) {
			return t
		}
	}
	return ""
}

func codeKind(s string) string {
	kind := BounceUnknown
	for _, t := range enhancedRe.FindAllString(s, -1) {
		if m := enhancedOne.FindStringSubmatch(t); m != nil {
			if m[1] == "5" {
				return BouncePermanent
			}
			if m[1] == "4" {
				kind = BounceTemporary
			}
		}
	}
	if kind != BounceUnknown {
		return kind
	}
	for _, m := range smtpCodeRe.FindAllStringSubmatch(s, -1) {
		if m[1][0] == '5' {
			return BouncePermanent
		}
		kind = BounceTemporary
	}
	return kind
}

func textKind(s string) string {
	lower := strings.ToLower(s)
	if containsAny(lower, retryPhrases) {
		return BounceTemporary
	}
	k := codeKind(lower)
	if k == BouncePermanent {
		return k
	}
	if k == BounceTemporary || containsAny(lower, temporaryPhrases) {
		return BounceTemporary
	}
	if containsAny(lower, permanentPhrases) {
		return BouncePermanent
	}
	return BounceUnknown
}

// parseBounceText 读没有标准格式的退信。只看原信引文之前的部分，否则会把原信里的地址也当成退回来的。
func parseBounceText(text string, failed []string) []BounceFailure {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i, l := range lines {
		if i > 0 && originalMark.MatchString(l) {
			lines = lines[:i]
			break
		}
	}
	whole := strings.Join(lines, "\n")
	kind := textKind(whole)

	// Gmail、Exim 会在信头里写明是哪些地址。
	if len(failed) > 0 {
		var out []BounceFailure
		for _, a := range mailAddrRe.FindAllString(strings.Join(failed, ","), 100) {
			out = append(out, BounceFailure{Addresses: []string{strings.ToLower(a)}, Kind: kind, Reason: bounceReason("", whole)})
		}
		return out
	}

	// qmail、Postfix、Exim 是一个地址起一段，后面跟这个地址的原因。
	type seg struct {
		addr string
		text []string
	}
	var segs []seg
	inline := map[string]bool{}
	var order []string
	for _, l := range lines {
		t := strings.TrimLeft(l, " \t<*-•\"'(")
		if loc := mailAddrRe.FindStringIndex(t); loc != nil && loc[0] == 0 {
			segs = append(segs, seg{addr: strings.ToLower(t[:loc[1]])})
		}
		if len(segs) > 0 {
			segs[len(segs)-1].text = append(segs[len(segs)-1].text, l)
		}
		for _, a := range mailAddrRe.FindAllString(l, -1) {
			if a = strings.ToLower(a); !inline[a] && len(order) < 100 {
				inline[a] = true
				order = append(order, a)
			}
		}
	}
	var out []BounceFailure
	for _, s := range segs {
		t := strings.Join(s.text, "\n")
		k := textKind(t)
		if k == BounceUnknown && len(segs) == 1 {
			k, t = kind, whole
		}
		out = append(out, BounceFailure{Addresses: []string{s.addr}, Kind: k, Reason: bounceReason("", t)})
	}
	if len(out) > 0 {
		return out
	}
	if kind == BounceUnknown {
		return nil // 看不出是退信，当普通来信处理
	}
	if len(order) == 0 {
		return []BounceFailure{{Kind: kind, Reason: bounceReason("", whole)}}
	}
	for _, a := range order {
		out = append(out, BounceFailure{Addresses: []string{a}, Kind: kind, Reason: bounceReason("", whole), Weak: true})
	}
	return out
}

// bounceReason 把对方服务器的话压成一行，去掉控制字符，最多 300 字。
func bounceReason(status, detail string) string {
	s := strings.TrimSpace(status)
	detail = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(detail), "smtp;"))
	if detail != "" && !strings.Contains(detail, s) || s == "" {
		s = strings.TrimSpace(s + " " + detail)
	} else if detail != "" {
		s = detail
	}
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300]) + "…"
	}
	return s
}
