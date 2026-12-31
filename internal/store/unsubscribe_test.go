package store

import (
	"context"
	"testing"
	"time"

	"clanreach/internal/services"
)

// oneReply 是只有一封新回信的假收件箱。
type oneReply struct{ from, body string }

func (o oneReply) State() (uint32, uint32) { return 1, 2 }
func (o oneReply) List(uint32) ([]services.IncomingMail, error) {
	return []services.IncomingMail{{UID: 1, Date: time.Now(), From: o.from, Subject: "Re: hello"}}, nil
}
func (o oneReply) Raw(uint32, int) ([]byte, error) {
	return []byte("Content-Type: text/plain\r\n\r\n" + o.body), nil
}
func (o oneReply) Close() {}

func pollUnsubReply(t *testing.T, s *Store, from string) {
	t.Helper()
	// 收信进度记在这个人的邮箱上。
	for _, q := range []string{
		`INSERT INTO users (id, email, name, role, status, webauthn_handle, created_at) VALUES (1, 'me@example.com', 'Me', 'admin', 'active', x'01', 0)`,
		`INSERT INTO mailboxes (user_id, poll_validity) VALUES (1, 1)`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	p := services.NewReplyPoller(s.As(1), func(context.Context) (services.MailSession, error) {
		return oneReply{from, "Please unsubscribe me."}, nil
	}, func() string { return "me@example.com" })
	if n, err := p.Poll(t.Context()); err != nil || n != 1 {
		t.Fatalf("%s 的回信没收进来：%d %v", from, n, err)
	}
}

func wantBlocked(t *testing.T, s *Store, want ...string) {
	t.Helper()
	set, err := s.DoNotContactSet()
	if err != nil || len(set) != len(want) {
		t.Fatalf("不发名单是 %v，应为 %v（%v）", set, want, err)
	}
	for _, e := range want {
		if !set[e] {
			t.Fatalf("不发名单是 %v，应为 %v", set, want)
		}
	}
}

// 名单里是抄送人、信改投给 TO：谁回信要求退订就退谁。
func TestReplyUnsubscribeBlocksSender(t *testing.T) {
	for _, from := range []string{"to@shop.com", "cc@shop.com"} {
		s := newTestStore(t)
		to, cc := oldEmailShop(t, s, "to@shop.com"), oldEmailShop(t, s, "cc@shop.com")
		if err := s.MoveContactToAccount(cc.ID, to.AccountID); err != nil {
			t.Fatal(err)
		}
		if err := s.SetAccountMailRoles(to.AccountID, "to@shop.com", []string{"cc@shop.com"}); err != nil {
			t.Fatal(err)
		}
		_, rid := oldEmailSend(t, s, "cc@shop.com", "sent")
		if err := s.SetRecipientEnvelope(rid, "to@shop.com", []string{"cc@shop.com"}); err != nil {
			t.Fatal(err)
		}
		pollUnsubReply(t, s, from)
		wantBlocked(t, s, from)
	}
}

// 改投的 TO 后来不参与这家店的群发、行里的 to_addr 也换成了别人，他回信退订仍然有效。
func TestReplyUnsubscribeFromFormerTO(t *testing.T) {
	for _, linked := range []bool{false, true} {
		s := newTestStore(t)
		oldEmailShop(t, s, "cc@shop.com")
		_, rid := oldEmailSend(t, s, "cc@shop.com", "sent")
		to := "former@shop.com"
		if linked {
			if _, err := s.UnsubscribeCode(rid, to, "code"); err != nil {
				t.Fatal(err)
			}
			to = "now@shop.com"
		}
		if err := s.SetRecipientEnvelope(rid, to, []string{"cc@shop.com"}); err != nil {
			t.Fatal(err)
		}
		pollUnsubReply(t, s, "former@shop.com")
		wantBlocked(t, s, "former@shop.com")
	}
}

// 从旧邮箱回信要求退订：现在的邮箱也不再发。
func TestReplyUnsubscribeFromOldEmail(t *testing.T) {
	s := newTestStore(t)
	c := oldEmailShop(t, s, "old@shop.com")
	oldEmailSend(t, s, "old@shop.com", "sent")
	changeEmail(t, s, c, "new@shop.com")
	pollUnsubReply(t, s, "old@shop.com")
	wantBlocked(t, s, "old@shop.com", "new@shop.com")
	if to, _, _ := s.MailPlan("old@shop.com"); to != "" {
		t.Fatalf("还会发给 %q", to)
	}
}

// 退订的人不在群发组里，行里的 to_addr 又是别人：也不能发给他。
func TestMailPlanSkipsUnsubscribedOutsideGroup(t *testing.T) {
	s := newTestStore(t)
	oldEmailShop(t, s, "solo@shop.com")
	if err := s.AddDoNotContact("solo@shop.com", "test"); err != nil {
		t.Fatal(err)
	}
	if to, _, err := s.MailPlan("solo@shop.com"); err != nil || to != "" {
		t.Fatalf("还会发给 %q %v", to, err)
	}
}
