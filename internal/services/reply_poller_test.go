package services

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"clanreach/internal/models"
)

type fakeMail struct {
	IncomingMail
	body string
	raw  string // 整封原文；空 = 只有 body 的纯文本信
}

// fakeBox 是假的收件箱：不连任何邮箱。
type fakeBox struct {
	validity uint32
	mails    []fakeMail
	bodies   []uint32 // 读过正文的信
	bodyErr  error
}

func (b *fakeBox) State() (uint32, uint32) {
	next := uint32(1)
	for _, m := range b.mails {
		next = max(next, m.UID+1)
	}
	return b.validity, next
}
func (b *fakeBox) List(after uint32) (out []IncomingMail, err error) {
	for _, m := range b.mails {
		if m.UID > after {
			out = append(out, m.IncomingMail)
		}
	}
	return out, nil
}
func (b *fakeBox) Raw(uid uint32, limit int) ([]byte, error) {
	if b.bodyErr != nil {
		return nil, b.bodyErr
	}
	b.bodies = append(b.bodies, uid)
	for _, m := range b.mails {
		if m.UID == uid {
			raw := m.raw
			if raw == "" {
				raw = "Content-Type: text/plain; charset=utf-8\r\n\r\n" + m.body
			}
			return []byte(raw[:min(len(raw), limit)]), nil
		}
	}
	return nil, errors.New("没有这封信")
}
func (b *fakeBox) Close() {}

func testPoller(st ReplyStore, box *fakeBox, account string) *ReplyPoller {
	return NewReplyPoller(st, func(context.Context) (MailSession, error) { return box, nil }, func() string { return account })
}

type fakeReplyStore struct {
	validity, lastUID uint32
	known             map[string]int64 // 有活动收件人的地址 -> recipient id
	saved             map[int64]models.InboundReply
	replied           []string
	logs              []string
	dnc               []string
	postponed         map[string]time.Time
	stopped           []string
	readIDs           []int64
	BounceStore       // 只有退信的测试才用
	noThreads
}

// noThreads：对话一律对不上。对话匹配在 store 包里连着真的库测。
type noThreads struct{ folderErrs []string }

func (*noThreads) IsOurAddress(string) (bool, error) { return false, nil }
func (*noThreads) FindReplyThread([]string, string) (ReplyThread, bool, error) {
	return ReplyThread{}, false, nil
}
func (*noThreads) FindKnownReplier(string) (ReplyThread, bool, error) {
	return ReplyThread{}, false, nil
}
func (*noThreads) FindPossibleSender(string, time.Time) (ReplyThread, bool, error) {
	return ReplyThread{}, false, nil
}
func (*noThreads) SeenPossibleReply(models.InboundReply) (bool, error)   { return false, nil }
func (*noThreads) SaveInboundAttachments(int64, []InboundFile) error     { return nil }
func (*noThreads) SavePossibleReply(models.InboundReply) (bool, error)   { return false, nil }
func (*noThreads) MarkThreadReplied(int64, string, string) (bool, error) { return false, nil }
func (*noThreads) PostponeThread(int64, time.Time) (bool, error)         { return false, nil }
func (*noThreads) GetFolderState(string, string) (uint32, uint32, error) { return 0, 0, nil }
func (*noThreads) SetFolderState(string, string, uint32, uint32) error   { return nil }
func (n *noThreads) SetFolderError(_, _, msg string) (bool, error) {
	n.folderErrs = append(n.folderErrs, msg)
	return msg != "", nil
}

func (s *fakeReplyStore) SeenInboundReply(r models.InboundReply) (bool, error) {
	_, ok := s.saved[r.SourceID]
	return ok, nil
}

func (s *fakeReplyStore) AddDoNotContact(email, reason string) error {
	s.dnc = append(s.dnc, email)
	return nil
}
func (s *fakeReplyStore) PostponeFollowups(email string, until time.Time) (int64, error) {
	if s.postponed == nil {
		s.postponed = map[string]time.Time{}
	}
	s.postponed[email] = until
	return 1, nil
}
func (s *fakeReplyStore) StopFollowupsForEmail(email string, at time.Time) (int64, error) {
	s.stopped = append(s.stopped, email)
	return 1, nil
}
func (s *fakeReplyStore) MarkInboundReplyReadBySource(id int64) error {
	s.readIDs = append(s.readIDs, id)
	return nil
}

func (s *fakeReplyStore) GetIMAPPollState() (uint32, uint32, error) {
	return s.validity, s.lastUID, nil
}
func (s *fakeReplyStore) SetIMAPPollState(v, uid uint32) error {
	s.validity, s.lastUID = v, uid
	return nil
}
func (s *fakeReplyStore) AddSystemLog(l, src, m string) error { s.logs = append(s.logs, m); return nil }
func (s *fakeReplyStore) FindRecipientForReply(email string, at time.Time) (int64, int64, bool, error) {
	id, ok := s.known[email]
	return id, 7, ok, nil
}
func (s *fakeReplyStore) MarkRecipientReplied(email string, at time.Time) (int64, error) {
	s.replied = append(s.replied, email)
	return 1, nil
}
func (s *fakeReplyStore) SaveInboundReply(r models.InboundReply) (bool, error) {
	if _, ok := s.saved[r.SourceID]; ok {
		return false, nil
	}
	s.saved[r.SourceID] = r
	return true, nil
}

