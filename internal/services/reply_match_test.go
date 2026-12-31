package services

import (
	"context"
	"errors"
	"net"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"clanreach/internal/models"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/backend/memory"
	"github.com/emersion/go-imap/client"
	"github.com/emersion/go-imap/server"
)

func TestThreadIDsNewestFirst(t *testing.T) {
	got := threadIDs(IncomingMail{InReplyTo: "<C@us.test>", References: "<a@us.test> <b@us.test>\r\n <c@us.test>"})
	if want := []string{"<c@us.test>", "<b@us.test>", "<a@us.test>"}; !slices.Equal(got, want) {
		t.Fatalf("%v", got)
	}
	if n := len(threadIDs(IncomingMail{References: strings.Repeat("<x@us.test>", 3)})); n != 1 {
		t.Fatal(n)
	}
	var many strings.Builder
	for i := range 500 {
		many.WriteString("<" + strconv.Itoa(i) + "@us.test> ")
	}
	if n := len(threadIDs(IncomingMail{References: many.String()})); n != maxBounceIDs {
		t.Fatalf("引用编号太多时要截断：%d", n)
	}
}

func TestMatchJunkFolder(t *testing.T) {
	mb := func(name string, attrs ...string) *imap.MailboxInfo {
		return &imap.MailboxInfo{Name: name, Delimiter: "/", Attributes: attrs}
	}
	for _, c := range []struct {
		want string
		list []*imap.MailboxInfo
	}{
		{"[Gmail]/Quarantine", []*imap.MailboxInfo{mb("Junk"), mb("[Gmail]/Quarantine", `\junk`)}},
		{"INBOX/Spam", []*imap.MailboxInfo{mb("INBOX"), mb("INBOX/Spam")}},
		{"垃圾邮件", []*imap.MailboxInfo{mb("INBOX"), mb("垃圾邮件")}},
		{"Junk", []*imap.MailboxInfo{mb("Spam"), mb("Junk")}},
		{"", []*imap.MailboxInfo{mb("INBOX"), mb("Spam rules"), mb("Junk", `\Noselect`)}},
		{"", nil},
	} {
		if got := matchJunkFolder(c.list); got != c.want {
			t.Errorf("得到 %q，应为 %q", got, c.want)
		}
	}
	if got := matchJunkFolder([]*imap.MailboxInfo{{Name: "INBOX.Junk", Delimiter: "."}, {Name: "Spam"}}); got != "INBOX.Junk" {
		t.Error(got)
	}
}

// 对着假 IMAP 服务器打开垃圾箱：读得到信，信的已读标记不变；没有垃圾箱时返回空。
func TestIMAPOpenJunkIsReadOnly(t *testing.T) {
	be := memory.New()
	user, _ := be.Login(nil, "username", "password")
	srv := server.New(be)
	srv.AllowInsecureAuth = true
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(l) }()
	defer srv.Close()
	host, portText, _ := net.SplitHostPort(l.Addr().String())
	port, _ := strconv.Atoi(portText)
	box := IMAPMailbox{Host: host, Port: port, User: "username", Pass: "password", dial: client.Dial}
	open := func() MailSession {
		s, err := box.Open(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	if name, err := s.(junkOpener).OpenJunk(); name != "" || err != nil {
		t.Fatalf("%q %v", name, err)
	}
	s.Close()

	_ = user.CreateMailbox("Spam")
	junk, _ := user.GetMailbox("Spam")
	_ = junk.CreateMessage(nil, time.Now(), strings.NewReader("From: a@store.test\r\nMessage-ID: <j1@store.test>\r\nList-Id: <x.store.test>\r\n\r\nhello"))
	s = open()
	defer s.Close()
	if name, err := s.(junkOpener).OpenJunk(); name != "Spam" || err != nil {
		t.Fatalf("%q %v", name, err)
	}
	mails, err := s.List(0)
	if err != nil || len(mails) != 1 || mails[0].MessageID != "<j1@store.test>" || !mails[0].Bulk {
		t.Fatalf("%+v %v", mails, err)
	}
	if raw, err := s.Raw(mails[0].UID, maxMailBytes); err != nil || mailText(raw) != "hello" {
		t.Fatalf("%q %v", raw, err)
	}
	if m := junk.(*memory.Mailbox).Messages; len(m) != 1 || slices.Contains(m[0].Flags, imap.SeenFlag) {
		t.Fatalf("垃圾箱里的信被动过：%+v", m)
	}
}

type brokenJunk struct{ *fakeBox }

func (brokenJunk) OpenJunk() (string, error) { return "", errors.New("打不开") }

// 垃圾箱打不开时收件箱照常收，也不算收信失败。
func TestJunkFailureKeepsInbox(t *testing.T) {
	st := &fakeReplyStore{validity: 5, lastUID: 9, known: map[string]int64{"buyer@store.test": 3}, saved: map[int64]models.InboundReply{}}
	box := &fakeBox{validity: 5, mails: []fakeMail{{IncomingMail{UID: 10, Date: time.Now(), From: "buyer@store.test"}, "Yes", ""}}}
	p := testPoller(st, box, "me@us.test")
	p.Open = func(context.Context) (MailSession, error) { return brokenJunk{box}, nil }
	if n, err := p.Poll(t.Context()); n != 1 || err != nil {
		t.Fatalf("%d %v", n, err)
	}
	if len(st.folderErrs) != 1 || st.folderErrs[0] != "打不开" || !strings.Contains(strings.Join(st.logs, "\n"), "收件箱不受影响") {
		t.Fatalf("%v %v", st.folderErrs, st.logs)
	}
}
