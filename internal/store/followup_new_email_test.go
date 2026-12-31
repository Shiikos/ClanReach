package store

import (
	"bufio"
	"fmt"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"

	"clanreach/internal/models"
	"clanreach/internal/services"
)

// mailCatcher 是本机的假邮件服务器，把每封信的收件地址和内容送进通道。
func mailCatcher(t *testing.T) (*services.Mailer, <-chan [2]string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	out := make(chan [2]string, 10)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				fmt.Fprint(c, "220 x\r\n")
				var rcpt []string
				var body strings.Builder
				inData := false
				for sc := bufio.NewScanner(c); sc.Scan(); {
					l := sc.Text()
					switch u := strings.ToUpper(l); {
					case inData && l == ".":
						inData = false
						out <- [2]string{strings.Join(rcpt, ","), body.String()}
						fmt.Fprint(c, "250 ok\r\n")
					case inData:
						body.WriteString(l + "\n")
					case strings.HasPrefix(u, "RCPT TO:"):
						rcpt = append(rcpt, strings.Trim(strings.TrimSpace(l[8:]), "<>"))
						fmt.Fprint(c, "250 ok\r\n")
					case u == "DATA":
						inData = true
						fmt.Fprint(c, "354 go\r\n")
					case u == "QUIT":
						fmt.Fprint(c, "221 bye\r\n")
						return
					default:
						fmt.Fprint(c, "250 ok\r\n")
					}
				}
			}()
		}
	}()
	return services.NewMailer("127.0.0.1", ln.Addr().(*net.TCPAddr).Port, "", "", "me@example.com", services.SecurityNone, ""), out
}

func followupCampaign(t *testing.T, s *Store, emails ...string) int64 {
	t.Helper()
	cid, err := s.CreateCampaign("C", "S", "<p>b</p>", true, "manual")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range emails {
		if err := s.AddRecipient(cid, e, "Crystal Peterson", "tok-"+strings.ReplaceAll(e, "@", "-at-")); err != nil {
			t.Fatal(err)
		}
	}
	sentDaysAgo(t, s, cid, 4)
	if err := s.SaveCampaignFollowups(cid, true, []models.CampaignFollowup{
		{Step: 1, DelayDays: 3, Condition: models.FollowupConditionUnreplied, Subject: "f1", HTMLBody: "<p>Hi {名字},</p>", Status: "active"},
	}); err != nil {
		t.Fatal(err)
	}
	return cid
}

