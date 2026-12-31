package handlers

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"clanreach/internal/models"
	"clanreach/internal/services"

	"github.com/gin-gonic/gin"
)

// replyTab 判断一封回信放在哪个页签。
func replyTab(r models.InboundReply) string {
	switch {
	case r.Category == services.ReplyOutOfOffice || r.Category == services.ReplyUnsubscribe:
		return "auto"
	}
	return firstNonBlank(r.Category, services.ReplyOther)
}

// needsAction：没回过、不是系统处理和不感兴趣的，算待处理。
func needsAction(r models.InboundReply) bool {
	if r.AnsweredAt != nil || r.ForwardedAt != nil {
		return false
	}
	switch r.Category {
	case services.ReplyOutOfOffice, services.ReplyUnsubscribe, services.ReplyNotInterested:
		return false
	}
	return true
}

var replyTabs = [][2]string{
	{"todo", "待处理"}, {services.ReplyInterested, "有兴趣"}, {services.ReplyPricing, "要价格/样品"}, {services.ReplyLater, "以后再说"},
	{services.ReplyNotInterested, "不感兴趣"}, {"auto", "系统已处理"}, {"all", "全部"},
}

// replyErrorKey 里是刚才没发出去的原因，这时表单里要保留用户写的内容。
const replyErrorKey = "reply_error"

// ShowReplies 是回信页：左边列表，右边这封信和 AI 起草的回复。
func (h *Handler) ShowReplies(c *gin.Context) {
	replies, err := h.mine(c).ListInboundReplies(500)
	if err != nil {
		c.String(http.StatusInternalServerError, "加载回信失败: %v", err)
		return
	}
	tab := c.DefaultQuery("f", "todo")
	q := strings.ToLower(strings.TrimSpace(c.Query("q")))
	counts := map[string]int{}
	var shown []models.InboundReply
	for _, r := range replies {
		if q != "" && !strings.Contains(strings.ToLower(r.ContactEmail+" "+r.AsEmail+" "+r.StoreName+" "+r.FromName), q) {
			continue
		}
		key := replyTab(r)
		counts[key]++
		counts["all"]++
		if needsAction(r) {
			counts["todo"]++
		}
		if tab == "all" || tab == key || (tab == "todo" && needsAction(r)) || (tab == "other" && key == services.ReplyOther) {
			shown = append(shown, r)
		}
	}
	var tabs []gin.H
	for _, t := range replyTabs {
		tabs = append(tabs, gin.H{"Key": t[0], "Label": t[1], "Count": counts[t[0]], "Active": t[0] == tab})
	}
	if counts[services.ReplyOther] > 0 {
		tabs = append(tabs[:len(tabs)-1], gin.H{"Key": "other", "Label": "其他", "Count": counts[services.ReplyOther], "Active": tab == "other"}, tabs[len(tabs)-1])
	}
	maybe, err := h.mine(c).CountPossibleReplies()
	if err != nil {
		c.String(http.StatusInternalServerError, "加载回信失败: %v", err)
		return
	}
	if maybe > 0 || tab == possibleTab {
		tabs = append(tabs, gin.H{"Key": possibleTab, "Label": "可能是客户回信", "Count": maybe, "Active": tab == possibleTab})
	}
	data := gin.H{
		"Title":      "回信",
		"Replies":    shown,
		"Tab":        tab,
		"Query":      c.Query("q"),
		"Tabs":       tabs,
		"Categories": replyCategoryOptions(),
		"ReadOn":     h.mailboxReady(c),
		"Sent":       c.Query("sent") == "1",
		"SendError":  c.Query("error"),
		"Added":      c.Query("added") == "1",
		"Maybe":      maybe,

		"ReminderForm": h.reminderForm(c),
	}
	if tab == possibleTab && c.Param("id") == "" {
		list, err := h.mine(c).ListPossibleReplies()
		if err != nil {
			c.String(http.StatusInternalServerError, "加载回信失败: %v", err)
			return
		}
		data["ShowPossible"] = true
		files := map[int64][]models.Attachment{}
		for _, p := range list {
			if files[p.ID], err = h.mine(c).InboundAttachments(p.SourceID); err != nil {
				c.String(http.StatusInternalServerError, "加载附件失败: %v", err)
				return
			}
		}
		data["PossibleFiles"] = files
		data["Possible"] = list
	}
	idStr := c.Param("id")
	if idStr == "" && len(shown) > 0 && c.Query("q") == "" {
		// 没点哪封时默认打开第一封，但不标成已读。
		idStr = ""
	}
	if idStr != "" {
		id, err := strconv.ParseInt(idStr, 10, 64)
		if err != nil {
			c.String(http.StatusBadRequest, "无效的回信编号")
			return
		}
		r, err := h.mine(c).GetInboundReply(id)
		if err != nil {
			c.String(http.StatusNotFound, "找不到这封回信")
			return
		}
		if !r.IsRead {
			_ = h.mine(c).MarkInboundReplyRead(id)
			r.IsRead = true
			for i := range shown {
				if shown[i].ID == id {
					shown[i].IsRead = true
				}
			}
		}
		answers, _ := h.mine(c).ListInboundAnswers(id)
		if data["Files"], err = h.mine(c).InboundAttachments(r.SourceID); err != nil {
			c.String(http.StatusInternalServerError, "加载附件失败: %v", err)
			return
		}
		data["Selected"] = r
		data["SelectedID"] = id
		data["Answers"] = answers
		data["ReplySubject"] = replySubject(r)
		data["ReplyCC"] = h.store.ReplyAllCC(r.RecipientID, r.ContactEmail)
		data["CanAdd"] = h.canAddReplier(r)
		if r.AccountID != 0 {
			data["Reminders"] = h.accountReminders(c, r.AccountID)
			data["ReminderHint"] = replyReminderHint(r, time.Now().In(zone()))
			data["ReminderStore"] = firstNonBlank(r.StoreName, r.FromName, r.ContactEmail)
		}
		data["Forward"] = h.forwardData(c, id)
		data["CategoryLabel"] = services.ReplyCategoryLabel(r.Category)
		if orig, at := h.originalEmail(r); orig != "" {
			data["Original"] = orig
			data["OriginalAt"] = at
		}
	}
	status := http.StatusOK
	if msg := c.GetString(replyErrorKey); msg != "" {
		status = http.StatusBadRequest
		data["SendError"] = msg
		data["ReplyBody"] = c.PostForm("body")
		data["ReplyOnlyOne"] = len(c.PostFormArray("reply_all")) == 1 // 取消了「回复全部」
		data["Attachments"] = h.postedAttachments(c)
	}
	h.page(c, status, "replies.html", data)
}

