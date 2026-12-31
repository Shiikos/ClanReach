package handlers

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"clanreach/internal/models"
	"clanreach/internal/services"

	"github.com/gin-gonic/gin"
)

// CampaignContent 给写信页「用上次的信改」取一轮的主题和正文。
func (h *Handler) CampaignContent(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	cp, err := h.store.GetCampaign(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "这一轮不存在"})
		return
	}
	if cp.Source == models.CampaignSourceAIPersonalized {
		c.JSON(http.StatusBadRequest, gin.H{"error": "这一轮是 AI 逐个写的，没有统一的正文"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"subject": cp.Subject, "html": services.ExtractBodyHTML(cp.HTMLBody)})
}

// PreviewOpener 写信页右边预览用：给某一家写（或改写）个性化开头。
func (h *Handler) PreviewOpener(c *gin.Context) {
	var req struct {
		Email   string `json:"email"`
		Store   string `json:"store"`
		Country string `json:"country"`
		Text    string `json:"text"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对"})
		return
	}
	p := h.recipientProfile(req.Email)
	if p.Store == "" {
		p.Store = req.Store
	}
	if p.Country == "" {
		p.Country = req.Country
	}
	if p.Website == "" {
		p.Website = services.GuessWebsiteFromEmail(req.Email)
	}
	key := strings.ToLower(strings.TrimSpace(p.Store + "|" + p.City + "|" + p.Website))
	if t := strings.TrimSpace(req.Text); t != "" {
		// 用户在预览里改了这一句：发送时就用改过的。
		intros.set(key, t)
		c.JSON(http.StatusOK, gin.H{"opener": t})
		return
	}
	v := h.personalIntro(p)
	if v == "" {
		c.JSON(http.StatusOK, gin.H{"opener": "", "note": "AI 没写出来（可能没配 AI 或这家没有店名），发送时这一句会去掉。"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"opener": v})
}

// TestSendDraft 写信页「先发一封给我看看」：按某位收件人的资料换好占位符，发到指定邮箱。
func (h *Handler) TestSendDraft(c *gin.Context) {
	var req struct {
		To      string  `json:"to"`
		Sample  string  `json:"sample"`
		Subject string  `json:"subject"`
		HTML    string  `json:"html"`
		Files   []int64 `json:"attachments"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对"})
		return
	}
	to := strings.TrimSpace(req.To)
	if !services.IsPlausibleEmail(to) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请填一个能收信的邮箱"})
		return
	}
	if strings.TrimSpace(req.Subject) == "" || strings.TrimSpace(req.HTML) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "主题和正文都要写"})
		return
	}
	rs, err := h.mySettings(c)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	r := models.Recipient{Email: req.Sample}
	p := h.recipientProfile(req.Sample)
	r.Name = p.Name
	body := services.PersonalizeForSend(services.WrapEmailHTML(req.HTML), r)
	subj := services.MergeFields(req.Subject, p, "")
	files, err := h.mine(c).LoadAttachments(req.Files)
	if err != nil {
		code, msg := attachErr(err)
		c.JSON(code, gin.H{"error": msg})
		return
	}
	mailer := h.mailerFromSettings(rs)
	mailer.Counter = h.mine(c)
	if _, err := mailer.SendMail(services.Envelope{To: to, Attachments: files, Kind: services.SendTest}, "[测试] "+subj, body); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "没发出去：" + err.Error()})
		return
	}
	_ = h.store.AddSystemLog("info", "campaign_send", fmt.Sprintf("写信页发了一封测试信到 %s", to))
	c.JSON(http.StatusOK, gin.H{"message": "已发到 " + to})
}

// defaultFollowup 是确认发送页勾了「7 天后自动跟进一次」时用的跟进信。
func defaultFollowup(subject, sender string) models.CampaignFollowup {
	sign := "Best regards"
	if s := strings.TrimSpace(sender); s != "" {
		sign += ",<br>" + s
	}
	return models.CampaignFollowup{
		Step: 1, DelayDays: 7, Condition: models.FollowupConditionUnreplied, Status: "active",
		Subject:  "Re: " + subject,
		HTMLBody: "<p>Hi {名字},</p><p>Just bringing this back to the top of your inbox in case it got buried. Would it be worth a quick look?</p><p>" + sign + "</p>",
	}
}