// 第一封发到旧邮箱，之后联系人改了邮箱：跟进信只发到新邮箱，发一封。
func TestFollowupGoesToNewEmail(t *testing.T) {
	s := newTestStore(t)
	c := oldEmailShop(t, s, "old@gmail.com")
	cid := followupCampaign(t, s, "old@gmail.com")
	changeEmail(t, s, c, "new@shop.com")

	m, mails := mailCatcher(t)
	sch := services.NewScheduler(s, m, nil, "http://x")
	sch.Start()
	defer sch.Stop()
	select {
	case got := <-mails:
		if got[0] != "new@shop.com" {
			t.Fatalf("跟进信发给了 %q", got[0])
		}
		if strings.Contains(got[1], "old@gmail.com") {
			t.Fatal("信里还有旧邮箱")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("跟进信没发出")
	}
	// 记下实际发给谁，而且不会再发第二封。
	for i := 0; ; i++ {
		var to string
		var logs int
		_ = s.db.QueryRow(`SELECT COALESCE(to_addr, '') FROM recipients WHERE campaign_id = ?`, cid).Scan(&to)
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM followup_logs WHERE status = 'sent'`).Scan(&logs)
		if to == "new@shop.com" && logs == 1 {
			break
		}
		if i > 100 {
			t.Fatalf("没记好：to=%q logs=%d", to, logs)
		}
		time.Sleep(20 * time.Millisecond)
	}
	fs, _ := s.GetActiveFollowups()
	if rs, _ := s.GetEligibleRecipientsForFollowup(fs[0]); len(rs) != 0 {
		t.Fatalf("还会再发：%+v", rs)
	}
}

func TestMailPlanUsesCurrentEmail(t *testing.T) {
	s := newTestStore(t)
	c := oldEmailShop(t, s, "old@gmail.com")
	changeEmail(t, s, c, "mid@shop.com")
	changeEmail(t, s, c, "new@shop.com")
	for _, e := range []string{"Old@gmail.com ", "mid@shop.com", "new@shop.com"} {
		if to, _, err := s.MailPlan(e); err != nil || to != "new@shop.com" {
			t.Fatalf("%s → %q %v", e, to, err)
		}
	}
	// 库里没有的人不变。
	if to, _, _ := s.MailPlan("who@else.com"); to != "who@else.com" {
		t.Fatalf("陌生邮箱被改成 %q", to)
	}
	// 客户库里没名字，沿用名单里的名字；不是同一个人就不沿用。
	r := models.Recipient{Email: "old@gmail.com", Name: "Crystal Peterson"}
	if got := services.AddressedAsTO(s, r, "new@shop.com"); got.Name != "Crystal Peterson" || got.Email != "new@shop.com" {
		t.Fatalf("%+v", got)
	}
	oldEmailShop(t, s, "other@else.com")
	if got := services.AddressedAsTO(s, r, "other@else.com"); got.Name != "" {
		t.Fatalf("用了别人的名字：%+v", got)
	}
	// 新邮箱退订了：不发，也不退回去发旧邮箱。
	if err := s.AddDoNotContact("new@shop.com", "test"); err != nil {
		t.Fatal(err)
	}
	if to, _, _ := s.MailPlan("old@gmail.com"); to != "" {
		t.Fatalf("退订了还发给 %q", to)
	}
	// 旧邮箱现在是别家的联系人：发给他本人。
	oldEmailShop(t, s, "old@gmail.com")
	if to, _, _ := s.MailPlan("old@gmail.com"); to != "old@gmail.com" {
		t.Fatalf("应发给现在用这个邮箱的人，得到 %q", to)
	}
}

func TestMailPlanOldEmailInStoreGroup(t *testing.T) {
	s := newTestStore(t)
	a := oldEmailShop(t, s, "to-old@gmail.com")
	b := oldEmailShop(t, s, "cc-old@gmail.com")
	if err := s.MoveContactToAccount(b.ID, a.AccountID); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAccountMailRoles(a.AccountID, "to-old@gmail.com", []string{"cc-old@gmail.com"}); err != nil {
		t.Fatal(err)
	}
	cid := followupCampaign(t, s, "to-old@gmail.com", "cc-old@gmail.com")
	changeEmail(t, s, a, "to@shop.com")
	changeEmail(t, s, b, "cc@shop.com")
	to, cc, err := s.MailPlan("cc-old@gmail.com")
	if err != nil || to != "to@shop.com" || !reflect.DeepEqual(cc, []string{"cc@shop.com"}) {
		t.Fatalf("%q %v %v", to, cc, err)
	}
	// 两行都发过第一封，跟进只由 TO 那一行发，店里不会收到两封。
	var toID, ccID int64
	_ = s.db.QueryRow(`SELECT id FROM recipients WHERE campaign_id = ? AND email LIKE 'to-%'`, cid).Scan(&toID)
	_ = s.db.QueryRow(`SELECT id FROM recipients WHERE campaign_id = ? AND email LIKE 'cc-%'`, cid).Scan(&ccID)
	for _, id := range []int64{toID, ccID} {
		if got := s.SameStoreFollowupOwner(cid, id, to); got != toID {
			t.Fatalf("行 %d 的负责行是 %d，应为 %d", id, got, toID)
		}
	}
	// 这一轮再有一行新邮箱，也算发过了。
	if err := s.AddRecipient(cid, "to@shop.com", "", "tok-new"); err != nil {
		t.Fatal(err)
	}
	var newID int64
	_ = s.db.QueryRow(`SELECT id FROM recipients WHERE email = 'to@shop.com'`).Scan(&newID)
	if o, _ := s.SameStoreFirstMailOwner(cid, newID, "to@shop.com", "to@shop.com"); o != toID {
		t.Fatalf("同一个人会收到两封第一封信：%d", o)
	}
}

// 用新邮箱回的外出自动回复，也能推迟发到旧邮箱那一轮的跟进。
func TestPostponeFollowupsFromNewEmail(t *testing.T) {
	s := newTestStore(t)
	c := oldEmailShop(t, s, "old@gmail.com")
	followupCampaign(t, s, "old@gmail.com", "other@else.com")
	changeEmail(t, s, c, "new@shop.com")
	if n, err := s.PostponeFollowups("new@shop.com", time.Now().Add(240*time.Hour)); err != nil || n != 1 {
		t.Fatalf("推迟了 %d 行 %v", n, err)
	}
	fs, _ := s.GetActiveFollowups()
	if rs, _ := s.GetEligibleRecipientsForFollowup(fs[0]); len(rs) != 1 || rs[0].Email != "other@else.com" {
		t.Fatalf("%+v", rs)
	}
}
