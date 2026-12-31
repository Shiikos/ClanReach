package handlers

import (
	"errors"
	"log"
	"net/http"
	"strings"

	"clanreach/internal/auth"
	"clanreach/internal/brand"
	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

// mailboxForm 是「我的邮箱」和管理员分配邮箱用的同一张表单。
type mailboxForm struct {
	From       string `json:"from"`
	SMTPPass   string `json:"smtp_pass"`
	SMTPHost   string `json:"smtp_host"`
	SMTPPort   int    `json:"smtp_port"`
	SMTPUser   string `json:"smtp_user"`
	Security   string `json:"smtp_security"`
	Auth       string `json:"smtp_auth"`
	IMAPHost   string `json:"imap_host"`
	IMAPPort   int    `json:"imap_port"`
	IMAPUser   string `json:"imap_user"`
	IMAPPass   string `json:"imap_pass"`
	SaveToSent bool   `json:"save_to_sent"`
	SkipTest   bool   `json:"skip_test"`
}

func goodPort(p, def int) (int, error) {
	if p == 0 {
		return def, nil
	}
	if p < 1 || p > 65535 {
		return 0, auth.InputError("端口要填 1 到 65535 之间的数字")
	}
	return p, nil
}

func oneOf(v, def string, ok ...string) string {
	for _, o := range ok {
		if v == o {
			return v
		}
	}
	return def
}

// build 把表单变成邮箱。没填服务器时按邮箱自动认。密码留空表示不改，但换了服务器或账号就要重新填，
// 免得把存着的密码发给别的服务器。
func (f mailboxForm) build(userID int64, assigned bool, old *store.Mailbox) (*store.Mailbox, error) {
	f.From = strings.ToLower(strings.TrimSpace(f.From))
	if !services.IsPlausibleEmail(f.From) {
		return nil, auth.InputError("邮箱格式不对")
	}
	f.SMTPHost, f.IMAPHost = strings.TrimSpace(f.SMTPHost), strings.TrimSpace(f.IMAPHost)
	if f.SMTPHost == "" {
		p, ok := detectSMTP(f.From)
		if !ok {
			return nil, auth.InputError("认不出这个邮箱是哪家的，请展开「服务器参数」手动填")
		}
		f.SMTPHost, f.Security, f.Auth = p.Host, p.Sec, p.Auth
		f.SMTPPort = 587
		if p.Port == "465" {
			f.SMTPPort = 465
		}
		if f.IMAPHost == "" {
			f.IMAPHost, f.IMAPPort = p.IMAP, 993
		}
	}
	var err error
	if f.SMTPPort, err = goodPort(f.SMTPPort, 587); err != nil {
		return nil, err
	}
	if f.IMAPPort, err = goodPort(f.IMAPPort, 993); err != nil {
		return nil, err
	}
	m := &store.Mailbox{
		UserID: userID, Assigned: assigned, From: f.From,
		SMTPHost: f.SMTPHost, SMTPPort: f.SMTPPort, SMTPUser: firstNonBlank(strings.TrimSpace(f.SMTPUser), f.From), SMTPPass: f.SMTPPass,
		Security: oneOf(f.Security, "starttls", "ssl", "none"), Auth: oneOf(f.Auth, "auto", "login", "plain"),
		IMAPHost: f.IMAPHost, IMAPPort: f.IMAPPort, IMAPPass: f.IMAPPass, SaveToSent: f.SaveToSent,
	}
	if m.IMAPHost != "" {
		m.IMAPUser = firstNonBlank(strings.TrimSpace(f.IMAPUser), f.From)
	}
	if old != nil {
		m.SenderName, m.Signature = old.SenderName, old.Signature
		if old.Assigned == assigned { // 管理员分配时拿不到本人填的密码，反过来也一样
			if m.SMTPPass == "" && old.SMTPHost == m.SMTPHost && old.SMTPUser == m.SMTPUser && old.Security == m.Security {
				m.SMTPPass = old.SMTPPass
			}
			if m.IMAPPass == "" && f.SMTPPass == "" && old.IMAPHost == m.IMAPHost && old.IMAPUser == m.IMAPUser {
				m.IMAPPass = old.IMAPPass
			}
		}
	}
	if m.SMTPPass == "" {
		return nil, auth.InputError("要填邮箱密码或授权码")
	}
	return m, nil
}

// checkMailbox 试着登录发信和收信服务器，不发信。
func (h *Handler) checkMailbox(c *gin.Context, m *store.Mailbox) error {
	mailer := &services.Mailer{Host: m.SMTPHost, Port: m.SMTPPort, User: m.SMTPUser, Password: m.SMTPPass, From: m.From, Security: m.Security, AuthType: m.Auth}
	if err := mailer.Check(); err != nil {
		return errors.New("发信服务器连不上：" + err.Error())
	}
	if m.CanRead() {
		box, err := services.IMAPMailbox{Host: m.IMAPHost, Port: m.IMAPPort, User: m.IMAPUser, Pass: firstNonBlank(m.IMAPPass, m.SMTPPass)}.Open(c.Request.Context())
		if err != nil {
			return errors.New("收信服务器连不上：" + err.Error())
		}
		box.Close()
	}
	return nil
}

// saveMailboxForm 读表单、测试、保存，我的邮箱和管理员分配共用。返回 nil 表示已经回了错误。
func (h *Handler) saveMailboxForm(c *gin.Context, userID int64, assigned bool) *store.Mailbox {
	var f mailboxForm
	if err := c.ShouldBindJSON(&f); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对"})
		return nil
	}
	old, err := h.store.GetMailbox(userID)
	if err != nil {
		serverError(c, "读取邮箱", err)
		return nil
	}
	m, err := f.build(userID, assigned, old)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return nil
	}
	if !f.SkipTest {
		if err := h.checkMailbox(c, m); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "can_skip": true})
			return nil
		}
	}
	if err := h.store.SaveMailbox(m); err != nil {
		serverError(c, "保存邮箱", err)
		return nil
	}
	return m
}

