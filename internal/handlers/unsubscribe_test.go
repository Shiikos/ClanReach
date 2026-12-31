package handlers

import (
	"io"
	"mime/quotedprintable"
	"regexp"
	"strings"
	"testing"
	"time"

	"clanreach/config"
	"clanreach/internal/models"
	"clanreach/internal/services"
	"clanreach/internal/store"
)

// unsubShop 是一家有一个 TO 和若干抄送的店，一轮里只有名单上的那一行，信发到本机假服务器。
type unsubShop struct {
	*site
	st    *store.Store
	port  int
	mails chan string
	cid   int64
}

func newUnsubShop(t *testing.T, listed, to string, ccs ...string) *unsubShop {
	t.Helper()
	s := newSite(t, &config.Config{BaseURL: "https://crm.example.com"})
	s.setup()
	u := &unsubShop{site: s, st: s.h.store}
	u.port, u.mails = fakeSMTP(t)
	if to != "" {
		var acc int64
		for _, e := range append([]string{to}, ccs...) {
			if err := u.st.UpsertCustomer(&models.Customer{Email: e, StoreName: "Shop " + e}); err != nil {
				t.Fatal(err)
			}
			c, err := u.st.GetContactByEmail(e)
			if err != nil {
				t.Fatal(err)
			}
			if acc == 0 {
				acc = c.AccountID
			} else if err := u.st.MoveContactToAccount(c.ID, acc); err != nil {
				t.Fatal(err)
			}
		}
		if err := u.st.SetAccountMailRoles(acc, to, ccs); err != nil {
			t.Fatal(err)
		}
	}
	u.cid = u.campaign(listed)
	return u
}

func (u *unsubShop) campaign(listed string) int64 {
	u.t.Helper()
	cid, err := u.st.As(1).CreateCampaign("一轮", "Hi", "<p>hello</p>", true, "manual")
	if err != nil {
		u.t.Fatal(err)
	}
	if err := u.st.AddRecipient(cid, listed, "", "tok-"+services.NewTrackingToken()); err != nil {
		u.t.Fatal(err)
	}
	return cid
}

func (u *unsubShop) mailer() *services.Mailer {
	return services.NewMailer("127.0.0.1", u.port, "", "", services.NewTrackingToken()+"@example.com", services.SecurityNone, "")
}

// sendFirst 发这一轮的第一封信。
func (u *unsubShop) sendFirst(cid int64) {
	u.t.Helper()
	list, err := u.st.GetPendingRecipients(cid)
	if err != nil {
		u.t.Fatal(err)
	}
	services.SendCampaignBatch(u.st, u.mailer(), "https://crm.example.com", 0, cid, "Hi", "<p>hello</p>", list)
}

// sendFollowup 把第一封改成 4 天前发的，再发跟进。
func (u *unsubShop) sendFollowup(cid int64) {
	u.t.Helper()
	if _, err := u.conn.Exec(`UPDATE recipients SET sent_at = datetime('now', '-4 days') WHERE sent_at IS NOT NULL`); err != nil {
		u.t.Fatal(err)
	}
	if err := u.st.SaveCampaignFollowups(cid, true, []models.CampaignFollowup{
		{Step: 1, DelayDays: 3, Condition: models.FollowupConditionUnreplied, Subject: "f1", HTMLBody: "<p>again</p>", Status: "active"},
	}); err != nil {
		u.t.Fatal(err)
	}
	sch := services.NewScheduler(u.st, u.mailer(), nil, "https://crm.example.com")
	sch.Start()
	u.t.Cleanup(sch.Stop)
}

var (
	unsubHeaderRe = regexp.MustCompile(`List-Unsubscribe: <https://crm\.example\.com([^>]+)>`)
	unsubBodyRe   = regexp.MustCompile(`href="https://crm\.example\.com(/u/[^"]+)"`)
	mailToRe      = regexp.MustCompile(`(?m)^To: <?([^>\r\n]+)>?\r?$`)
)

