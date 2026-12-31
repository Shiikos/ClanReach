package services

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"strconv"
	"strings"
	"testing"
	"time"

	"clanreach/internal/attach"
	"clanreach/internal/models"

	"github.com/emersion/go-imap/backend/memory"
	"github.com/emersion/go-imap/client"
	"github.com/emersion/go-imap/server"
	"github.com/jhillyerd/enmime"
)

// 附件包进信里以后，正文、内嵌图片和中文文件名都读得回来。
func TestAttachFilesRoundTrip(t *testing.T) {
	msg, err := buildMIMEMessage("me@us.test", "a@store.test", "目录", "plain", "<p>你好</p>", "<x@us.test>", "Cc: b@store.test\r\n")
	if err != nil {
		t.Fatal(err)
	}
	related, err := buildRelatedMIMEMessage("me@us.test", "a@store.test", "目录", "plain", `<img src="cid:img-1">`, "<x@us.test>", "", []inlineImage{{"img-1", "a.png", "image/png", []byte("png")}})
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("很长的价目表", 9) + ".pdf"
	big := bytes.Repeat([]byte{0, 1, 2, 250}, 50_000)
	files := []MailAttachment{{"价目表 2027.pdf", []byte("%PDF")}, {"list.csv", big}, {long, []byte("x")}, {"a\r\nBcc: evil@x.test.txt", []byte("y")}}
	for _, m := range [][]byte{msg, related} {
		out, err := attachFiles(m, files)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range bytes.Split(out, []byte("\r\n")) {
			if len(line) > 990 {
				t.Fatalf("有一行 %d 个字符，邮件服务器会拒收", len(line))
			}
		}
		if h, err := mail.ReadMessage(bytes.NewReader(out)); err != nil || h.Header.Get("Bcc") != "" {
			t.Fatal("文件名里的换行变成了信头", err)
		}
		env, err := enmime.ReadEnvelope(bytes.NewReader(out))
		if err != nil || len(env.Attachments) != 4 {
			t.Fatalf("%v %d", err, len(env.Attachments))
		}
		if strings.TrimSpace(env.Text) != "plain" || env.GetHeader("Message-ID") != "<x@us.test>" {
			t.Fatalf("%q", env.Text)
		}
		for i, a := range env.Attachments {
			if a.FileName != attach.CleanName(files[i].Name) || !bytes.Equal(a.Content, files[i].Data) {
				t.Fatalf("第 %d 个附件读回来是 %q，%d 字节", i, a.FileName, len(a.Content))
			}
		}
	}
	if out, _ := attachFiles(msg, nil); !bytes.Equal(out, msg) {
		t.Fatal("没有附件时信不该变")
	}
}

type attachStore struct {
	fakeCampaignStore
	files []MailAttachment
	err   error
}

func (s *attachStore) CampaignAttachments(int64) ([]MailAttachment, error) { return s.files, s.err }

// 附件丢了：标成失败、写明原因，一封都不发。数据库读不出来：收件人不动，以后再发。
func TestBatchNeverSendsWithoutAttachment(t *testing.T) {
	send := func(st *attachStore) string {
		var got string
		mailer, done := smtpOnce(t, &got)
		SendCampaignBatch(st, mailer, "http://localhost", 1, 1, "Hi", "<p>x</p>", []models.Recipient{{ID: 1, CampaignID: 1, Email: "a@store.test"}})
		done()
		return got
	}
	missing := &attachStore{err: &AttachmentError{Name: "目录.pdf", Err: errors.New("gone")}}
	if got := send(missing); got != "" || len(missing.failed) != 1 || !strings.Contains(missing.failed[0], "目录.pdf") || len(missing.sent) != 0 {
		t.Fatalf("发出了 %q，%+v", got, missing.fakeCampaignStore)
	}
	broken := &attachStore{err: errors.New("database is locked")}
	if got := send(broken); got != "" || len(broken.failed)+len(broken.sent)+broken.claims != 0 || !broken.settled {
		t.Fatalf("发出了 %q，%+v", got, broken.fakeCampaignStore)
	}
	ok := &attachStore{files: []MailAttachment{{"目录.pdf", []byte("%PDF")}}}
	if got := send(ok); !strings.Contains(got, "multipart/mixed") || !strings.Contains(got, base64.StdEncoding.EncodeToString([]byte("%PDF"))) || len(ok.sent) != 1 {
		t.Fatalf("%q %+v", got, ok.fakeCampaignStore)
	}
}

