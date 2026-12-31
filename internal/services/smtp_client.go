package services

import (
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"net"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"time"

	"clanreach/internal/attach"
)

// SMTP 超时：连接 30 秒，一封邮件从连接到发完最多 2 分钟。
// 没有超时的话，服务器不回应时整批发送会一直挂着，活动永远停在「发送中」。
var (
	smtpDialTimeout    = 30 * time.Second
	smtpSessionTimeout = 2 * time.Minute
)

var (
	redirectMu sync.RWMutex
	redirectTo string
)

// SetRedirectAllMailTo 让所有外发邮件实际只投递到 addr，原收件人不会收到。
// 试用模式用它，设置页或环境变量 TEST_REDIRECT_ALL_MAIL_TO 打开；空 = 正常投递。
func SetRedirectAllMailTo(addr string) {
	redirectMu.Lock()
	redirectTo = strings.TrimSpace(addr)
	redirectMu.Unlock()
}

// MailRedirected 告诉页面现在是不是试用模式。
func MailRedirected() bool {
	redirectMu.RLock()
	defer redirectMu.RUnlock()
	return redirectTo != ""
}

func redirectRecipients(to []string) []string {
	redirectMu.RLock()
	addr := redirectTo
	redirectMu.RUnlock()
	if addr == "" {
		return to
	}
	log.Printf("[smtp] 测试模式：收件人 %v 改投到 %s", to, addr)
	return []string{addr}
}

const (
	SecurityStartTLS = "starttls"
	SecuritySSL      = "ssl"
	SecurityNone     = "none"

	AuthAuto  = "auto"
	AuthLogin = "login"
	AuthPlain = "plain"
)

type loginAuth struct {
	username string
	password string
}

func LoginAuth(username, password string) smtp.Auth {
	return &loginAuth{username: username, password: password}
}

func (a *loginAuth) Start(_ *smtp.ServerInfo) (string, []byte, error) {
	return "LOGIN", []byte{}, nil
}

func (a *loginAuth) Next(fromServer []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	prompt := strings.TrimSpace(string(fromServer))
	switch {
	case strings.HasPrefix(strings.ToLower(prompt), "username"):
		return []byte(a.username), nil
	case strings.HasPrefix(strings.ToLower(prompt), "password"):
		return []byte(a.password), nil
	default:
		return nil, fmt.Errorf("unexpected LOGIN challenge: %s", prompt)
	}
}

func isMicrosoftSMTPHost(host string) bool {
	h := strings.ToLower(host)
	for _, part := range []string{"office365", "outlook", "exchangelabs", "live.com", "microsoft"} {
		if strings.Contains(h, part) {
			return true
		}
	}
	return false
}

func (m *Mailer) authOrder() []string {
	switch m.AuthType {
	case AuthLogin:
		return []string{AuthLogin}
	case AuthPlain:
		return []string{AuthPlain}
	default:
		if isMicrosoftSMTPHost(m.Host) {
			return []string{AuthLogin, AuthPlain}
		}
		return []string{AuthPlain, AuthLogin}
	}
}

func (m *Mailer) effectiveSecurity() string {
	if m.Security != "" {
		return m.Security
	}
	if m.Port == 465 {
		return SecuritySSL
	}
	return SecurityStartTLS
}

func (m *Mailer) sendSMTP(from string, to []string, msg []byte) error {
	to = redirectRecipients(to)
	order := m.authOrder()
	var lastErr error
	for i, authType := range order {
		err := m.sendSMTPOnce(from, to, msg, authType)
		if err == nil {
			return nil
		}
		lastErr = err
		if IsRecipientRejected(err) || IsDeliveryUnknown(err) {
			return err
		}
		// 只有登录失败才换认证方式：这时信肯定还没交出去。其他错误再发一遍，客户可能收到两封。
		var ae *smtpAuthError
		if !errors.As(err, &ae) || i == len(order)-1 {
			break
		}
	}
	return formatSMTPError(m.Host, lastErr)
}

// Check 只连上服务器并登录，不发信。
func (m *Mailer) Check() error {
	var last error
	for _, authType := range m.authOrder() {
		if last = m.session(authType, 0, func(c *smtp.Client) error { return c.Quit() }); last == nil {
			return nil
		}
	}
	return formatSMTPError(m.Host, last)
}

func (m *Mailer) sendSMTPOnce(from string, to []string, msg []byte, authType string) error {
	return m.session(authType, transferTime(len(msg)), func(client *smtp.Client) error {
		if err := checkSize(client, len(msg)); err != nil {
			return err
		}
		if err := client.Mail(from); err != nil {
			return err
		}
		for _, rcpt := range to {
			if err := client.Rcpt(rcpt); err != nil {
				var tpErr *textproto.Error
				if errors.As(err, &tpErr) && tpErr.Code >= 500 {
					return &RecipientRejectedError{Address: rcpt, Err: err}
				}
				return err
			}
		}
		w, err := client.Data()
		if err != nil {
			return err
		}
		// 从这里开始服务器可能已经收下了信。只有它明确回了 4xx/5xx，才确定没收下。
		if _, err := w.Write(msg); err != nil {
			return &DeliveryUnknownError{Err: err}
		}
		if err := w.Close(); err != nil {
			var tpErr *textproto.Error
			if errors.As(err, &tpErr) && tpErr.Code >= 400 && tpErr.Code < 600 {
				return err
			}
			return &DeliveryUnknownError{Err: err}
		}
		return nil
	})
}

