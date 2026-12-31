package store

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"clanreach/internal/models"
	"clanreach/internal/services"
)

// withJunk 是有垃圾箱的假邮箱。
type withJunk struct {
	*rawBox
	junk *rawBox
	in   bool
	err  error
}

func (b *withJunk) cur() *rawBox {
	if b.in {
		return b.junk
	}
	return b.rawBox
}
func (b *withJunk) OpenJunk() (string, error) {
	if b.err != nil {
		return "", b.err
	}
	b.in = true
	return "Junk", nil
}
func (b *withJunk) State() (uint32, uint32) { return b.cur().State() }
func (b *withJunk) List(after uint32) ([]services.IncomingMail, error) {
	return b.cur().List(after)
}
func (b *withJunk) Raw(uid uint32, limit int) ([]byte, error) { return b.cur().Raw(uid, limit) }

func textMail(from, inReplyTo, body string) boxMail {
	return boxMail{services.IncomingMail{From: from, InReplyTo: inReplyTo, MessageID: "<" + strings.ReplaceAll(from, "@", ".") + body[:2] + "@their.test>", Subject: "Re: Hi"},
		"Content-Type: text/plain; charset=utf-8\r\n\r\n" + body}
}

func shop(t *testing.T, s *Store, name, website string, emails ...string) int64 {
	t.Helper()
	id, err := s.CreateAccount(&models.Account{DisplayName: name, Website: website})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range emails {
		if _, _, err := s.UpsertContactFields(e, id, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func dnc(t *testing.T, s *Store, e string) bool {
	t.Helper()
	b, err := s.IsDoNotContact(e)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// 换了邮箱回的信算原来那家店的：停跟进、记到那家店名下；以后他不带引用另写一封也认得。
func TestReplyFromAnotherAddress(t *testing.T) {
	s := mailUser(t, newTestStore(t))
	aid := shop(t, s, "Amy 的店", "", "buyer@store.test")
	cid := newRound(t, s, "一轮")
	id := sentRow(t, s, cid, "buyer@store.test")
	before := contactScore(t, s, "buyer@store.test")

	box := &rawBox{mails: []boxMail{textMail("amy@gmail.com", "<BUYER@us.test>", "Please send prices")}}
	if n := pollBox(t, s, box); n != 1 {
		t.Fatalf("应存 1 封，实际 %d", n)
	}
	if got := statusOf(t, s, id); got != "replied" {
		t.Fatalf("状态 %s", got)
	}
	if got := contactScore(t, s, "buyer@store.test"); got != before+ReplyScore {
		t.Fatalf("意向分 %d，原来 %d", got, before)
	}
	list, err := s.ListInboundReplies(10)
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	r := list[0]
	if r.AsEmail != "buyer@store.test" || r.ContactEmail != "amy@gmail.com" || r.AccountID != aid || r.RecipientID != id || r.InJunk {
		t.Fatalf("%+v", r)
	}
	if ev, err := s.AccountEvents(aid, 20); err != nil || !slices.ContainsFunc(ev, func(e AccountEvent) bool { return strings.Contains(e.What, "收到了回信") }) {
		t.Fatalf("客户详情里没有这封回信：%v %v", ev, err)
	}
	sum, err := s.CampaignReplySummaries()
	if err != nil || sum[cid].Replied != 1 {
		t.Fatalf("%v %v", sum, err)
	}
	stores, err := s.RepliedStores(nil, time.Time{})
	if err != nil || len(stores) != 1 || stores[0].Name != "Amy 的店" {
		t.Fatalf("%v %v", stores, err)
	}

	// 我们在系统里回了他；他接着回要退订，两个邮箱都退订。
	if err := s.RecordInboundAnswer(r.ID, "ok", "<ans1@us.test>", "amy@gmail.com", nil, nil); err != nil {
		t.Fatal(err)
	}
	box.mails = append(box.mails, textMail("amy@gmail.com", "", "One more question"), textMail("amy@gmail.com", "<ans1@us.test>", "Unsubscribe me"))
	if n := pollBox(t, s, box); n != 2 {
		t.Fatalf("应再存 2 封，实际 %d", n)
	}
	list, _ = s.ListInboundReplies(10)
	for _, r := range list {
		if r.AsEmail != "buyer@store.test" {
			t.Fatalf("%+v", r)
		}
	}
	if !dnc(t, s, "amy@gmail.com") || !dnc(t, s, "buyer@store.test") {
		t.Fatal("两个邮箱都要退订")
	}
}

// 信上本来就有的人（TO、抄送、改过邮箱的本人）回信，和以前一样，不算另一个邮箱。
func TestThreadReplyFromPeopleOnTheMail(t *testing.T) {
	s := mailUser(t, newTestStore(t))
	id := sentRow(t, s, newRound(t, s, "一轮"), "buyer@store.test", "boss@store.test")
	box := &rawBox{mails: []boxMail{textMail("boss@store.test", "<buyer@us.test>", "Unsubscribe me please")}}
	if n := pollBox(t, s, box); n != 1 {
		t.Fatal(n)
	}
	list, _ := s.ListInboundReplies(10)
	if list[0].AsEmail != "" {
		t.Fatalf("%+v", list[0])
	}
	if !dnc(t, s, "boss@store.test") || dnc(t, s, "buyer@store.test") {
		t.Fatal("抄送人退订只退他自己")
	}
	if got := statusOf(t, s, id); got != "sent" {
		t.Fatal(got)
	}
}

// 换邮箱的外出回复只推迟跟进；明确拒绝停跟进、不加分。
func TestOtherAddressOutOfOfficeAndNotInterested(t *testing.T) {
	s := mailUser(t, newTestStore(t))
	cid := newRound(t, s, "一轮")
	a, b := sentRow(t, s, cid, "a@shop.test"), sentRow(t, s, cid, "b@shop2.test")
	pollBox(t, s, &rawBox{mails: []boxMail{
		textMail("desk@gmail.com", "<a@us.test>", "I am out of the office until next week."),
		textMail("x@gmail.com", "<b@us.test>", "Not interested, thanks."),
	}})
	if got := statusOf(t, s, a); got != "sent" {
		t.Fatalf("外出回复不算回复：%s", got)
	}
	var until any
	if err := s.db.QueryRow(`SELECT followup_not_before FROM recipients WHERE id = ?`, a).Scan(&until); err != nil || until == nil {
		t.Fatalf("没推迟：%v %v", until, err)
	}
	if got := statusOf(t, s, b); got != "replied" {
		t.Fatal(got)
	}
}

// 退过信或结果不明的，收到对话里的回信就说明信到了：改成已回复，不会再重发。
func TestThreadReplyFixesBouncedAndUnknown(t *testing.T) {
	s := mailUser(t, newTestStore(t))
	cid := newRound(t, s, "一轮")
	a, b := sentRow(t, s, cid, "a@shop.test"), sentRow(t, s, cid, "b@shop2.test")
	if _, err := s.RecordBounce(services.SentMail{RecipientID: a, Kind: services.SentFirst, To: "a@shop.test"}, "a@shop.test", "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE recipients SET status = 'failed', sent_at = NULL WHERE id = ?`, b); err != nil {
		t.Fatal(err)
	}
	pollBox(t, s, &rawBox{mails: []boxMail{textMail("a@shop.test", "<a@us.test>", "Yes send prices"), textMail("other@gmail.com", "<b@us.test>", "Yes send prices")}})
	for _, id := range []int64{a, b} {
		r, err := s.GetRecipientByID(id)
		if err != nil || r.Status != "replied" || r.SentAt == nil {
			t.Fatalf("%+v %v", r, err)
		}
	}
	if bounced, err := s.IsBouncedAddress("a@shop.test"); err != nil || bounced {
		t.Fatal("本人回信了，地址是好的", err)
	}
}

// 自己人回复全部、看不懂的退信、不相干的私人邮件、群发通知都不存。
func TestUnrelatedMailIsNotStored(t *testing.T) {
	s := mailUser(t, newTestStore(t))
	id := sentRow(t, s, newRound(t, s, "一轮"), "buyer@store.test")
	bulk := textMail("news@store.test", "", "Our newsletter")
	bulk.Bulk = true
	box := &rawBox{mails: []boxMail{
		textMail("colleague@us.test", "<buyer@us.test>", "FYI, please handle"),
		textMail("friend@gmail.com", "<else@gmail.com>", "Dinner tonight?"),
		textMail("someone@elsewhere.test", "", "Private matter"),
		bulk,
	}}
	if n := pollBox(t, s, box); n != 0 || box.reads != 0 {
		t.Fatalf("存了 %d 封，读了 %d 封正文", n, box.reads)
	}
	box.mails = append(box.mails, textMail("postmaster@mx.test", "<buyer@us.test>", "We could not understand your message"))
	if n := pollBox(t, s, box); n != 0 {
		t.Fatal(n)
	}
	if n, _ := s.CountPossibleReplies(); n != 0 || statusOf(t, s, id) != "sent" {
		t.Fatalf("%d %s", n, statusOf(t, s, id))
	}
	for _, table := range []string{"inbound_replies", "possible_replies"} {
		var n int
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n)
		if n != 0 {
			t.Fatalf("%s 里有 %d 条", table, n)
		}
	}
}

// 只有公司域名一样的，等确认，状态不变；免费邮箱域名不算；别人看不到。
func TestPossibleReplyWaitsForUser(t *testing.T) {
	s := mailUser(t, newTestStore(t))
	shop(t, s, "网店", "https://www.websiteonly.test/", "owner@gmail.com")
	cid := newRound(t, s, "一轮")
	id := sentRow(t, s, cid, "buyer@store.test")
	sentRow(t, s, cid, "owner@gmail.com")
	m := textMail("sales@store.test", "", "Do you have a catalog?")
	box := &rawBox{mails: []boxMail{m, textMail("stranger@gmail.com", "", "Hello there"), textMail("info@websiteonly.test", "", "Prices please"), m}}
	if n := pollBox(t, s, box); n != 0 {
		t.Fatal(n)
	}
	list, err := s.ListPossibleReplies()
	if err != nil || len(list) != 2 {
		t.Fatalf("应有 2 封（同一封只存一次）：%+v %v", list, err)
	}
	if list[0].AsEmail != "owner@gmail.com" && list[1].AsEmail != "owner@gmail.com" {
		t.Fatalf("网站域名没认出来：%+v", list)
	}
	if got := statusOf(t, s, id); got != "sent" {
		t.Fatalf("没确认前不能改状态：%s", got)
	}
	if other, _ := s.As(2).ListPossibleReplies(); len(other) != 0 {
		t.Fatal("别人看得到")
	}
	if _, err := s.As(2).GetPossibleReply(list[0].ID); err == nil {
		t.Fatal("别人打得开")
	}
	for _, p := range list {
		if err := s.FinishPossibleReply(p.ID, false); err != nil {
			t.Fatal(err)
		}
	}
	var left int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM possible_replies WHERE body <> '' OR subject <> '' OR from_name <> ''`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("否认后内容没清空：%d %v", left, err)
	}
	box.mails = append(box.mails, m)
	pollBox(t, s, box)
	if n, _ := s.CountPossibleReplies(); n != 0 {
		t.Fatal("否认过的同一封信又出现了")
	}
}

// 垃圾箱：第一次从现在开始；只收对得上的；同一封挪回收件箱不重复；收件箱进度不受影响。
func TestJunkFolder(t *testing.T) {
	s := mailUser(t, newTestStore(t))
	cid := newRound(t, s, "一轮")
	sentRow(t, s, cid, "old@shop.test")
	id := sentRow(t, s, cid, "buyer@store.test")
	junk := &rawBox{mails: []boxMail{textMail("old@shop.test", "<old@us.test>", "Old mail in junk")}}
	inbox := &rawBox{}
	poll := func() int { return pollSession(t, s, &withJunk{rawBox: inbox, junk: junk}) }
	if n := poll(); n != 0 {
		t.Fatalf("垃圾箱里的旧信被处理了：%d", n)
	}
	moved := textMail("buyer@store.test", "<buyer@us.test>", "Yes send prices")
	junk.mails = append(junk.mails, moved, textMail("sales@store.test", "", "Buy our stuff"), bounceMail("<none@else.test>", "old@shop.test", "failed", "5.1.1"))
	if n := poll(); n != 1 {
		t.Fatalf("应收 1 封，实际 %d", n)
	}
	list, _ := s.ListInboundReplies(10)
	if len(list) != 1 || !list[0].InJunk || statusOf(t, s, id) != "replied" {
		t.Fatalf("%+v", list)
	}
	if n, _ := s.CountPossibleReplies(); n != 0 {
		t.Fatal("垃圾箱里对不上的信不该存")
	}
	if b, _ := s.IsBouncedAddress("old@shop.test"); b {
		t.Fatal("垃圾箱里编号对不上的退信不能信")
	}
	inbox.mails = append(inbox.mails, moved)
	if n := poll(); n != 0 {
		t.Fatalf("挪回收件箱又存了一遍：%d", n)
	}
	if _, uid, _ := s.GetIMAPPollState(); uid != 1 {
		t.Fatalf("收件箱进度 %d", uid)
	}
	key := "imap.test|me"
	if _, uid, _ := s.GetFolderState(key, "Junk"); uid != 4 {
		t.Fatalf("垃圾箱进度 %d", uid)
	}
	// 收回邮箱后进度清掉，再分配时不会回头处理中间的信。
	if err := s.ClearMailbox(1); err != nil {
		t.Fatal(err)
	}
	if v, uid, _ := s.GetFolderState(key, "Junk"); v != 0 || uid != 0 {
		t.Fatal(v, uid)
	}
}

func TestFolderErrorLoggedOnce(t *testing.T) {
	s := mailUser(t, newTestStore(t))
	box := &withJunk{rawBox: &rawBox{}, junk: &rawBox{}, err: errors.New("no access")}
	count := func() (n int) {
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM system_logs WHERE message LIKE '%垃圾箱%'`).Scan(&n)
		return
	}
	for range 3 {
		pollSession(t, s, box)
	}
	if n := count(); n != 1 {
		t.Fatalf("记了 %d 条", n)
	}
	box.err = nil
	pollSession(t, s, box)
	box.in, box.err = false, errors.New("no access")
	pollSession(t, s, box)
	if n := count(); n != 2 {
		t.Fatalf("恢复后再坏应再记一条，实际 %d", n)
	}
}

// 退订写不进数据库时报错、进度不动，下次重来；不会信存下了、名单却没加上。
func TestReplyRetriesWhenDatabaseFails(t *testing.T) {
	s := mailUser(t, newTestStore(t))
	sentRow(t, s, newRound(t, s, "一轮"), "buyer@store.test")
	box := &rawBox{mails: []boxMail{textMail("amy@gmail.com", "<buyer@us.test>", "Unsubscribe me")}}
	if _, err := s.db.Exec(`CREATE TRIGGER broken BEFORE INSERT ON do_not_contact BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := pollErr(t, s, box); err == nil {
		t.Fatal("应该报错")
	}
	if list, _ := s.ListInboundReplies(10); len(list) != 0 {
		t.Fatal("没处理完就存下了")
	}
	if _, err := s.db.Exec(`DROP TRIGGER broken`); err != nil {
		t.Fatal(err)
	}
	if n := pollBox(t, s, box); n != 1 || !dnc(t, s, "buyer@store.test") || !dnc(t, s, "amy@gmail.com") {
		t.Fatalf("重来以后应处理好：%d", n)
	}
}
