package services

import (
	"context"
	"fmt"
	"net"
	"regexp"
	"strings"
	"sync"
	"time"
)

// 检查发信域名：SPF、DMARC、DKIM 三项 DNS 记录。只读，只在用户点按钮时查。

// TXTResolver 查 TXT 记录，正式运行用 net.DefaultResolver，测试用假的。
type TXTResolver interface {
	LookupTXT(ctx context.Context, name string) ([]string, error)
}

// domainCheckTimeout 是整个检查最多等多久。
const domainCheckTimeout = 8 * time.Second

// 一项检查的结论。
const (
	DomainOK      = "ok"      // 设置好了
	DomainWarn    = "warn"    // 有记录，但有问题或太松
	DomainMissing = "missing" // DNS 明确说没有记录
	DomainUnknown = "unknown" // 没法确认：DKIM 没找到，或者 DNS 没查成
)

// DomainItem 是一项的检查结果。
type DomainItem struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Result string `json:"result"` // 查到了什么
	Effect string `json:"effect"` // 有什么影响
	Fix    string `json:"fix"`    // 怎么改，不用改时为空
	Record string `json:"record"` // 查到的记录原文，太长会截断
}

// DomainReport 是一个发信域名的检查结果。
type DomainReport struct {
	Domain string       `json:"domain"`
	Note   string       `json:"note"`
	Items  []DomainItem `json:"items"`
}

// 常见的 DKIM selector：Google、Microsoft 365、网易、腾讯，以及常见的发信服务和面板。
var commonDKIMSelectors = []string{
	"google", "selector1", "selector2", "default", "dkim", "mail", "smtp", "email", "s1", "s2", "k1", "k2", "k3",
	"fm1", "fm2", "fm3", "zoho", "zmail", "mxvault", "pm", "mandrill", "s110527", "s201512", "qcloud", "x", "key1",
}

var dkimSelectorRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9_-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9_-]{0,61}[a-z0-9])?){0,3}$`)

// ValidDKIMSelector 看用户填的 selector 能不能拿去查。
func ValidDKIMSelector(s string) bool { return len(s) <= 100 && dkimSelectorRe.MatchString(s) }

// spfHosts 是能从发信服务器认出来的服务商，和它要求写进 SPF 的内容。
var spfHosts = []struct{ smtp, include, name string }{
	{"gmail.com", "_spf.google.com", "Google"},
	{"office365.com", "spf.protection.outlook.com", "Microsoft 365"},
	{"exmail.qq.com", "spf.mail.qq.com", "腾讯企业邮"},
}

// CheckSendingDomain 查 domain 的三项记录。selector 可以为空，这时试常见的几个；smtpHost 用来提醒 SPF 该写谁。
func CheckSendingDomain(ctx context.Context, r TXTResolver, domain, smtpHost, selector string) DomainReport {
	ctx, cancel := context.WithTimeout(ctx, domainCheckTimeout)
	defer cancel()
	domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	rep := DomainReport{Domain: domain, Items: make([]DomainItem, 3)}
	if knownMailDomains[domain] {
		rep.Note = "这是公共邮箱，域名记录由邮箱服务商管，你改不了。发开发信最好换成自己公司域名的邮箱。"
	}
	var wg sync.WaitGroup
	for i, f := range []func() DomainItem{
		func() DomainItem { return checkSPF(ctx, r, domain, smtpHost) },
		func() DomainItem { return checkDMARC(ctx, r, domain) },
		func() DomainItem { return checkDKIM(ctx, r, domain, selector) },
	} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rep.Items[i] = f()
		}()
	}
	wg.Wait()
	return rep
}

// lookupTXT 返回 TXT 记录。DNS 明确说没有时返回空和 nil；没查成才返回错误。
func lookupTXT(ctx context.Context, r TXTResolver, name string) ([]string, error) {
	type answer struct {
		txt []string
		err error
	}
	ch := make(chan answer, 1)
	// 有的系统解析器不理会超时，所以在这里等，到时间就不等了。
	go func() {
		txt, err := r.LookupTXT(ctx, name)
		ch <- answer{txt, err}
	}()
	select {
	case a := <-ch:
		if a.err != nil && isNotFound(a.err) {
			return nil, nil
		}
		return a.txt, a.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// pickTXT 挑出以 tag 开头的记录，例如 v=spf1。
func pickTXT(txt []string, tag string) []string {
	var out []string
	for _, t := range txt {
		t = strings.TrimSpace(t)
		if len(t) < len(tag) || !strings.EqualFold(t[:len(tag)], tag) {
			continue
		}
		if rest := t[len(tag):]; rest == "" || strings.ContainsAny(rest[:1], " ;\t") {
			out = append(out, t)
		}
	}
	return out
}

func shortRecord(s string) string {
	if r := []rune(s); len(r) > 300 {
		return string(r[:300]) + "…"
	}
	return s
}

const lookupFailed = "DNS 查询失败，这次没查到结果，不代表没有设置"

func checkSPF(ctx context.Context, r TXTResolver, domain, smtpHost string) DomainItem {
	it := DomainItem{Name: "SPF"}
	include, provider := "", ""
	for _, h := range spfHosts {
		if host := strings.ToLower(smtpHost); host == h.smtp || strings.HasSuffix(host, "."+h.smtp) {
			include, provider = h.include, h.name
		}
	}
	example := "具体内容看邮箱服务商的帮助页面"
	if include != "" {
		example = fmt.Sprintf("%s 用的是 v=spf1 include:%s ~all", provider, include)
	}
	txt, err := lookupTXT(ctx, r, domain)
	if err != nil {
		it.State, it.Result, it.Effect, it.Fix = DomainUnknown, lookupFailed, "SPF 写明哪些服务器能用这个域名发信。", "过几分钟再查一次。"
		return it
	}
	recs := pickTXT(txt, "v=spf1")
	switch {
	case len(recs) == 0:
		it.State, it.Result = DomainMissing, "没有 SPF 记录"
		it.Effect = "对方没法确认信是不是你发的，容易进垃圾箱，有的邮箱会直接退回。"
		it.Fix = "在域名的 DNS 里给 " + domain + " 加一条 TXT 记录。" + example + "。"
		return it
	case len(recs) > 1:
		it.State, it.Result, it.Record = DomainWarn, fmt.Sprintf("有 %d 条 SPF 记录，只能有 1 条", len(recs)), shortRecord(strings.Join(recs, "\n"))
		it.Effect = "多于一条时，对方会当成设置错误，等于没有设置。"
		it.Fix = "把几条合并成一条，删掉多余的。"
		return it
	}
	rec := recs[0]
	it.Record = shortRecord(rec)
	low := strings.ToLower(rec)
	all := ""
	for _, f := range strings.Fields(low) {
		switch f {
		case "all", "+all", "?all", "~all", "-all":
			all = f
		}
	}
	switch {
	case all == "all" || all == "+all":
		it.State, it.Result = DomainWarn, "有 SPF 记录，但末尾是 "+all+"，等于允许任何人用你的域名发信"
		it.Effect = "别人可以冒充你发信，会连累你的域名信誉。"
		it.Fix = "把末尾的 " + all + " 改成 ~all。"
	case include != "" && !strings.Contains(low, include):
		it.State, it.Result = DomainWarn, "有 SPF 记录，但没看到 "+provider+" 的服务器"
		it.Effect = "从 " + provider + " 发出的信可能通不过检查，容易进垃圾箱。如果是通过别的记录间接包含的，可以不管。"
		it.Fix = "在记录里加上 include:" + include + "，放在末尾的 all 前面。"
	case all == "?all" || (all == "" && !strings.Contains(low, "redirect=")):
		it.State, it.Result = DomainWarn, "有 SPF 记录，但没写不在名单里的服务器怎么处理"
		it.Effect = "起的作用很小，对方照样分不出冒充的信。"
		it.Fix = "让记录以 ~all 结尾。"
	default:
		it.State, it.Result, it.Effect = DomainOK, "已设置", "对方能查到哪些服务器可以用你的域名发信。"
	}
	return it
}

func checkDMARC(ctx context.Context, r TXTResolver, domain string) DomainItem {
	it := DomainItem{Name: "DMARC"}
	const effect = "DMARC 告诉对方，冒充你域名的信该怎么处理。"
	// 子域名自己没有时，用上级域名的。
	var recs []string
	names := []string{domain}
	if parts := strings.Split(domain, "."); len(parts) > 2 {
		for i := 1; i <= len(parts)-2 && i <= 3; i++ {
			names = append(names, strings.Join(parts[i:], "."))
		}
	}
	at := domain
	for _, n := range names {
		txt, err := lookupTXT(ctx, r, "_dmarc."+n)
		if err != nil {
			it.State, it.Result, it.Effect, it.Fix = DomainUnknown, lookupFailed, effect, "过几分钟再查一次。"
			return it
		}
		if recs = pickTXT(txt, "v=DMARC1"); len(recs) > 0 {
			at = n
			break
		}
	}
	if len(recs) == 0 {
		it.State, it.Result = DomainMissing, "没有 DMARC 记录"
		it.Effect = "Gmail 和 Yahoo 要求大量发信的域名必须有，没有的话容易进垃圾箱或被拒收。"
		it.Fix = "在 DNS 里给 _dmarc." + domain + " 加一条 TXT 记录：v=DMARC1; p=none。先用 p=none 只观察、不拦截。"
		return it
	}
	it.Record = shortRecord(strings.Join(recs, "\n"))
	if len(recs) > 1 {
		it.State, it.Result = DomainWarn, fmt.Sprintf("有 %d 条 DMARC 记录，只能有 1 条", len(recs))
		it.Effect, it.Fix = "多于一条时，对方会全部忽略，等于没有设置。", "只留一条，删掉多余的。"
		return it
	}
	p := ""
	for _, kv := range strings.Split(recs[0], ";") {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.EqualFold(strings.TrimSpace(k), "p") {
			p = strings.ToLower(strings.TrimSpace(v))
		}
	}
	from := ""
	if at != domain {
		from = "（用的是上级域名 " + at + " 的）"
	}
	switch p {
	case "none":
		it.State, it.Result, it.Effect = DomainOK, "已设置，策略是 none"+from, "能满足 Gmail 和 Yahoo 的要求。none 只观察，不拦冒充你的信。"
		it.Fix = "确认 SPF 和 DKIM 都正常后，可以改成 p=quarantine，更能防冒充。不急着改。"
	case "quarantine", "reject":
		it.State, it.Result, it.Effect = DomainOK, "已设置，策略是 "+p+from, "冒充你域名的信会进垃圾箱或被拒收。你自己的信也要通过 SPF 或 DKIM，所以这两项一定要正常。"
	default:
		it.State, it.Result = DomainWarn, "有 DMARC 记录，但 p= 没写或写错了"+from
		it.Effect, it.Fix = "对方会当成没有设置。", "改成 v=DMARC1; p=none。"
	}
	return it
}

func checkDKIM(ctx context.Context, r TXTResolver, domain, selector string) DomainItem {
	it := DomainItem{Name: "DKIM", Effect: "DKIM 给每封信签名，对方能确认信没被改过、确实是你的域名发的。"}
	list := commonDKIMSelectors
	if selector != "" {
		list = []string{selector}
	}
	type found struct {
		selector, record string
		revoked          bool
		err              error
	}
	out := make([]found, len(list))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for i, s := range list {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			txt, err := lookupTXT(ctx, r, s+"._domainkey."+domain)
			out[i].err = err
			for _, t := range txt {
				for _, kv := range strings.Split(t, ";") {
					k, v, ok := strings.Cut(kv, "=")
					if !ok || !strings.EqualFold(strings.TrimSpace(k), "p") {
						continue
					}
					if out[i].record == "" || out[i].revoked {
						out[i].selector, out[i].record, out[i].revoked = s, t, strings.TrimSpace(v) == ""
					}
				}
			}
		}()
	}
	wg.Wait()
	failed := 0
	var revoked *found
	for i := range out {
		f := &out[i]
		if f.err != nil {
			failed++
		}
		if f.record == "" {
			continue
		}
		if f.revoked {
			revoked = f
			continue
		}
		it.State, it.Result, it.Record = DomainOK, "找到了，selector 是 "+f.selector, shortRecord(f.record)
		it.Fix = "记录有了，还要确认邮箱服务商后台已经打开 DKIM 签名。"
		return it
	}
	it.State = DomainUnknown
	where := "到邮箱服务商的后台看看 DKIM 有没有打开，再把那里写的 selector 填到上面重新查。"
	switch {
	case revoked != nil:
		it.State, it.Record = DomainWarn, shortRecord(revoked.record)
		it.Result = "selector " + revoked.selector + " 的密钥是空的，已经作废"
		it.Fix = "到邮箱服务商的后台重新生成 DKIM，再把新记录加到 DNS。如果现在用的是别的 selector，填到上面重新查。"
	case failed > 0:
		it.Result = "没法确认：DNS 查询失败，没有查全"
		it.Fix = "过几分钟再查一次。"
	case selector != "":
		it.Result = "没法确认：用 selector " + selector + " 没查到记录"
		it.Fix = "先核对 selector 有没有写错。" + where
	default:
		it.Result = "没法确认：试了常见的 selector，都没查到。你的邮箱可能用了别的名字"
		it.Fix = where
	}
	return it
}

var _ TXTResolver = (*net.Resolver)(nil)