func serverError(c *gin.Context, what string, err error) {
	log.Printf("[Web] %s失败: %v", what, err)
	c.JSON(http.StatusInternalServerError, gin.H{"error": "系统出错，请稍后再试"})
}

func (h *Handler) ShowMailbox(c *gin.Context) {
	u := currentUser(c)
	m, err := h.store.GetMailbox(u.ID)
	if err != nil {
		log.Printf("[Web] 读取邮箱失败: %v", err)
		c.String(http.StatusInternalServerError, "系统出错，请稍后再试")
		return
	}
	if m == nil {
		m = &store.Mailbox{SMTPPort: 587, IMAPPort: 993, Security: "starttls", Auth: "auto", SaveToSent: true}
	}
	limit, err := h.limitView(u.ID)
	if err != nil {
		log.Printf("[Web] 读取每天的上限失败: %v", err)
		c.String(http.StatusInternalServerError, "系统出错，请稍后再试")
		return
	}
	h.page(c, http.StatusOK, "mailbox.html", gin.H{
		"Limit": limit,
		"Title": "我的邮箱", "Box": m, "CanSend": m.CanSend(), "CanRead": m.CanRead(), "HasPass": m.SMTPPass != "", "HasIMAPPass": m.IMAPPass != "",
		"Provider": smtpProviderName(m.SMTPHost), "Own": true, "SenderName": firstNonBlank(m.SenderName, u.Name),
	})
}

func (h *Handler) SaveMyMailbox(c *gin.Context) {
	u := currentUser(c)
	if old, err := h.store.GetMailbox(u.ID); err != nil {
		serverError(c, "读取邮箱", err)
		return
	} else if old != nil && old.Assigned {
		c.JSON(http.StatusForbidden, gin.H{"error": "这个邮箱是管理员分配的，要改请找管理员"})
		return
	}
	if m := h.saveMailboxForm(c, u.ID, false); m != nil {
		h.auth.Audit(c.Request.Context(), "mailbox.saved", u.ID, u.ID, clientOf(c), m.From)
		c.JSON(http.StatusOK, gin.H{"message": "已保存，马上生效"})
	}
}

// SaveMySignature 改发信人姓名和签名。用分配的邮箱的人也能改。
func (h *Handler) SaveMySignature(c *gin.Context) {
	var req struct {
		Name      string `json:"sender_name"`
		Signature string `json:"signature"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.Name) > 200 || len(req.Signature) > 5000 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "姓名或签名太长"})
		return
	}
	if err := h.store.SaveSignature(currentUser(c).ID, strings.TrimSpace(req.Name), strings.TrimSpace(req.Signature)); err != nil {
		serverError(c, "保存签名", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "签名已保存"})
}

// TestMyMailbox 从自己的邮箱给自己发一封测试信。
func (h *Handler) TestMyMailbox(c *gin.Context) {
	rs, err := h.mySettings(c)
	if err != nil {
		serverError(c, "读取邮箱", err)
		return
	}
	if err := checkSend(rs, 1); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	body := `<html><body><h2>测试邮件</h2><p>邮箱设置正常，可以发信。</p></body></html>`
	mailer := h.mailerFromSettings(rs)
	mailer.Counter = h.mine(c)
	if err := mailer.SendHTMLWithInlineImages(rs.SMTPFrom, brand.Name+" - 测试信", body); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "没发出去：" + err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "测试信已发到 " + rs.SMTPFrom})
}