type fakeCampaignStore struct {
	failed  []string
	sent    []int64
	claims  int
	settled bool
}

func (s *fakeCampaignStore) ClaimRecipientForSend(int64) (bool, error) { s.claims++; return true, nil }
func (s *fakeCampaignStore) MarkRecipientSent(id int64) error {
	s.sent = append(s.sent, id)
	return nil
}
func (s *fakeCampaignStore) MarkRecipientFailed(_ int64, r string) error {
	s.failed = append(s.failed, r)
	return nil
}
func (s *fakeCampaignStore) MarkRecipientBounced(int64, string) error  { return nil }
func (s *fakeCampaignStore) SettleCampaignAfterBatch(int64) error      { s.settled = true; return nil }
func (s *fakeCampaignStore) UpdateCustomerScore(string, int) error     { return nil }
func (s *fakeCampaignStore) AddSystemLog(string, string, string) error { return nil }

// smtpOnce 是本机的假发信服务器，SIZE 上限 1 MB。
func smtpOnce(t *testing.T, got *string) (*Mailer, func()) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fin := make(chan struct{})
	go func() {
		defer close(fin)
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			buf := make([]byte, 64<<10)
			fmt.Fprint(c, "220 fake\r\n")
			for {
				n, err := c.Read(buf)
				if err != nil {
					break
				}
				switch line := strings.ToUpper(string(buf[:n])); {
				case strings.HasPrefix(line, "EHLO"):
					fmt.Fprint(c, "250-fake\r\n250 SIZE 1048576\r\n")
				case strings.HasPrefix(line, "DATA"):
					fmt.Fprint(c, "354 go\r\n")
					for !strings.HasSuffix(*got, "\r\n.\r\n") {
						n, err := c.Read(buf)
						if err != nil {
							break
						}
						*got += string(buf[:n])
					}
					fmt.Fprint(c, "250 ok\r\n")
				default:
					fmt.Fprint(c, "250 ok\r\n")
				}
			}
			c.Close()
		}
	}()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	p, _ := strconv.Atoi(port)
	return NewMailer("127.0.0.1", p, "", "", "me@us.test", SecurityNone, ""), func() { l.Close(); <-fin }
}

// 超过发信服务器的上限时，开始传之前就说清楚。
func TestMailTooBigForServer(t *testing.T) {
	var got string
	m, done := smtpOnce(t, &got)
	defer done()
	_, err := m.SendMail(Envelope{To: "a@store.test", Attachments: []MailAttachment{{"a.pdf", make([]byte, 2<<20)}}}, "Hi", "<p>x</p>")
	if err == nil || !strings.Contains(err.Error(), "上限") || IsDeliveryUnknown(err) || got != "" {
		t.Fatalf("%v %d", err, len(got))
	}
}

func mixedMail(parts ...string) string {
	return "Content-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain\r\n\r\nSee attached\r\n--b\r\n" + strings.Join(parts, "\r\n--b\r\n") + "\r\n--b--\r\n"
}

func filePart(name string, data []byte) string {
	return "Content-Type: application/octet-stream\r\nContent-Disposition: attachment; filename*=UTF-8''" + name + "\r\nContent-Transfer-Encoding: base64\r\n\r\n" + base64.StdEncoding.EncodeToString(data)
}