// checkSize 看服务器收不收这么大的信，免得传到一半才被拒绝。
func checkSize(c *smtp.Client, n int) error {
	_, v := c.Extension("SIZE")
	if limit, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && limit > 0 && n > limit {
		return fmt.Errorf("这封信连附件一共 %s，超过了发信服务器 %s 的上限，没有发出。请减少附件", attach.MB(int64(n)), attach.MB(int64(limit)))
	}
	return nil
}

// session 连上服务器、加密并登录，然后做 do 里的事。信很大时用 extra 多给些时间。
func (m *Mailer) session(authType string, extra time.Duration, do func(*smtp.Client) error) error {
	addr := net.JoinHostPort(m.Host, strconv.Itoa(m.Port))
	host := m.Host
	security := m.effectiveSecurity()

	var conn net.Conn
	var err error

	dialer := &net.Dialer{Timeout: smtpDialTimeout}
	switch security {
	case SecuritySSL:
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, &tls.Config{ServerName: host})
	default:
		conn, err = dialer.Dial("tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("连接 SMTP 服务器失败: %w", err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(smtpSessionTimeout + extra)); err != nil {
		return fmt.Errorf("设置 SMTP 超时失败: %w", err)
	}

	client, err := smtp.NewClient(conn, host)
	if err != nil {
		return fmt.Errorf("创建 SMTP 客户端失败: %w", err)
	}
	defer client.Close()

	if security == SecurityStartTLS {
		// 对方不支持加密时停下，不能把密码明文发出去。确实不用加密的，要自己选「不加密」。
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return fmt.Errorf("服务器不支持 STARTTLS 加密，请检查端口和加密方式")
		}
		if err := client.StartTLS(&tls.Config{ServerName: host}); err != nil {
			return fmt.Errorf("STARTTLS 失败: %w", err)
		}
	}

	if m.User != "" && m.Password != "" {
		var auth smtp.Auth
		switch authType {
		case AuthLogin:
			auth = LoginAuth(m.User, m.Password)
		default:
			auth = smtp.PlainAuth("", m.User, m.Password, host)
		}
		if err := client.Auth(auth); err != nil {
			return &smtpAuthError{err}
		}
	}

	return do(client)
}

func formatSMTPError(host string, err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if isMicrosoftSMTPHost(host) || strings.Contains(strings.ToLower(msg), "exchangelabs") {
		hint := "请确认: (1) 服务器 smtp.office365.com 端口 587 (2) 加密方式 STARTTLS (3) 认证方式 LOGIN (4) 用户名需为完整邮箱地址 (5) 已在 Exchange 管理中心开启 SMTP AUTH (6) 如启用多因素验证需使用应用密码"
		if strings.Contains(msg, "535") || strings.Contains(strings.ToLower(msg), "authentication") {
			hint = "认证被拒绝: 请确认用户名是完整邮箱地址、密码正确，且已在 Exchange 管理中心开启 SMTP AUTH。如启用了多因素验证，需使用应用密码而非登录密码。" + hint
		}
		return fmt.Errorf("Microsoft 365 发信失败: %s。%s", msg, hint)
	}
	return err
}

// smtpAuthError 表示登录这一步没通过，信还没开始发。
type smtpAuthError struct{ err error }

func (e *smtpAuthError) Error() string { return e.err.Error() }

func (e *smtpAuthError) Unwrap() error { return e.err }

// DeliveryUnknownNote 是结果不明时给用户看的话。收件人的 last_error 里带这句，就表示对方可能已经收到。
const DeliveryUnknownNote = "无法确认是否已送达，请确认对方没有收到后再重试"

// DeliveryUnknownError 表示信已经开始传给服务器，但没等到明确的结果（断线、超时等）。
// 对方可能已经收到，绝不能自动重发。
type DeliveryUnknownError struct{ Err error }

func (e *DeliveryUnknownError) Error() string {
	return fmt.Sprintf("%s（%v）", DeliveryUnknownNote, e.Err)
}

func (e *DeliveryUnknownError) Unwrap() error { return e.Err }

func IsDeliveryUnknown(err error) bool {
	var u *DeliveryUnknownError
	return errors.As(err, &u)
}

// RecipientRejectedError 表示对方邮件服务器在 RCPT 阶段永久拒收了这个地址（5xx），
// 通常是地址不存在。这类收件人记为退信，不再发送或跟进。
type RecipientRejectedError struct {
	Address string
	Err     error
}

func (e *RecipientRejectedError) Error() string {
	return fmt.Sprintf("对方邮件服务器拒收地址 %s: %v", e.Address, e.Err)
}

func (e *RecipientRejectedError) Unwrap() error { return e.Err }

func IsRecipientRejected(err error) bool {
	var r *RecipientRejectedError
	return errors.As(err, &r)
}
