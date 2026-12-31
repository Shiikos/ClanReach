package handlers

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/mail"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"clanreach/config"
	"clanreach/internal/services"
	"clanreach/internal/store"
)

// salesSMTP 是本机的假邮件服务器，记下实际投给了谁和每封信的原文。
type salesSMTP struct {
	mu     sync.Mutex
	rcpt   []string
	mails  []string
	hold   chan struct{} // 非空时收完信要等它关掉才回话
	reply  string        // 收完信后的回话；"drop" 直接断开
	reject bool          // RCPT 一律 550
}

func (f *salesSMTP) set(fn func()) { f.mu.Lock(); defer f.mu.Unlock(); fn() }

func (f *salesSMTP) got() (int, string, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.mails) == 0 {
		return 0, "", ""
	}
	return len(f.mails), f.rcpt[len(f.rcpt)-1], f.mails[len(f.mails)-1]
}

func (f *salesSMTP) start(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

func (f *salesSMTP) serve(c net.Conn) {
	defer c.Close()
	say := func(s string) { _, _ = io.WriteString(c, s+"\r\n") }
	say("220 fake")
	r := bufio.NewReader(c)
	for {
		l, err := r.ReadString('\n')
		if err != nil {
			return
		}
		u := strings.ToUpper(l)
		switch {
		case strings.HasPrefix(u, "EHLO"):
			say("250-fake\r\n250 AUTH PLAIN LOGIN")
		case strings.HasPrefix(u, "AUTH"):
			say("235 ok")
		case strings.HasPrefix(u, "RCPT"):
			f.mu.Lock()
			no := f.reject
			if !no {
				f.rcpt = append(f.rcpt, strings.TrimSpace(l))
			}
			f.mu.Unlock()
			if no {
				say("550 no such user")
			} else {
				say("250 ok")
			}
		case strings.HasPrefix(u, "DATA"):
			say("354 go")
			var b strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				b.WriteString(l)
			}
			f.mu.Lock()
			f.mails = append(f.mails, b.String())
			hold, reply := f.hold, f.reply
			f.mu.Unlock()
			if hold != nil {
				<-hold
			}
			if reply == "drop" {
				return
			}
			if reply == "" {
				reply = "250 ok"
			}
			say(reply)
		case strings.HasPrefix(u, "QUIT"):
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}

// readMail 解出信头和 HTML 正文。
func readMail(t *testing.T, raw string) (mail.Header, string) {
	t.Helper()
	return readMailPart(t, raw, "text/html")
}

func readMailPart(t *testing.T, raw, kind string) (mail.Header, string) {
	t.Helper()
	m, err := mail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	_, p, err := mime.ParseMediaType(m.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	for mr := multipart.NewReader(m.Body, p["boundary"]); ; {
		part, err := mr.NextRawPart()
		if err != nil {
			t.Fatal("没有这种正文", kind, err)
		}
		if !strings.HasPrefix(part.Header.Get("Content-Type"), kind) {
			continue
		}
		var r io.Reader = part
		switch strings.ToLower(part.Header.Get("Content-Transfer-Encoding")) {
		case "quoted-printable":
			r = quotedprintable.NewReader(part)
		case "base64":
			r = base64.NewDecoder(base64.StdEncoding, part)
		}
		b, _ := io.ReadAll(r)
		return m.Header, string(b)
	}
}

func fwdBody(to, note string, token int, again bool) string {
	return fmt.Sprintf(`{"to":%q,"note":%q,"token":"%032x","again":%v}`, to, note, token, again)
}

type forwardSite struct {
	*site
	smtp  *salesSMTP
	admin *http.Cookie
	shop  int64
	reply int64
	cid   int64
	path  string
}

// newForwardSite：一轮发给 ivy@shop.test，她回了信；管理员的邮箱接在假服务器上。
func newForwardSite(t *testing.T) *forwardSite {
	s := &forwardSite{site: newSite(t, &config.Config{BaseURL: "https://crm.test"}), smtp: &salesSMTP{}}
	s.admin = s.setup()
	port := s.smtp.start(t)
	s.must("POST", "/api/mailbox", fmt.Sprintf(`{"from":"alex@us.test","smtp_pass":"pw","smtp_host":"127.0.0.1","smtp_port":%d,"smtp_security":"none"}`, port), s.admin, 200)
	st := s.h.store
	_ = st.SetSetting(store.KeySalesEmails, "sam@us.test")
	s.shop = s.site.shop("Ivy <i>Shop</i>", "ivy@shop.test")
	s.cid, _ = st.As(1).CreateCampaign("春季一轮", "Spring", "<p>x</p>", false, "manual")
	if err := st.AddRecipient(s.cid, "ivy@shop.test", "Ivy", "tok"); err != nil {
		t.Fatal(err)
	}
	list, _ := st.ListRecipients(s.cid)
	_ = st.MarkRecipientSent(list[0].ID)
	_ = st.SetRecipientSentCopy(list[0].ID, "Spring picks", `<style>p{}</style><p>Hi Ivy,</p><p>Our &amp; new rings <a href="https://crm.test/u/tok">Unsubscribe</a></p>`)
	s.reply = s.site.reply(1, "ivy@shop.test", services.ReplyPricing, "Send prices <img src=x onerror=alert(1)>\nhttps://crm.test/u/tok?k=1 thanks")
	if _, err := s.conn.Exec(`UPDATE inbound_replies SET campaign_id = ?, recipient_id = ? WHERE id = ?`, s.cid, list[0].ID, s.reply); err != nil {
		t.Fatal(err)
	}
	if _, err := s.conn.Exec(`UPDATE recipients SET status = 'replied' WHERE id = ?`, list[0].ID); err != nil {
		t.Fatal(err)
	}
	s.path = fmt.Sprintf("/api/replies/%d/forward", s.reply)
	return s
}

func (s *forwardSite) status() string {
	s.t.Helper()
	acts, err := s.h.store.AccountActivities()
	if err != nil {
		s.t.Fatal(err)
	}
	return acts[s.shop].Status
}

func TestForwardToSales(t *testing.T) {
	s := newForwardSite(t)
	if s.status() != store.AccountStatusReplied {
		t.Fatal(s.status())
	}
	if p := s.page(fmt.Sprintf("/replies/%d", s.reply), s.admin); !strings.Contains(p, `value="sam@us.test"`) {
		t.Fatal("没有销售邮箱可选")
	}
	for _, to := range []string{"", "nope", "a@us.test\r\nBcc: x@evil.test", "a@us.test,b@us.test", "Sam <sam@us.test>", "IVY@shop.test"} {
		s.must("POST", s.path, fwdBody(to, "", 1, false), s.admin, 400)
	}
	s.must("POST", s.path, `{"to":"sam@us.test","token":"x"}`, s.admin, 400)
	s.must("POST", s.path, fwdBody("sam@us.test", strings.Repeat("长", 1001), 1, false), s.admin, 400)
	_ = s.h.store.AddDoNotContact("gone@us.test", "退信")
	s.must("POST", s.path, fwdBody("gone@us.test", "", 1, false), s.admin, 400)
	if n, _, _ := s.smtp.got(); n != 0 {
		t.Fatal("不该发的发了")
	}

	s.must("POST", s.path, fwdBody("Sam@us.test", "要快\n<b>\"报价\"</b>", 1, false), s.admin, 200)
	n, rcpt, raw := s.smtp.got()
	if n != 1 || !strings.Contains(rcpt, "<sam@us.test>") {
		t.Fatal(n, rcpt)
	}
	hdr, html := readMail(t, raw)
	subj, _ := new(mime.WordDecoder).DecodeHeader(hdr.Get("Subject"))
	if !strings.Contains(subj, "Ivy") || !strings.Contains(hdr.Get("From"), "alex@us.test") || hdr.Get("List-Unsubscribe") != "" {
		t.Fatal(hdr)
	}
	for _, want := range []string{`&lt;b&gt;"报价"&lt;/b&gt;`, "Send prices &lt;img", "Ivy &lt;i&gt;Shop", "ivy@shop.test", "Spring picks", "Hi Ivy,", "Our &amp; new rings"} {
		if !strings.Contains(html, want) {
			t.Errorf("信里没有 %q", want)
		}
	}
	for _, no := range []string{"<img", "/u/tok", "/track/", "p{}"} {
		if strings.Contains(html, no) {
			t.Errorf("信里不该有 %q", no)
		}
	}

	// 只看纯文本的邮箱也要分行，引号不能变成代码。
	_, plain := readMailPart(t, raw, "text/plain")
	lines := strings.Split(strings.ReplaceAll(plain, "\r\n", "\n"), "\n")
	for _, want := range []string{"说明", "要快", `<b>"报价"</b>`, "店名：Ivy <i>Shop</i>", "我们的原信"} {
		if !slices.Contains(lines, want) {
			t.Errorf("纯文本里没有单独一行 %q：%q", want, plain)
		}
	}

	// 状态、筛选、往来记录、轮次、统计都要显示已转。
	if s.status() != store.AccountStatusSales {
		t.Fatal(s.status())
	}
	for path, want := range map[string]string{
		"/customers?f=sales":                           "Ivy &lt;i&gt;Shop",
		fmt.Sprintf("/customers/%d?partial=1", s.shop): "Alex把回信转给了销售",
		"/campaigns":                                   "转销售 1",
		fmt.Sprintf("/campaigns/%d", s.cid):            "其中 1 家已转销售",
		fmt.Sprintf("/campaigns/%d?tab=people", s.cid): "tag-sales\">已转销售",
		"/analytics":                                   "<dt>已转销售</dt><dd>1 家</dd>",
		"/":                                            "其中 1 家已转销售",
		"/replies?f=all":                               "已转销售",
		fmt.Sprintf("/replies/%d?f=all", s.reply): "转给 sam@us.test",
	} {
		if !strings.Contains(s.page(path, s.admin), want) {
			t.Errorf("%s 里没有 %q", path, want)
		}
	}
	if list, err := s.h.listFilteredCustomers(customerFilter{F: "replied"}); err != nil || len(list.Rows) != 0 {
		t.Error("已转的不该还算在「回复了」里", err)
	}

	// 同一次点击再来一遍、没确认就再转，都不发；确认了才再发一封。
	s.must("POST", s.path, fwdBody("sam@us.test", "", 1, true), s.admin, 409)
	code, d := s.json("POST", s.path, fwdBody("sam@us.test", "", 2, false), s.admin)
	if code != 409 || !strings.Contains(fmt.Sprint(d["confirm"]), "再转一次") {
		t.Fatal(code, d)
	}
	if n, _, _ := s.smtp.got(); n != 1 {
		t.Fatal("多发了")
	}
	s.must("POST", s.path, fwdBody("new@us.test", "", 2, true), s.admin, 200)
	if n, rcpt, _ := s.smtp.got(); n != 2 || !strings.Contains(rcpt, "new@us.test") {
		t.Fatal(n, rcpt)
	}

	// 只能转自己收到的回信。
	bob, _ := s.join(s.admin, "Bob", "bob@us.test", "member")
	s.must("POST", s.path, fwdBody("sam@us.test", "", 3, true), bob, 404)
}

// 同时点很多次只发一封，不管号一不一样、有没有带确认。
func TestForwardConcurrent(t *testing.T) {
	s := newForwardSite(t)
	hold := make(chan struct{})
	s.smtp.set(func() { s.smtp.hold = hold })
	codes := make(chan int, 8)
	for i := range 8 {
		go func() { c, _ := s.json("POST", s.path, fwdBody("sam@us.test", "", i/2, i%2 == 0), s.admin); codes <- c }()
	}
	for range 7 {
		if c := <-codes; c != 409 {
			t.Error("要拦下", c)
		}
	}
	close(hold)
	if c := <-codes; c != 200 {
		t.Error(c)
	}
	if n, _, _ := s.smtp.got(); n != 1 {
		t.Fatalf("发了 %d 封", n)
	}
}

func TestForwardUnknownAndFailed(t *testing.T) {
	s := newForwardSite(t)
	// 对方明确拒收：没转成，可以直接再试。
	s.smtp.set(func() { s.smtp.reject = true })
	s.must("POST", s.path, fwdBody("sam@us.test", "", 1, false), s.admin, 502)
	if s.status() != store.AccountStatusReplied {
		t.Fatal("没发出去却记成已转")
	}
	// 信传完了但没等到结果：不记已转，不自动重发，再转要确认。
	s.smtp.set(func() { s.smtp.reject = false; s.smtp.reply = "drop" })
	if m := s.must("POST", s.path, fwdBody("sam@us.test", "", 2, false), s.admin, 502); !strings.Contains(m, "不能确定") {
		t.Fatal(m)
	}
	if n, _, _ := s.smtp.got(); n != 1 || s.status() != store.AccountStatusReplied {
		t.Fatal(n, s.status())
	}
	p := s.page(fmt.Sprintf("/replies/%d", s.reply), s.admin)
	if !strings.Contains(p, "结果不明") || !strings.Contains(p, "没发出去") {
		t.Fatal("页面没如实显示")
	}
	s.smtp.set(func() { s.smtp.reply = "" })
	code, d := s.json("POST", s.path, fwdBody("sam@us.test", "", 3, false), s.admin)
	if code != 409 || !strings.Contains(fmt.Sprint(d["confirm"]), "可能已经收到") {
		t.Fatal(code, d)
	}
	s.must("POST", s.path, fwdBody("sam@us.test", "", 3, true), s.admin, 200)
	if s.status() != store.AccountStatusSales {
		t.Fatal(s.status())
	}
}

// 发到一半重启：改成结果不明，不重发，也不算已转。
func TestForwardRestart(t *testing.T) {
	s := newForwardSite(t)
	st := s.h.store.As(1)
	if _, err := st.ClaimForward(s.reply, "sam@us.test", "", fmt.Sprintf("%032x", 9), false); err != nil {
		t.Fatal(err)
	}
	s.must("POST", s.path, fwdBody("sam@us.test", "", 10, true), s.admin, 409)
	RecoverForwards(s.h.store)
	list, err := st.ListForwards(s.reply)
	if err != nil || len(list) != 1 || list[0].Status != store.ForwardUnknown || s.status() != store.AccountStatusReplied {
		t.Fatal(list, err)
	}
	s.must("POST", s.path, fwdBody("sam@us.test", "", 11, false), s.admin, 409)
	if n, _, _ := s.smtp.got(); n != 0 {
		t.Fatal("自己重发了")
	}
	// 没重启但一直没记下结果的，过一阵也按结果不明算，不会永远卡住。
	if _, err := s.conn.Exec(`UPDATE inbound_forwards SET status = 'sending', created_at = ?`, time.Now().Add(-time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	s.must("POST", s.path, fwdBody("sam@us.test", "", 12, false), s.admin, 409)
	s.must("POST", s.path, fwdBody("sam@us.test", "", 12, true), s.admin, 200)
}

// 读不出或写不进数据库时，一封都不发。
func TestForwardDatabaseErrors(t *testing.T) {
	for _, table := range []string{"do_not_contact", "inbound_forwards"} {
		s := newForwardSite(t)
		if _, err := s.conn.Exec(`ALTER TABLE ` + table + ` RENAME TO broken`); err != nil {
			t.Fatal(err)
		}
		s.must("POST", s.path, fwdBody("sam@us.test", "", 1, true), s.admin, 500)
		if n, _, _ := s.smtp.got(); n != 0 {
			t.Fatalf("%s 读不出来还发了", table)
		}
	}
}

func TestForwardTrialAndNoSales(t *testing.T) {
	s := newForwardSite(t)
	services.SetRedirectAllMailTo("test@box.test")
	defer services.SetRedirectAllMailTo("")
	if m := s.must("POST", s.path, fwdBody("sam@us.test", "", 1, false), s.admin, 200); !strings.Contains(m, "试用模式") {
		t.Fatal(m)
	}
	if n, rcpt, _ := s.smtp.got(); n != 1 || !strings.Contains(rcpt, "test@box.test") || strings.Contains(rcpt, "sam@") {
		t.Fatal(n, rcpt)
	}

	w := s.do("POST", "/settings", "sales_emails=", with(s.admin))
	if w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	path := fmt.Sprintf("/replies/%d", s.reply)
	if p := s.page(path, s.admin); !strings.Contains(p, `href="/settings#sales"`) || !strings.Contains(s.page("/settings", s.admin), `id="sales"`) {
		t.Fatal("没给去设置的链接")
	}
	if _, err := s.conn.Exec(`UPDATE users SET role = 'member'`); err != nil {
		t.Fatal(err)
	}
	if p := s.page(path, s.admin); strings.Contains(p, "/settings#sales") || !strings.Contains(p, "请管理员在") {
		t.Fatal("成员进不了设置，不该给链接")
	}
}