func TestParseMailFiles(t *testing.T) {
	text, files := parseMail([]byte(mixedMail(filePart("%E8%AE%A2%E5%8D%95.pdf", []byte("%PDF")), filePart("run.exe", []byte("hi")), filePart("pic.jpg", []byte("MZ\x90")),
		filePart("big.zip", make([]byte, attach.MaxFile+1)), "Content-Type: message/rfc822\r\nContent-Disposition: attachment\r\n\r\nSubject: old\r\n\r\nhi")))
	if text != "See attached" || len(files) != 5 {
		t.Fatalf("%q %d", text, len(files))
	}
	for i, want := range []struct {
		name, note string
		kept       bool
	}{{"订单.pdf", "", true}, {"run.exe", noteDangerous, false}, {"pic.jpg", noteDangerous, false}, {"big.zip", noteTooLarge, false}, {"未命名附件.eml", "", true}} {
		if f := files[i]; f.Name != want.name || f.Note != want.note || (f.Data != nil) != want.kept || f.Size == 0 {
			t.Errorf("第 %d 个：%s %q %d", i, f.Name, f.Note, f.Size)
		}
	}
}

// 对着假 IMAP：5 MB 以上的整封取；大得离谱的正文照收，附件列出名字并写明太大。
func TestReadBigMailOverIMAP(t *testing.T) {
	oldFile, oldTotal := attach.MaxFile, attach.MaxTotal
	attach.MaxFile, attach.MaxTotal = 7<<20, 7<<20
	defer func() { attach.MaxFile, attach.MaxTotal = oldFile, oldTotal }()
	be := memory.New()
	user, _ := be.Login(nil, "username", "password")
	inbox, _ := user.GetMailbox("INBOX")
	for _, n := range []int{6 << 20, 12 << 20} {
		if err := inbox.CreateMessage(nil, time.Now(), strings.NewReader(mixedMail(filePart("photos.zip", bytes.Repeat([]byte("x"), n))))); err != nil {
			t.Fatal(err)
		}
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
	s, err := IMAPMailbox{Host: host, Port: port, User: "username", Pass: "password", dial: client.Dial}.Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, next := s.State()
	text, files, err := readMail(s, next-2)
	if err != nil || text != "See attached" || len(files) != 1 || len(files[0].Data) != 6<<20 || files[0].Note != "" {
		t.Fatalf("%q %d %v", text, len(files), err)
	}
	text, files, err = readMail(s, next-1)
	if err != nil || text != "See attached" || len(files) != 1 || files[0].Data != nil || files[0].Note != noteTooLarge || files[0].Name != "photos.zip" || files[0].Size < 11<<20 || files[0].Size > 13<<20 {
		t.Fatalf("%q %+v %v", text, files, err)
	}
}

type failBig struct{ *fakeBox }

func (b failBig) Raw(uid uint32, limit int) ([]byte, error) {
	if limit > maxMailBytes {
		return nil, errors.New("timeout")
	}
	return b.fakeBox.Raw(uid, limit)
}

// 整封取失败时不卡住：正文照收，写明附件没读出来。
func TestBigMailFetchFailureStillKeepsText(t *testing.T) {
	box := failBig{&fakeBox{mails: []fakeMail{{IncomingMail{UID: 1}, "", mixedMail(filePart("a.zip", make([]byte, 5<<20)))}}}}
	text, files, err := readMail(box, 1)
	if err != nil || text != "See attached" || len(files) != 1 || files[0].Note != noteUnread {
		t.Fatalf("%q %+v %v", text, files, err)
	}
}

// 分段没写 Content-Type 时也要认出文件名，不然危险的扩展名会漏过去。
func TestParseMailNameWithoutContentType(t *testing.T) {
	_, files := parseMail([]byte("Content-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain\r\n\r\nhi\r\n--b\r\nContent-Disposition: attachment; filename=\"run.bat\"\r\n\r\necho\r\n--b--\r\n"))
	if len(files) != 1 || files[0].Name != "run.bat" || files[0].Data != nil || files[0].Note != noteDangerous {
		t.Fatalf("%+v", files)
	}
}