// mail 收一封信，返回 TO 和退订链接（信头和正文里的必须一样）。
func (u *unsubShop) mail() (to, link string) {
	u.t.Helper()
	select {
	case m := <-u.mails:
		t, h := mailToRe.FindStringSubmatch(m), unsubHeaderRe.FindStringSubmatch(m)
		if t == nil || h == nil {
			u.t.Fatalf("信里没有收件人或退订信头：%s", m)
		}
		plain, _ := io.ReadAll(quotedprintable.NewReader(strings.NewReader(m)))
		b := unsubBodyRe.FindStringSubmatch(string(plain))
		if b == nil {
			b = unsubBodyRe.FindStringSubmatch(m)
		}
		if b == nil || b[1] != h[1] {
			u.t.Fatalf("正文里的退订链接 %v 和信头 %q 不一样", b, h[1])
		}
		return t[1], h[1]
	case <-time.After(10 * time.Second):
		u.t.Fatal("没收到信")
	}
	return "", ""
}

func (u *unsubShop) noMail() {
	u.t.Helper()
	select {
	case m := <-u.mails:
		u.t.Fatalf("不该再发信：%s", mailToRe.FindString(m))
	case <-time.After(500 * time.Millisecond):
	}
}

// waitFollowupLogged 等跟进记完。
func (u *unsubShop) waitFollowupLogged() {
	u.t.Helper()
	for i := 0; i < 200; i++ {
		var n int
		_ = u.conn.QueryRow(`SELECT COUNT(*) FROM followup_logs WHERE status = 'sent'`).Scan(&n)
		if n > 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	u.t.Fatal("跟进没记下来")
}

// oneClick 是邮箱服务商的一键退订。
func (u *unsubShop) oneClick(link string) string {
	u.t.Helper()
	w := u.do("POST", link, "List-Unsubscribe=One-Click", nil)
	if w.Code != 200 {
		u.t.Fatalf("退订 %d", w.Code)
	}
	return w.Body.String()
}

func (u *unsubShop) blocked(want ...string) {
	u.t.Helper()
	set, err := u.st.DoNotContactSet()
	if err != nil {
		u.t.Fatal(err)
	}
	if len(set) != len(want) {
		u.t.Fatalf("不发名单是 %v，应为 %v", set, want)
	}
	for _, e := range want {
		if !set[e] {
			u.t.Fatalf("不发名单是 %v，应为 %v", set, want)
		}
	}
}

// 名单里是抄送人，信改投给 TO：TO 点退订，退的是 TO；重复点、换了 TO 以后再点，都不影响别人。
func TestUnsubscribeRedirectedBlocksActualTO(t *testing.T) {
	u := newUnsubShop(t, "cc@shop.test", "to@shop.test", "cc@shop.test")
	u.sendFirst(u.cid)
	to, link := u.mail()
	if to != "to@shop.test" {
		t.Fatalf("信发给了 %q", to)
	}
	// 打开页面只确认，不退订；显示的是真正要退订的邮箱。
	if p := u.do("GET", link, "", nil).Body.String(); !strings.Contains(p, "at to@shop.test.") || strings.Contains(p, "cc@shop.test") {
		t.Fatalf("页面显示的邮箱不对：%s", p)
	}
	u.blocked()
	if p := u.oneClick(link); !strings.Contains(p, "to@shop.test") {
		t.Fatalf("结果页没写退订了谁：%s", p)
	}
	u.blocked("to@shop.test")
	// 抄送人这时已经补成新的 TO，重复提交不能把他也退订。
	u.oneClick(link)
	u.blocked("to@shop.test")
	if p := u.do("GET", link, "", nil).Body.String(); strings.Contains(p, "cc@shop.test") {
		t.Fatalf("换了 TO 后页面显示成别人：%s", p)
	}
	var logs int
	_ = u.conn.QueryRow(`SELECT COUNT(*) FROM system_logs WHERE message LIKE '%点了信里的退订链接%'`).Scan(&logs)
	if logs != 1 {
		t.Fatalf("重复点记了 %d 条日志", logs)
	}

	// 跟进和新一轮的第一封都不再给原来的 TO。
	u.sendFollowup(u.cid)
	if to, _ := u.mail(); to != "cc@shop.test" {
		t.Fatalf("跟进发给了 %q", to)
	}
	u.sendFirst(u.campaign("to@shop.test"))
	select {
	case m := <-u.mails:
		if strings.Contains(m, "to@shop.test") {
			t.Fatal("新一轮又发给了退订的人")
		}
	case <-time.After(300 * time.Millisecond): // 名单里就是他本人，不发也对
	}
}

// 首封发给旧 TO，跟进发给新 TO：同一行收件人，两封信各退各的。
func TestUnsubscribeFirstAndFollowupHaveOwnTarget(t *testing.T) {
	u := newUnsubShop(t, "cc@shop.test", "to@shop.test", "cc@shop.test", "boss@shop.test")
	u.sendFirst(u.cid)
	_, first := u.mail()
	boss, _ := u.st.GetContactByEmail("boss@shop.test")
	if err := u.st.SetContactAsTO(boss.ID); err != nil {
		t.Fatal(err)
	}
	u.sendFollowup(u.cid)
	to, second := u.mail()
	if to != "boss@shop.test" {
		t.Fatalf("跟进发给了 %q", to)
	}
	u.waitFollowupLogged()
	u.oneClick(first)
	u.blocked("to@shop.test")
	u.oneClick(second)
	u.blocked("to@shop.test", "boss@shop.test")
	u.oneClick(first)
	u.oneClick(second)
	u.blocked("to@shop.test", "boss@shop.test")
}

// 没有改投的普通收件人，客户库里没有他也一样。
func TestUnsubscribePlainRecipient(t *testing.T) {
	u := newUnsubShop(t, "plain@shop.test", "")
	u.sendFirst(u.cid)
	_, link := u.mail()
	u.oneClick(link)
	u.oneClick(link)
	u.blocked("plain@shop.test")
	u.sendFollowup(u.cid)
	u.sendFirst(u.campaign("plain@shop.test"))
	u.noMail()
}

// 发信后联系人改了邮箱：点旧信的链接，现在的邮箱也不再发。
func TestUnsubscribeAfterEmailChange(t *testing.T) {
	u := newUnsubShop(t, "old@shop.test", "old@shop.test")
	u.sendFirst(u.cid)
	_, link := u.mail()
	c, _ := u.st.GetContactByEmail("old@shop.test")
	c.Email = "new@shop.test"
	if err := u.st.UpdateContact(c.ID, c); err != nil {
		t.Fatal(err)
	}
	if p := u.do("GET", link, "", nil).Body.String(); !strings.Contains(p, "old@shop.test") || !strings.Contains(p, "new@shop.test") {
		t.Fatalf("页面没写全要退订的邮箱：%s", p)
	}
	u.oneClick(link)
	u.blocked("old@shop.test", "new@shop.test")
	u.sendFollowup(u.cid)
	u.sendFirst(u.campaign("old@shop.test"))
	u.sendFirst(u.campaign("new@shop.test"))
	u.noMail()
}

// 升级前寄出的信：链接只有 /u/<token>，没有新记录。第一次点时认定是谁，之后不再变。
func TestUnsubscribeOldLinkWithoutRecord(t *testing.T) {
	u := newUnsubShop(t, "cc@shop.test", "to@shop.test", "cc@shop.test")
	if _, err := u.conn.Exec(`UPDATE recipients SET status = 'sent', sent_at = datetime('now', '-1 day'), tracking_token = 'legacy', to_addr = 'to@shop.test', cc = 'cc@shop.test'`); err != nil {
		t.Fatal(err)
	}
	if p := u.do("GET", "/u/legacy", "", nil).Body.String(); !strings.Contains(p, "to@shop.test") {
		t.Fatalf("旧链接页面不对：%s", p)
	}
	u.oneClick("/u/legacy")
	u.oneClick("/u/legacy")
	u.blocked("to@shop.test")
	if p := u.do("GET", "/u/nobody", "", nil).Body.String(); !strings.Contains(p, "no longer valid") {
		t.Fatalf("不存在的链接：%s", p)
	}
}