// originalEmail 取我们发给对方的那封原信。
func (h *Handler) originalEmail(r *models.InboundReply) (string, *time.Time) {
	if r.CampaignID == 0 {
		return "", nil
	}
	recs, err := h.store.ListRecipients(r.CampaignID)
	if err == nil {
		for _, rc := range recs {
			if rc.ID == r.RecipientID || (r.RecipientID == 0 && strings.EqualFold(rc.Email, r.ContactEmail)) {
				if rc.HTMLBody != "" {
					return rc.HTMLBody, rc.SentAt
				}
				if cp, err := h.store.GetCampaign(r.CampaignID); err == nil {
					return cp.HTMLBody, rc.SentAt
				}
			}
		}
	}
	if cp, err := h.store.GetCampaign(r.CampaignID); err == nil {
		return cp.HTMLBody, nil
	}
	return "", nil
}

// DraftReply 让 AI 按客户来信起草一封回复（写信模型）。
func (h *Handler) DraftReply(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	r, err := h.mine(c).GetInboundReply(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "找不到这封回信"})
		return
	}
	var req struct {
		Note string `json:"note"`
	}
	_ = c.ShouldBindJSON(&req)
	rs, err := h.mySettings(c)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	orig, _ := h.originalEmail(r)
	body, err := h.deepseekFromSettings(rs).DraftReplyTo(r.Body, orig, firstNonBlank(rs.BrandProfile, rs.ProductContext), rs.SenderName, req.Note, h.store.ResearchForEmail(firstNonBlank(r.AsEmail, r.ContactEmail)))
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"body": body})
}

func withScheme(u string) string {
	if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
		return u
	}
	return "http://" + u
}
