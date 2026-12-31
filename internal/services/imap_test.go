package services

import (
	"context"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/backend/memory"
	"github.com/emersion/go-imap/client"
	"github.com/emersion/go-imap/server"
)

// 对着内存里的假 IMAP 服务器走一遍：登录、列信、读正文，不连任何真实邮箱。
func TestIMAPMailboxReadsBody(t *testing.T) {
	be := memory.New()
	user, _ := be.Login(nil, "username", "password")
	inbox, _ := user.GetMailbox("INBOX")
	raw := "From: Amy <buyer@store.example>\r\nTo: me@shop.example\r\nMessage-ID: <in1@store.example>\r\nIn-Reply-To: <o1@shop.example>\r\nReferences: <o0@shop.example>\r\n <o1@shop.example>\r\nSubject: Re: Catalog\r\nMIME-Version: 1.0\r\n" +
		"Content-Type: multipart/alternative; boundary=b1\r\n\r\n--b1\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n" +
		"5aW955qE77yMc2VuZCBwcmljZXM=\r\n--b1\r\nContent-Type: text/html\r\n\r\n<p>ignored</p>\r\n--b1--\r\n"
	if err := inbox.CreateMessage(nil, time.Now(), strings.NewReader(raw)); err != nil {
		t.Fatal(err)
	}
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
	s, err := box.Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, next := s.State()
	mails, err := s.List(next - 2)
	if err != nil || len(mails) != 1 {
		t.Fatalf("%+v %v", mails, err)
	}
	if m := mails[0]; m.From != "buyer@store.example" || m.FromName != "Amy" || m.Subject != "Re: Catalog" ||
		m.MessageID != "<in1@store.example>" || m.InReplyTo != "<o1@shop.example>" || m.References != "<o0@shop.example> <o1@shop.example>" || !strings.HasPrefix(m.ContentType, "multipart/alternative") {
		t.Fatalf("%+v", m)
	}
	if raw, err := s.Raw(mails[0].UID, maxMailBytes); err != nil || mailText(raw) != "好的，send prices" {
		t.Fatalf("%q %v", raw, err)
	}
	if left, err := s.List(mails[0].UID); err != nil || len(left) != 0 {
		t.Fatalf("没有新信时应为空: %+v %v", left, err)
	}
	box.Pass = "wrong"
	if _, err := box.Open(context.Background()); err == nil {
		t.Fatal("密码错应该报错")
	}
}
