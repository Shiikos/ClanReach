package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"clanreach/internal/models"
	"clanreach/internal/services"
)

type boxMail struct {
	services.IncomingMail
	raw string
}

// rawBox 是假收件箱，信都是整封原文。
type rawBox struct {
	mails []boxMail
	reads int
}

func (b *rawBox) State() (uint32, uint32) { return 1, uint32(len(b.mails) + 1) }
func (b *rawBox) List(after uint32) (out []services.IncomingMail, err error) {
	for i, m := range b.mails {
		if m.UID = uint32(i + 1); m.UID > after {
			if m.Date.IsZero() {
				m.Date = time.Now().Add(time.Second)
			}
			out = append(out, m.IncomingMail)
		}
	}
	return out, nil
}
func (b *rawBox) Raw(uid uint32, limit int) ([]byte, error) {
	b.reads++
	raw := b.mails[uid-1].raw
	return []byte(raw[:min(limit, len(raw))]), nil
}
func (b *rawBox) Close() {}

// mailUser 建好 1 号用户和他的收信邮箱，返回以他身份工作的 Store。
func mailUser(t *testing.T, s *Store) *Store {
	t.Helper()
	for _, q := range []string{
		`INSERT INTO users (id, email, name, role, status, webauthn_handle, created_at) VALUES (1, 'me@us.test', 'Me', 'admin', 'active', x'01', 0)`,
		`INSERT INTO mailboxes (user_id, from_email, poll_validity) VALUES (1, 'me@us.test', 1)`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return s.As(1)
}

func pollBox(t *testing.T, s *Store, box *rawBox) int {
	t.Helper()
	return pollSession(t, s, box)
}

func pollSession(t *testing.T, s *Store, box services.MailSession) int {
	t.Helper()
	n, err := pollErr(t, s, box)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func pollErr(t *testing.T, s *Store, box services.MailSession) (int, error) {
	if j, ok := box.(*withJunk); ok {
		j.in = false // 每次重新登录都先打开收件箱
	}
	p := services.NewReplyPoller(s, func(context.Context) (services.MailSession, error) { return box, nil }, func() string { return "me@us.test" })
	p.Key = "imap.test|me"
	return p.Poll(t.Context())
}

// sentRow 加一位已经收到信的收件人，信的编号是 <名字@us.test>。
func sentRow(t *testing.T, s *Store, cid int64, email string, cc ...string) int64 {
	t.Helper()
	if err := s.AddRecipient(cid, email, "", services.NewTrackingToken()); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := s.db.QueryRow(`SELECT MAX(id) FROM recipients`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(s.MarkRecipientSent(id), s.SetRecipientEnvelope(id, email, cc),
		s.RecordSentMail(id, services.SentFirst, "<"+strings.Split(email, "@")[0]+"@us.test>", email, cc)); err != nil {
		t.Fatal(err)
	}
	return id
}

func statusOf(t *testing.T, s *Store, id int64) string {
	t.Helper()
	r, err := s.GetRecipientByID(id)
	if err != nil {
		t.Fatal(err)
	}
	return r.Status
}

func bounceMail(messageID, addr, action, status string) boxMail {
	return boxMail{services.IncomingMail{From: "mailer-daemon@mx.test", Subject: "Undelivered"}, strings.ReplaceAll(fmt.Sprintf(`From: mailer-daemon@mx.test
Content-Type: multipart/report; report-type=delivery-status; boundary=b

--b
Content-Type: message/delivery-status

Reporting-MTA: dns; mx.test

Final-Recipient: rfc822; %s
Action: %s
Status: %s
Diagnostic-Code: smtp; 550 no such user

--b
Content-Type: text/rfc822-headers

Message-ID: %s

--b--
`, addr, action, status, messageID), "\n", "\r\n")}
}

func newRound(t *testing.T, s *Store, name string) int64 {
	t.Helper()
	cid, err := s.CreateCampaign(name, "hello", "<p>x</p>", true, "manual")
	if err != nil {
		t.Fatal(err)
	}
	return cid
}

func TestBounceNoticeMarksRecipient(t *testing.T) {
	s := mailUser(t, newTestStore(t))
	cid := newRound(t, s, "一")
	gone, delayed, replied, forged := sentRow(t, s, cid, "gone@a.test"), sentRow(t, s, cid, "delayed@b.test"), sentRow(t, s, cid, "replied@c.test"), sentRow(t, s, cid, "other@d.test")
	ccRow := sentRow(t, s, cid, "to@e.test", "cc@e.test")
	byAddr := sentRow(t, s, cid, "rewritten@f.test")
	fol := sentRow(t, s, cid, "follow@g.test")
	if err := s.RecordSentMail(fol, services.SentFollowup, "<f2@us.test>", "follow@g.test", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MarkRecipientReplied("replied@c.test", time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	box := &rawBox{mails: []boxMail{
		bounceMail("<GONE@us.test>", "gone@a.test", "failed", "5.1.1"),
		bounceMail("<delayed@us.test>", "delayed@b.test", "delayed", "4.4.1"),
		bounceMail("<replied@us.test>", "replied@c.test", "failed", "5.1.1"),
		bounceMail("<fake@evil.test>", "never-sent@d.test", "failed", "5.1.1"),
		bounceMail("<to@us.test>", "cc@e.test", "failed", "5.1.1"),
		bounceMail("<changed-by-server@mx.test>", "rewritten@f.test", "failed", "5.1.1"),
		bounceMail("<f2@us.test>", "follow@g.test", "failed", "5.1.1"),
	}}
	if n := pollBox(t, s, box); n != 0 {
		t.Fatalf("退信不能存成客户回信，存了 %d 封", n)
	}
	for name, c := range map[string]struct {
		id   int64
		want string
	}{"永久失败": {gone, "bounced"}, "延迟": {delayed, "sent"}, "已回复": {replied, "replied"}, "对不上": {forged, "sent"},
		"抄送人退信": {ccRow, "sent"}, "编号被改、按地址": {byAddr, "bounced"}, "跟进信": {fol, "bounced"}} {
		if got := statusOf(t, s, c.id); got != c.want {
			t.Errorf("%s: %s，应为 %s", name, got, c.want)
		}
	}
	if dnc, _ := s.IsDoNotContact("cc@e.test"); !dnc {
		t.Error("退信的抄送人以后不该再抄送")
	}
	if set, err := s.BouncedEmailSet(); err != nil || !set["gone@a.test"] || set["to@e.test"] || set["delayed@b.test"] || set["never-sent@d.test"] {
		t.Errorf("退信地址 %v %v", set, err)
	}
	st, err := s.GetCampaignStats(cid)
	if err != nil || st.Bounced != 3 || st.Replied != 1 {
		t.Errorf("统计 %+v %v", st, err)
	}
	r, _ := s.GetRecipientByID(gone)
	if !strings.Contains(r.LastError, "no such user") {
		t.Errorf("原因没记下：%q", r.LastError)
	}
	// 重启后又读到同一批，结果不变。
	if _, err := s.db.Exec(`UPDATE mailboxes SET poll_uid = 0`); err != nil {
		t.Fatal(err)
	}
	pollBox(t, s, box)
	if again, _ := s.GetCampaignStats(cid); again != st {
		t.Errorf("处理第二遍后统计变了：%+v", again)
	}
}

// 退信以后，这个地址在别的轮次里也不再跟进、不再发；没退信的照常。
func TestBounceNoticeStopsOtherSends(t *testing.T) {
	s := mailUser(t, newTestStore(t))
	one, two := newRound(t, s, "一"), newRound(t, s, "二")
	sentRow(t, s, one, "gone@a.test")
	old := sentRow(t, s, two, "gone2@a.test")
	if _, err := s.db.Exec(`UPDATE recipients SET email = 'gone@a.test', to_addr = 'gone@a.test' WHERE id = ?`, old); err != nil {
		t.Fatal(err)
	}
	pollBox(t, s, &rawBox{mails: []boxMail{bounceMail("<gone@us.test>", "gone@a.test", "failed", "5.1.1")}})
	if got := statusOf(t, s, old); got != "sent" {
		t.Fatalf("另一轮的信没退，状态不该变：%s", got)
	}
	r, _ := s.GetRecipientByID(old)
	if _, skip, err := services.PlanEnvelope(s, *r); err != nil || !skip {
		t.Fatalf("退过信的地址不能再发：%v %v", skip, err)
	}
	if _, skip, err := services.PlanEnvelope(s, models.Recipient{Email: "fine@a.test"}); err != nil || skip {
		t.Fatalf("没退信的不受影响：%v %v", skip, err)
	}
	// 读不出来时不能当成可以发。
	if _, err := s.db.Exec(`ALTER TABLE bounced_addresses RENAME TO x`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := services.PlanEnvelope(s, models.Recipient{Email: "fine@a.test"}); err == nil {
		t.Fatal("读退信记录出错时应该报错")
	}
}

// 名单里是抄送人、信发给 TO：TO 退信后由抄送人补上，抄送人自己不算退过信。
func TestBounceOfTOPromotesCC(t *testing.T) {
	s := mailUser(t, newTestStore(t))
	to, cc := oldEmailShop(t, s, "to@shop.test"), oldEmailShop(t, s, "cc@shop.test")
	if err := errors.Join(s.MoveContactToAccount(cc.ID, to.AccountID), s.SetAccountMailRoles(to.AccountID, "to@shop.test", []string{"cc@shop.test"})); err != nil {
		t.Fatal(err)
	}
	cid := newRound(t, s, "一")
	id := sentRow(t, s, cid, "cc@shop.test")
	if err := errors.Join(s.SetRecipientEnvelope(id, "to@shop.test", []string{"cc@shop.test"}),
		s.RecordSentMail(id, services.SentFirst, "<real@us.test>", "to@shop.test", []string{"cc@shop.test"})); err != nil {
		t.Fatal(err)
	}
	pollBox(t, s, &rawBox{mails: []boxMail{bounceMail("<real@us.test>", "to@shop.test", "failed", "5.1.1")}})
	if got := statusOf(t, s, id); got != "bounced" {
		t.Fatal(got)
	}
	if now, _, err := s.MailPlan("cc@shop.test"); err != nil || now != "cc@shop.test" {
		t.Fatalf("以后应发给 cc@shop.test，实际 %q %v", now, err)
	}
}

// 写库失败时进度不前移，恢复后能补上。
func TestBounceNoticeRetriesAfterDBError(t *testing.T) {
	s := mailUser(t, newTestStore(t))
	id := sentRow(t, s, newRound(t, s, "一"), "gone@a.test")
	if _, err := s.db.Exec(`CREATE TRIGGER broken BEFORE INSERT ON bounced_addresses BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	box := &rawBox{mails: []boxMail{bounceMail("<gone@us.test>", "gone@a.test", "failed", "5.1.1")}}
	p := services.NewReplyPoller(s, func(context.Context) (services.MailSession, error) { return box, nil }, func() string { return "" })
	if _, err := p.Poll(t.Context()); err == nil {
		t.Fatal("应该报错")
	}
	if got := statusOf(t, s, id); got != "sent" {
		t.Fatalf("没记全就不该改状态：%s", got)
	}
	if _, err := s.db.Exec(`DROP TRIGGER broken`); err != nil {
		t.Fatal(err)
	}
	pollBox(t, s, box)
	if got := statusOf(t, s, id); got != "bounced" {
		t.Fatal(got)
	}
}
