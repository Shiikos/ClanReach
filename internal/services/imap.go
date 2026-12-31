package services

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
)

// IMAPMailbox 是读回信用的收件箱设置。
type IMAPMailbox struct {
	Host string
	Port int
	User string
	Pass string

	dial func(addr string) (*client.Client, error) // 测试用
}

func (b IMAPMailbox) Ready() bool { return b.Host != "" && b.User != "" && b.Pass != "" }

const (
	imapTimeout = 60 * time.Second
	// 先取信的前 5 MB，正文一般都在最前面；超过的信再看要不要整封取，见 inbound_files.go。
	maxMailBytes = 5 << 20
)

// listHeaders 是列信时除了信封还要看的信头，用来认退信、对话和群发的信。
var listHeaders = []string{"References", "Content-Type", "List-Id", "List-Unsubscribe", "Precedence", "Auto-Submitted"}

// Open 登录并以只读方式打开收件箱，不会把信标成已读。
func (b IMAPMailbox) Open(ctx context.Context) (MailSession, error) {
	addr := net.JoinHostPort(b.Host, strconv.Itoa(b.Port))
	dial := b.dial
	if dial == nil {
		dial = func(addr string) (*client.Client, error) {
			return client.DialWithDialerTLS(&net.Dialer{Timeout: 20 * time.Second}, addr, &tls.Config{ServerName: b.Host})
		}
	}
	c, err := dial(addr)
	if err != nil {
		return nil, fmt.Errorf("连接失败: %w", err)
	}
	c.Timeout = imapTimeout
	if err := c.Login(b.User, b.Pass); err != nil {
		_ = c.Logout()
		return nil, fmt.Errorf("登录失败: %w", err)
	}
	mbox, err := c.Select("INBOX", true)
	if err != nil {
		_ = c.Logout()
		return nil, fmt.Errorf("打开收件箱失败: %w", err)
	}
	return &imapSession{c: c, mbox: mbox}, nil
}

type imapSession struct {
	c    *client.Client
	mbox *imap.MailboxStatus
}

func (s *imapSession) Close() { _ = s.c.Logout() }

func (s *imapSession) State() (uint32, uint32) { return s.mbox.UidValidity, s.mbox.UidNext }

func (s *imapSession) List(after uint32) ([]IncomingMail, error) {
	if s.mbox.Messages == 0 {
		return nil, nil
	}
	criteria := imap.NewSearchCriteria()
	criteria.Uid = new(imap.SeqSet)
	criteria.Uid.AddRange(after+1, 0) // after+1:*
	uids, err := s.c.UidSearch(criteria)
	if err != nil {
		return nil, fmt.Errorf("搜索新邮件失败: %w", err)
	}
	set := new(imap.SeqSet)
	for _, u := range uids {
		if u > after { // "n:*" 在没有新信时也会返回最后一封，过滤掉
			set.AddNum(u)
		}
	}
	if set.Empty() {
		return nil, nil
	}
	var out []IncomingMail
	section := &imap.BodySectionName{Peek: true, BodyPartName: imap.BodyPartName{Specifier: imap.HeaderSpecifier, Fields: listHeaders}}
	err = s.fetch(set, []imap.FetchItem{imap.FetchEnvelope, imap.FetchUid, imap.FetchInternalDate, section.FetchItem()}, func(m *imap.Message) {
		in := IncomingMail{UID: m.Uid, Date: m.InternalDate}
		if in.Date.IsZero() {
			in.Date = time.Now()
		}
		if e := m.Envelope; e != nil {
			in.Subject = e.Subject
			in.MessageID, in.InReplyTo = e.MessageId, e.InReplyTo
			if len(e.From) > 0 && e.From[0].MailboxName != "" && e.From[0].HostName != "" {
				in.From = strings.ToLower(e.From[0].MailboxName + "@" + e.From[0].HostName)
				in.FromName = e.From[0].PersonalName
			}
		}
		for _, lit := range m.Body { // 只要了这一段；有的服务器回的字段顺序不一样，不按名字找
			raw, _ := io.ReadAll(io.LimitReader(lit, 64<<10))
			h, _ := textproto.NewReader(bufio.NewReader(io.MultiReader(bytes.NewReader(raw), strings.NewReader("\r\n\r\n")))).ReadMIMEHeader()
			in.References, in.ContentType = h.Get("References"), h.Get("Content-Type")
			auto, prec := strings.ToLower(h.Get("Auto-Submitted")), strings.ToLower(strings.TrimSpace(h.Get("Precedence")))
			in.Bulk = h.Get("List-Id") != "" || h.Get("List-Unsubscribe") != "" || (auto != "" && !strings.HasPrefix(auto, "no")) ||
				prec == "bulk" || prec == "list" || prec == "junk"
		}
		out = append(out, in)
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UID < out[j].UID })
	return out, nil
}

func (s *imapSession) Raw(uid uint32, limit int) ([]byte, error) {
	set := new(imap.SeqSet)
	set.AddNum(uid)
	section := &imap.BodySectionName{Peek: true, Partial: []int{0, limit}}
	var raw []byte
	var readErr error
	if limit > maxMailBytes {
		old := s.c.Timeout
		s.c.Timeout = bigMailTimeout
		defer func() { s.c.Timeout = old }()
	}
	err := s.fetch(set, []imap.FetchItem{imap.FetchUid, section.FetchItem()}, func(m *imap.Message) {
		if r := m.GetBody(section); r != nil {
			raw, readErr = io.ReadAll(io.LimitReader(r, int64(limit)))
		}
	})
	if err != nil {
		return nil, err
	}
	return raw, readErr
}

func (s *imapSession) fetch(set *imap.SeqSet, items []imap.FetchItem, each func(*imap.Message)) error {
	ch := make(chan *imap.Message, 10)
	done := make(chan error, 1)
	go func() { done <- s.c.UidFetch(set, items, ch) }()
	for m := range ch {
		each(m)
	}
	if err := <-done; err != nil {
		return fmt.Errorf("读取邮件失败: %w", err)
	}
	return nil
}

// mailText 取出信的纯文本正文；只有 HTML 时转成文字。格式坏了的信返回空，不挡住后面的信。
func mailText(raw []byte) string {
	text, _ := parseMail(raw)
	return text
}
