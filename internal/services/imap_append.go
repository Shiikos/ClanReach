package services

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
)

// 存副本是在发信循环里做的，服务器不回应时不能一直等。
// 是变量只为了让测试可以调小，正式运行不要修改。
var (
	imapAppendDialTimeout = 20 * time.Second
	imapAppendTimeout     = 60 * time.Second // 从连接到存完一共
	// 超时之后先停一会儿不存，免得后面每个收件人都要等这么久。
	imapAppendPause = 5 * time.Minute
)

// SMTP 提交的邮件不会自动进入邮箱的「已发送」，这里通过 IMAP APPEND 补一份副本。
type SentAppender struct {
	Host string
	Port int
	User string
	Pass string

	mu          sync.Mutex
	folder      string
	pausedUntil time.Time
	dial        func(ctx context.Context, addr string) (net.Conn, error) // 测试用，空 = TLS
}

func NewSentAppender(host string, port int, user, pass string) *SentAppender {
	if strings.TrimSpace(host) == "" || strings.TrimSpace(user) == "" || strings.TrimSpace(pass) == "" {
		return nil
	}
	if port <= 0 {
		port = 993
	}
	return &SentAppender{Host: host, Port: port, User: user, Pass: pass}
}

// Append 存一份副本，最多等 imapAppendTimeout，带附件的大信多等一会儿。
func (a *SentAppender) Append(raw []byte) error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	paused := time.Now().Before(a.pausedUntil)
	a.mu.Unlock()
	if paused {
		return fmt.Errorf("IMAP 服务器刚才没有回应，先不存副本")
	}

	ctx, cancel := context.WithTimeout(context.Background(), imapAppendTimeout+transferTime(len(raw)))
	defer cancel()
	// go-imap 等服务器说「可以传正文」时没有超时，连接断了也不返回，所以放到另一个 goroutine 里等。
	done := make(chan error, 1)
	go func() { done <- a.append(ctx, raw) }()
	var err error
	select {
	case err = <-done:
	case <-ctx.Done():
		err = ctx.Err()
	}
	var ne net.Error
	if ctx.Err() != nil || errors.As(err, &ne) && ne.Timeout() {
		a.mu.Lock()
		a.pausedUntil = time.Now().Add(imapAppendPause)
		a.mu.Unlock()
		return fmt.Errorf("IMAP 服务器没有回应，已超时: %w", err)
	}
	return err
}

func (a *SentAppender) append(ctx context.Context, raw []byte) error {
	dial := a.dial
	if dial == nil {
		dial = func(ctx context.Context, addr string) (net.Conn, error) {
			d := tls.Dialer{NetDialer: &net.Dialer{}, Config: &tls.Config{ServerName: a.Host}}
			return d.DialContext(ctx, "tcp", addr)
		}
	}
	dialCtx, cancel := context.WithTimeout(ctx, imapAppendDialTimeout)
	defer cancel()
	conn, err := dial(dialCtx, net.JoinHostPort(a.Host, strconv.Itoa(a.Port)))
	if err != nil {
		return fmt.Errorf("连接 IMAP 失败: %w", err)
	}
	// 到了总时限就断开，卡在哪一步都会停下。
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	c, err := client.New(conn)
	if err != nil {
		conn.Close()
		return fmt.Errorf("连接 IMAP 失败: %w", err)
	}
	c.Timeout = imapAppendTimeout + transferTime(len(raw))
	// 退出登录不用等：副本存没存上，这时已经有结果了。
	defer func() {
		if stop() {
			go func() {
				_ = c.Logout()
				conn.Close()
			}()
		}
	}()

	if err := c.Login(a.User, a.Pass); err != nil {
		return fmt.Errorf("IMAP 登录失败: %w", err)
	}

	folder, err := a.resolveFolder(c)
	if err != nil {
		return err
	}

	if err := c.Append(folder, []string{imap.SeenFlag}, time.Now(), bytes.NewBuffer(raw)); err != nil {
		return fmt.Errorf("写入「%s」失败: %w", folder, err)
	}
	return nil
}

var sentFolderFallbacks = []string{"Sent Items", "Sent", "已发送", "已发送邮件", "INBOX.Sent"}

func (a *SentAppender) resolveFolder(c *client.Client) (string, error) {
	a.mu.Lock()
	cached := a.folder
	a.mu.Unlock()
	if cached != "" {
		return cached, nil
	}

	mailboxes := make(chan *imap.MailboxInfo, 32)
	done := make(chan error, 1)
	go func() {
		done <- c.List("", "*", mailboxes)
	}()

	var names []string
	special := ""
	for mb := range mailboxes {
		names = append(names, mb.Name)
		for _, attr := range mb.Attributes {
			if attr == imap.SentAttr && special == "" {
				special = mb.Name
			}
		}
	}
	if err := <-done; err != nil {
		return "", fmt.Errorf("列出 IMAP 文件夹失败: %w", err)
	}

	folder := special
	if folder == "" {
		folder = matchSentFolder(names)
	}
	if folder == "" {
		return "", fmt.Errorf("未找到「已发送」文件夹")
	}

	a.mu.Lock()
	a.folder = folder
	a.mu.Unlock()
	return folder, nil
}

func matchSentFolder(names []string) string {
	for _, want := range sentFolderFallbacks {
		for _, name := range names {
			if strings.EqualFold(name, want) {
				return name
			}
		}
	}
	return ""
}
