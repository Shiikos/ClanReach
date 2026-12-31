package handlers

import (
	"net"
	"net/http"
	"strings"
	"time"

	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

type smtpPreset struct {
	Name, Host, Port, Sec, Auth, IMAP string
}

var smtpPresets = map[string]smtpPreset{
	"m365":   {"Microsoft 365", "smtp.office365.com", "587", "starttls", "login", "outlook.office365.com"},
	"gmail":  {"Gmail", "smtp.gmail.com", "587", "starttls", "auto", "imap.gmail.com"},
	"exmail": {"腾讯企业邮", "smtp.exmail.qq.com", "465", "ssl", "auto", "imap.exmail.qq.com"},
	"qq":     {"QQ 邮箱", "smtp.qq.com", "465", "ssl", "auto", "imap.qq.com"},
	"163":    {"网易 163", "smtp.163.com", "465", "ssl", "auto", "imap.163.com"},
}

// detectSMTP 按邮箱域名（必要时查 MX 记录）认出是哪家邮箱。认不出返回空。
func detectSMTP(email string) (smtpPreset, bool) {
	at := strings.LastIndex(email, "@")
	if at < 0 {
		return smtpPreset{}, false
	}
	domain := strings.ToLower(email[at+1:])
	switch domain {
	case "gmail.com", "googlemail.com":
		return smtpPresets["gmail"], true
	case "outlook.com", "hotmail.com", "live.com", "msn.com":
		return smtpPresets["m365"], true
	case "qq.com", "foxmail.com":
		return smtpPresets["qq"], true
	case "163.com":
		return smtpPresets["163"], true
	}
	type res struct {
		mx []*net.MX
	}
	ch := make(chan res, 1)
	go func() {
		mx, _ := net.LookupMX(domain)
		ch <- res{mx}
	}()
	select {
	case r := <-ch:
		for _, m := range r.mx {
			h := strings.ToLower(m.Host)
			switch {
			case strings.Contains(h, "outlook.com") || strings.Contains(h, "protection.outlook"):
				return smtpPresets["m365"], true
			case strings.Contains(h, "google.com") || strings.Contains(h, "googlemail"):
				return smtpPresets["gmail"], true
			case strings.Contains(h, "exmail.qq") || strings.Contains(h, "qq.com"):
				return smtpPresets["exmail"], true
			case strings.Contains(h, "163.com"):
				return smtpPresets["163"], true
			}
		}
	case <-time.After(4 * time.Second):
	}
	return smtpPreset{}, false
}

// ShowWelcome 是第一次打开时的三步引导：发件邮箱、AI、转给谁。
func (h *Handler) ShowWelcome(c *gin.Context) {
	rs, err := h.mySettings(c)
	if err != nil {
		c.String(http.StatusInternalServerError, "加载设置失败: %v", err)
		return
	}
	c.HTML(http.StatusOK, "welcome.html", gin.H{
		"Title":        "第一次使用",
		"From":         rs.SMTPFrom,
		"HasPass":      store.HasSecret(rs.SMTPPass),
		"SMTPProvider": smtpProviderName(rs.SMTPHost),
		"Provider":     firstNonBlank(rs.AIProvider, "deepseek"),
		"HasAIKey":     store.HasSecret(rs.DeepSeekAPIKey) || store.HasSecret(rs.GeminiAPIKey) || store.HasSecret(rs.VertexCredentials),
		"WriteModel":   rs.AIWritingModel,
		"Sales":        strings.Join(rs.SalesEmails, "\n"),
		"Step":         c.DefaultQuery("step", "1"),
	})
}

// WelcomeSave 保存引导里某一步填的内容。
func (h *Handler) WelcomeSave(c *gin.Context) {
	var req struct {
		Step       string `json:"step"`
		Email      string `json:"email"`
		Password   string `json:"password"`
		Provider   string `json:"provider"`
		Key        string `json:"key"`
		WriteModel string `json:"write_model"`
		Sales      string `json:"sales"`
		Done       bool   `json:"done"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对"})
		return
	}
	set := func(k, v string) bool {
		if err := h.store.SetSetting(k, v); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return false
		}
		return true
	}
	resp := gin.H{"message": "已保存"}
	switch req.Step {
	case "smtp":
		u := currentUser(c)
		old, err := h.store.GetMailbox(u.ID)
		if err != nil {
			serverError(c, "读取邮箱", err)
			return
		}
		f := mailboxForm{From: req.Email, SMTPPass: req.Password, SaveToSent: true}
		if old != nil && strings.EqualFold(old.From, strings.TrimSpace(req.Email)) { // 没换邮箱，留着原来的服务器设置
			f.SMTPHost, f.SMTPPort, f.SMTPUser, f.Security, f.Auth, f.SaveToSent = old.SMTPHost, old.SMTPPort, old.SMTPUser, old.Security, old.Auth, old.SaveToSent
			f.IMAPHost, f.IMAPPort, f.IMAPUser = old.IMAPHost, old.IMAPPort, old.IMAPUser
		}
		m, err := f.build(u.ID, false, old)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if err := h.store.SaveMailbox(m); err != nil {
			serverError(c, "保存邮箱", err)
			return
		}
		h.auth.Audit(c.Request.Context(), "mailbox.saved", u.ID, u.ID, clientOf(c), m.From)
		resp["provider"] = smtpProviderName(m.SMTPHost)
	case "ai":
		prov := req.Provider
		switch prov {
		case "deepseek", "gemini":
		default:
			c.JSON(http.StatusBadRequest, gin.H{"error": "引导里只能选 DeepSeek 或 Gemini，其他到设置页填"})
			return
		}
		if !set(store.KeyAIProvider, prov) {
			return
		}
		if k := strings.TrimSpace(req.Key); k != "" {
			key := store.KeyDeepSeekAPIKey
			if prov == "gemini" {
				key = store.KeyGeminiAPIKey
			}
			if !set(key, k) {
				return
			}
		}
		if !set(store.KeyAIWritingModel, strings.TrimSpace(req.WriteModel)) {
			return
		}
	case "sales":
		if !set(store.KeySalesEmails, strings.Join(store.SplitEmails(req.Sales), "\n")) {
			return
		}
	}
	if req.Done {
		if !set(store.KeyOnboardingDone, "1") {
			return
		}
	}
	c.JSON(http.StatusOK, resp)
}

// ShowGuide 是「使用说明」页。
func (h *Handler) ShowGuide(c *gin.Context) {
	h.page(c, http.StatusOK, "guide.html", gin.H{"Title": "使用说明"})
}
