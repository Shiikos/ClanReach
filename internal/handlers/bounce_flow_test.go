package handlers

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"clanreach/config"
	"clanreach/internal/models"
	"clanreach/internal/services"
	"clanreach/internal/store"

	"net/http"
)

// oneMail 是只有一封信的假收件箱。
type oneMail struct {
	mail services.IncomingMail
	raw  string
}

func (o oneMail) State() (uint32, uint32) { return 1, 2 }
func (o oneMail) List(uint32) ([]services.IncomingMail, error) {
	m := o.mail
	m.UID = 1
	if m.Date.IsZero() {
		m.Date = time.Now().Add(time.Second)
	}
	return []services.IncomingMail{m}, nil
}
func (o oneMail) Raw(uint32, int) ([]byte, error) { return []byte(o.raw), nil }
func (o oneMail) Close()                          {}

// receive 让 1 号用户的收件箱收到一封信。
func receive(t *testing.T, st *store.Store, m services.IncomingMail, raw string) int {
	t.Helper()
	if err := st.SetIMAPPollState(1, 0); err != nil {
		t.Fatal(err)
	}
	p := services.NewReplyPoller(st, func(context.Context) (services.MailSession, error) { return oneMail{m, raw}, nil }, func() string { return "alex@shop.test" })
	p.Key = t.Name() + time.Now().String()
	n, err := p.Poll(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// mailSite 建好站点、管理员和他的发信邮箱（本机假服务器）。
func mailSite(t *testing.T) (*site, *http.Cookie, *store.Store, chan string) {
	t.Helper()
	s := newSite(t, &config.Config{BaseURL: "https://crm.example.com"})
	admin := s.setup()
	port, mails := fakeSMTP(t)
	if code, d := s.json("POST", "/api/mailbox", `{"from":"alex@shop.test","smtp_pass":"pw","smtp_host":"127.0.0.1","smtp_port":`+strconv.Itoa(port)+`,"smtp_security":"none"}`, admin); code != 200 {
		t.Fatalf("保存邮箱：%d %v", code, d)
	}
	for len(mails) > 0 { // 保存时的测试信
		<-mails
	}
	return s, admin, s.h.store.As(1), mails
}

func waitMail(t *testing.T, mails chan string) string {
	t.Helper()
	select {
	case m := <-mails:
		return m
	case <-time.After(15 * time.Second):
		t.Fatal("没收到信")
		return ""
	}
}

var sentIDRe = regexp.MustCompile(`(?m)^Message-ID: (<\S+>)`)

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal(what)
}

// 真的发第一封和跟进信，再让跟进信退回来：靠跟进信自己的编号对上，页面照退信显示。
func TestFollowupBounceIsMatched(t *testing.T) {
	old := services.MinSendIntervalMs
	services.MinSendIntervalMs = 1
	defer func() { services.MinSendIntervalMs = old }()
	s, admin, st, mails := mailSite(t)
	cid, _ := st.CreateCampaign("一轮", "Hi", "<p>hello</p>", true, "manual")
	_ = st.AddRecipient(cid, "buyer@store.test", "Amy", "tok-a")
	if err := st.SaveCampaignFollowups(cid, true, []models.CampaignFollowup{{Step: 1, DelayDays: 1, Condition: "unreplied", Subject: "Re: Hi", HTMLBody: "<p>x</p>", Status: "active"}}); err != nil {
		t.Fatal(err)
	}
	o, err := s.h.SendOptions(cid)
	if err != nil {
		t.Fatal(err)
	}
	list, _ := st.ListRecipients(cid)
	services.SendCampaignBatch(s.h.store, o.Mailer, o.BaseURL, 1, cid, "Hi", "<p>hello</p>", list)
	first := sentIDRe.FindStringSubmatch(waitMail(t, mails))[1]
	if _, err := st.DB().Exec(`UPDATE recipients SET sent_at = datetime('now', '-3 days')`); err != nil {
		t.Fatal(err)
	}
	sch := services.NewScheduler(s.h.store, o.Mailer, nil, o.BaseURL)
	sch.Resolve = s.h.SendOptions
	sch.Start()
	defer sch.Stop()
	follow := sentIDRe.FindStringSubmatch(waitMail(t, mails))[1]
	for _, id := range []string{first, follow} {
		eventually(t, "没记下编号 "+id, func() bool {
			m, ok, err := st.FindSentMail([]string{id})
			return err == nil && ok && m.RecipientID == list[0].ID && m.To == "buyer@store.test"
		})
	}

	raw := "From: MAILER-DAEMON@mx.test\r\nContent-Type: text/plain\r\n\r\n<buyer@store.test>:\n550 5.1.1 <b>no such user</b>\n\n--- Below this line is a copy of the message.\n\nMessage-ID: " + follow + "\n"
	if n := receive(t, st, services.IncomingMail{From: "mailer-daemon@mx.test"}, raw); n != 0 {
		t.Fatalf("退信存成了回信：%d", n)
	}
	w := s.do("GET", "/campaigns/"+strconv.FormatInt(cid, 10)+"?tab=people", "", with(admin))
	if b := w.Body.String(); w.Code != 200 || !strings.Contains(b, "地址无效") || !strings.Contains(b, "对方退信") || strings.Contains(b, "<b>no such") {
		t.Fatalf("详情页没显示退信，或没转义：%d", w.Code)
	}
	fs, _ := st.GetActiveFollowups()
	if left, err := st.GetEligibleRecipientsForFollowup(fs[0]); err != nil || len(left) != 0 {
		t.Fatalf("退信后还会跟进：%v %v", left, err)
	}
}