func TestReplyPollerSavesOnlyCampaignReplies(t *testing.T) {
	now := time.Now().UTC()
	box := &fakeBox{validity: 5, mails: []fakeMail{
		{IncomingMail{UID: 10, Date: now, From: "news@random.com", Subject: "Newsletter"}, "secret newsletter", ""},
		{IncomingMail{UID: 11, Date: now, From: "Buyer@Store.com", FromName: "Amy", Subject: "Re: Catalog"}, "Yes, send prices.\n\nOn Mon, Dec 14, 2026 Kate wrote:\n> Original pitch", ""},
		{IncomingMail{UID: 12, Date: now, From: "Me@Shop.com", Subject: "我们自己"}, "", ""},
	}}
	st := &fakeReplyStore{validity: 5, lastUID: 9, known: map[string]int64{"buyer@store.com": 3, "me@shop.com": 4}, saved: map[int64]models.InboundReply{}}
	p := testPoller(st, box, "me@shop.com")

	n, err := p.Poll(context.Background())
	if err != nil || n != 1 {
		t.Fatalf("应只存 1 封活动回信: n=%d err=%v", n, err)
	}
	got := st.saved[sourceID("", 5, 11)]
	if got.RecipientID != 3 || got.Body != "Yes, send prices." || got.FromName != "Amy" || got.ContactEmail != "buyer@store.com" {
		t.Fatalf("保存内容不对: %+v", got)
	}
	if len(st.replied) != 1 || st.replied[0] != "buyer@store.com" {
		t.Fatalf("应把 buyer 标为已回复: %v", st.replied)
	}
	if len(box.bodies) != 1 || box.bodies[0] != 11 {
		t.Fatalf("无关邮件的正文不该读，实际读了 %v", box.bodies)
	}
	if st.lastUID != 12 {
		t.Fatalf("进度应前移到 12，实际 %d", st.lastUID)
	}
	// 再查一次：没有新信，不重复处理。
	if n, _ := p.Poll(context.Background()); n != 0 || len(st.replied) != 1 {
		t.Fatalf("不应重复处理: n=%d replied=%v", n, st.replied)
	}
}

// 第一次接上、或者邮箱换了：只记位置，不回头处理旧信。
func TestReplyPollerStartsFromNow(t *testing.T) {
	box := &fakeBox{validity: 8, mails: []fakeMail{{IncomingMail{UID: 30, Date: time.Now(), From: "buyer@store.com"}, "old", ""}}}
	st := &fakeReplyStore{validity: 5, lastUID: 99, known: map[string]int64{"buyer@store.com": 3}, saved: map[int64]models.InboundReply{}}
	p := testPoller(st, box, "me@shop.com")
	if n, err := p.Poll(context.Background()); n != 0 || err != nil || st.validity != 8 || st.lastUID != 30 {
		t.Fatalf("n=%d err=%v state=%d/%d", n, err, st.validity, st.lastUID)
	}
	box.mails = append(box.mails, fakeMail{IncomingMail{UID: 31, Date: time.Now(), From: "buyer@store.com"}, "new", ""})
	if n, _ := p.Poll(context.Background()); n != 1 {
		t.Fatalf("之后的新信应该处理，n=%d", n)
	}
}

// 正文没读到：进度不前移，下次重试这一封。
func TestReplyPollerRetriesUnreadBody(t *testing.T) {
	box := &fakeBox{validity: 1, bodyErr: errors.New("断线"), mails: []fakeMail{{IncomingMail{UID: 2, Date: time.Now(), From: "buyer@store.com"}, "hi", ""}}}
	st := &fakeReplyStore{validity: 1, lastUID: 1, known: map[string]int64{"buyer@store.com": 3}, saved: map[int64]models.InboundReply{}}
	p := testPoller(st, box, "")
	if _, err := p.Poll(context.Background()); err == nil || st.lastUID != 1 || len(st.replied) != 0 {
		t.Fatalf("err=%v lastUID=%d replied=%v", err, st.lastUID, st.replied)
	}
	box.bodyErr = nil
	if n, err := p.Poll(context.Background()); n != 1 || err != nil {
		t.Fatalf("重试应成功: %d %v", n, err)
	}
}

func TestReplyPollerWithoutMailbox(t *testing.T) {
	p := NewReplyPoller(&fakeReplyStore{}, func(context.Context) (MailSession, error) { return nil, nil }, func() string { return "" })
	if n, err := p.Poll(context.Background()); n != 0 || err != nil {
		t.Fatal(n, err)
	}
}

func TestStripQuotedReply(t *testing.T) {
	cases := map[string]string{
		"Thanks!\n\nOn Tue, Dec 15, 2026 at 9:00 AM Kate <k@x.com> wrote:\n> hi":       "Thanks!",
		"Sounds good\r\n\r\n________________________________\r\nFrom: Kate\r\nSent: x": "Sounds good",
		"Interested.\n\nFrom: Kate <k@x.com>\nSent: Monday\nTo: a@b.com\nSubject: Hi":  "Interested.",
		"好的\n\n发件人: Kate":    "好的",
		"> only quoted text": "> only quoted text",
	}
	for in, want := range cases {
		if got := StripQuotedReply(in); got != want {
			t.Errorf("StripQuotedReply(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSendReplyHeaders(t *testing.T) {
	msg, err := buildMIMEMessage("me@shop.com", "buyer@store.com", "Re: Catalog", "hi", "<p>hi</p>", "<new@shop.com>",
		"In-Reply-To: <orig@shop.com>\r\nReferences: <orig@shop.com>\r\n")
	if err != nil {
		t.Fatal(err)
	}
	s := string(msg)
	if !strings.Contains(s, "In-Reply-To: <orig@shop.com>\r\n") || !strings.Contains(s, "References: <orig@shop.com>\r\n") {
		t.Fatalf("缺少对话头: %s", s[:300])
	}
}
