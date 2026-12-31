package services

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/backend/memory"
	"github.com/emersion/go-imap/server"
)

// scriptSMTP 是本机的假邮件服务器。onData 在收完整封信之后调用，返回要回的话；返回空表示不回应、直接断开。
type scriptSMTP struct {
	port int
	// got 是完整收下 DATA 的次数，也就是客户会收到几封。
	got       atomic.Int32
	rejectTo  string // RCPT 时回 550 的地址
	badPlain  bool   // AUTH PLAIN 一律回 535
	onData    func() string
	mailReply string // MAIL FROM 的回应，空 = 250
}

func (s *scriptSMTP) start(t *testing.T) *Mailer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()
	return &Mailer{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, User: "u", Password: "p", From: "me@example.com", Security: SecurityNone}
}

func (s *scriptSMTP) serve(c net.Conn) {
	defer c.Close()
	say := func(l string) { fmt.Fprint(c, l+"\r\n") }
	say("220 x")
	inData, login := false, 0
	for sc := bufio.NewScanner(c); sc.Scan(); {
		l := sc.Text()
		u := strings.ToUpper(l)
		switch {
		case inData && l != ".":
		case inData:
			inData = false
			s.got.Add(1)
			reply := "250 ok"
			if s.onData != nil {
				reply = s.onData()
			}
			if reply == "" {
				return
			}
			say(reply)
		case login == 2:
			login = 1
			say("334 UGFzc3dvcmQ6") // Password:
		case login == 1:
			login = 0
			say("235 ok")
		case strings.HasPrefix(u, "EHLO"):
			say("250-x")
			say("250 AUTH PLAIN LOGIN")
		case strings.HasPrefix(u, "AUTH PLAIN") && s.badPlain:
			say("535 bad auth type")
		case strings.HasPrefix(u, "AUTH PLAIN"):
			say("235 ok")
		case strings.HasPrefix(u, "AUTH LOGIN"):
			login = 2
			say("334 VXNlcm5hbWU6") // Username:
		case strings.HasPrefix(u, "MAIL FROM") && s.mailReply != "":
			say(s.mailReply)
		case strings.HasPrefix(u, "RCPT TO") && s.rejectTo != "" && strings.Contains(l, s.rejectTo):
			say("550 no such user")
		case u == "DATA":
			inData = true
			say("354 go")
		case u == "QUIT":
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}

func sendOneMail(m *Mailer, cc ...string) (SendResult, error) {
	return m.SendMail(Envelope{To: "to@example.com", CC: cc}, "s", "<p>x</p>")
}

// 服务器收下了信、但回应丢了：只能投一次，并说明无法确认是否送达。
func TestSMTPNoResendAfterData(t *testing.T) {
	old := smtpSessionTimeout
	smtpSessionTimeout = 500 * time.Millisecond
	defer func() { smtpSessionTimeout = old }()
	for name, onData := range map[string]func() string{
		"断开": func() string { return "" },
		"超时": func() string { time.Sleep(time.Second); return "" },
		"乱回": func() string { return "what" },
	} {
		t.Run(name, func(t *testing.T) {
			s := &scriptSMTP{onData: onData}
			_, err := sendOneMail(s.start(t))
			if err == nil || !strings.Contains(err.Error(), "无法确认是否已送达") {
				t.Errorf("应说明无法确认是否送达：%v", err)
			}
			if n := s.got.Load(); n != 1 {
				t.Errorf("客户会收到 %d 封", n)
			}
		})
	}
}

// DATA 之后服务器明确拒绝：确定没收下，和结果不明分开。
func TestSMTPRejectedAfterData(t *testing.T) {
	for _, reply := range []string{"451 try later", "554 spam"} {
		s := &scriptSMTP{onData: func() string { return reply }}
		_, err := sendOneMail(s.start(t))
		if err == nil || strings.Contains(err.Error(), "无法确认") || !strings.Contains(err.Error(), reply[:3]) {
			t.Errorf("%s: %v", reply, err)
		}
		if n := s.got.Load(); n != 1 {
			t.Errorf("%s: 传了 %d 次", reply, n)
		}
	}
}

func TestSMTPAuthFallback(t *testing.T) {
	s := &scriptSMTP{badPlain: true}
	m := s.start(t)
	if _, err := sendOneMail(m); err != nil {
		t.Fatalf("PLAIN 不行时应换 LOGIN：%v", err)
	}
	if n := s.got.Load(); n != 1 {
		t.Fatalf("投了 %d 封", n)
	}
	m.AuthType = AuthPlain
	if _, err := sendOneMail(m); err == nil || strings.Contains(err.Error(), "无法确认") {
		t.Fatalf("登录失败是确定没发：%v", err)
	}
}

// 登录成功之后、DATA 之前出错：确定没发出去，不算「无法确认」。
func TestSMTPErrorBeforeData(t *testing.T) {
	s := &scriptSMTP{mailReply: "451 busy"}
	_, err := sendOneMail(s.start(t))
	if err == nil || strings.Contains(err.Error(), "无法确认") || s.got.Load() != 0 {
		t.Fatalf("%v %d", err, s.got.Load())
	}
}

// 抄送人被拒收时去掉再发，TO 只收到一封；去掉之后结果不明的也不再发。
func TestSMTPRejectedCCDeliversOnce(t *testing.T) {
	s := &scriptSMTP{rejectTo: "bad@example.com"}
	res, err := sendOneMail(s.start(t), "ok@example.com", "bad@example.com")
	if err != nil || s.got.Load() != 1 || len(res.CC) != 1 || len(res.RejectedCC) != 1 {
		t.Fatalf("%+v %v %d", res, err, s.got.Load())
	}
	s = &scriptSMTP{rejectTo: "bad@example.com", onData: func() string { return "" }}
	if _, err = sendOneMail(s.start(t), "ok@example.com", "bad@example.com"); err == nil || s.got.Load() != 1 {
		t.Fatalf("%v，投了 %d 封", err, s.got.Load())
	}
}

// IMAP 服务器连上后不说话：存副本要超时返回，不能把整批卡住。
func TestSentAppendTimesOut(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
		}
	}()
	oldDial, oldAll := imapAppendDialTimeout, imapAppendTimeout
	imapAppendDialTimeout, imapAppendTimeout = 200*time.Millisecond, 400*time.Millisecond
	defer func() { imapAppendDialTimeout, imapAppendTimeout = oldDial, oldAll }()

	// 信已经发出去了：SendMail 不报错，只在 SentErr 里说明副本没存上。
	s := &scriptSMTP{}
	m := s.start(t)
	m.Sent = NewSentAppender("127.0.0.1", ln.Addr().(*net.TCPAddr).Port, "u", "p")
	type out struct {
		res SendResult
		err error
	}
	done := make(chan out, 1)
	go func() { res, err := sendOneMail(m); done <- out{res, err} }()
	select {
	case o := <-done:
		if o.err != nil || o.res.SentErr == nil || s.got.Load() != 1 {
			t.Fatalf("%+v %d", o, s.got.Load())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("存副本一直没有返回")
	}
}

func plainDial(ctx context.Context, addr string) (net.Conn, error) {
	return new(net.Dialer).DialContext(ctx, "tcp", addr)
}

// 服务器登录、列文件夹都正常，到存信这一步不回应。go-imap 自己的超时管不到这里。
func TestSentAppendHangsAtLiteral(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var conns atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			conns.Add(1)
			go func() {
				defer c.Close()
				fmt.Fprint(c, "* OK [CAPABILITY IMAP4rev1] hi\r\n")
				for sc := bufio.NewScanner(c); sc.Scan(); {
					tag, cmd, _ := strings.Cut(sc.Text(), " ")
					switch {
					case strings.HasPrefix(cmd, "APPEND"):
						continue
					case strings.HasPrefix(cmd, "LIST"):
						fmt.Fprint(c, "* LIST (\\Sent) \"/\" \"Sent\"\r\n")
					}
					fmt.Fprintf(c, "%s OK done\r\n", tag)
				}
			}()
		}
	}()
	old := imapAppendTimeout
	imapAppendTimeout = 400 * time.Millisecond
	defer func() { imapAppendTimeout = old }()

	s := &scriptSMTP{}
	m := s.start(t)
	m.Sent = NewSentAppender("127.0.0.1", ln.Addr().(*net.TCPAddr).Port, "u", "p")
	m.Sent.dial = plainDial
	start := time.Now()
	// 第二封紧接着发：不再等一次超时，信照样发出去。
	for range 2 {
		res, err := sendOneMail(m)
		if err != nil || res.SentErr == nil {
			t.Fatalf("%+v %v", res, err)
		}
	}
	if d := time.Since(start); d > 3*time.Second || s.got.Load() != 2 || conns.Load() != 1 {
		t.Fatalf("用了 %v，发出 %d 封，连了 IMAP %d 次", d, s.got.Load(), conns.Load())
	}
}

// 正常的服务器：副本照样存得进去。
func TestSentAppendWorks(t *testing.T) {
	be := memory.New()
	user, _ := be.Login(nil, "username", "password")
	inbox, _ := user.GetMailbox("INBOX")
	before, _ := inbox.Status([]imap.StatusItem{imap.StatusMessages})
	srv := server.New(be)
	srv.AllowInsecureAuth = true
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()
	a := NewSentAppender("127.0.0.1", ln.Addr().(*net.TCPAddr).Port, "username", "password")
	a.dial, a.folder = plainDial, "INBOX"
	for range 2 {
		if err := a.Append([]byte("Subject: x\r\n\r\nhi\r\n")); err != nil {
			t.Fatal(err)
		}
	}
	after, _ := inbox.Status([]imap.StatusItem{imap.StatusMessages})
	if after.Messages != before.Messages+2 {
		t.Fatalf("%d → %d", before.Messages, after.Messages)
	}
}
