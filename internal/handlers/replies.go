package handlers

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"

	"clanreach/internal/models"
	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

func replyFilterKey(category string) string {
	switch category {
	case services.ReplyOutOfOffice, services.ReplyUnsubscribe:
		return "auto"
	case "":
		return services.ReplyOther
	}
	return category
}

func replyCategoryOptions() []gin.H {
	var out []gin.H
	for _, c := range []string{services.ReplyInterested, services.ReplyPricing, services.ReplyLater, services.ReplyNotInterested,
		services.ReplyOutOfOffice, services.ReplyUnsubscribe, services.ReplyOther} {
		out = append(out, gin.H{"Value": c, "Label": services.ReplyCategoryLabel(c)})
	}
	return out
}

// SetReplyCategory 手动改一封回信的分类。改成「退订」时同时加入永久不发名单。
func (h *Handler) SetReplyCategory(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.String(http.StatusBadRequest, "无效的回信编号")
		return
	}
	r, err := h.mine(c).GetInboundReply(id)
	if err != nil {
		c.String(http.StatusNotFound, "找不到这封回信")
		return
	}
	cat := c.PostForm("category")
	if services.ReplyCategoryLabel(cat) == "未分类" {
		c.String(http.StatusBadRequest, "无效的分类")
		return
	}
	if err := h.mine(c).SetInboundReplyCategory(id, cat); err != nil {
		c.String(http.StatusInternalServerError, "保存失败: %v", err)
		return
	}
	msg := fmt.Sprintf("回信 #%d（%s）的分类改成了「%s」", id, r.ContactEmail, services.ReplyCategoryLabel(cat))
	if cat == services.ReplyUnsubscribe {
		for _, e := range []string{r.ContactEmail, r.AsEmail} { // 换了邮箱回的，原来那个也不能再发
			if e == "" {
				continue
			}
			if err := h.store.AddDoNotContact(e, "手动标为退订"); err != nil {
				c.String(http.StatusInternalServerError, "加入永久不发名单失败，请重试: %v", err)
				return
			}
		}
		msg += "，已加入永久不发名单"
	}
	_ = h.store.AddSystemLog("info", "crm", msg)
	c.Redirect(http.StatusSeeOther, fmt.Sprintf("/replies/%d", id))
}

func replySubject(r *models.InboundReply) string {
	subj := strings.TrimSpace(r.Subject)
	if subj == "" {
		subj = strings.TrimSpace(r.OriginalSubject)
	}
	lower := strings.ToLower(subj)
	if strings.HasPrefix(lower, "re:") || strings.HasPrefix(lower, "回复：") || strings.HasPrefix(lower, "回复:") {
		return subj
	}
	return "Re: " + subj
}

// SendReplyToCustomer 在系统里回复客户：用自己的发信邮箱发出，并接上原来的对话。
func (h *Handler) SendReplyToCustomer(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.String(http.StatusBadRequest, "无效的回信编号")
		return
	}
	back := fmt.Sprintf("/replies/%d", id)
	// 没发出去时原样显示写好的内容和附件，改一下就能再发。
	fail := func(msg string) {
		c.Set(replyErrorKey, msg)
		h.ShowReplies(c)
	}
	r, err := h.mine(c).GetInboundReply(id)
	if err != nil {
		c.String(http.StatusNotFound, "找不到这封回信")
		return
	}
	body := strings.TrimSpace(c.PostForm("body"))
	if body == "" {
		fail("回复内容不能为空")
		return
	}
	subject := strings.TrimSpace(c.PostForm("subject"))
	if subject == "" {
		subject = replySubject(r)
	}
	// 默认回复全部：页面上取消勾选「回复全部」时只回这个人。
	replyAll := true
	if vals := c.PostFormArray("reply_all"); len(vals) > 0 {
		replyAll = false
		for _, v := range vals {
			if v == "1" {
				replyAll = true
			}
		}
	}
	if err := h.sendCustomerReply(h.mine(c), r, subject, body, "网页", replyAll, attachmentIDs(c)); err != nil {
		fail(err.Error())
		return
	}
	c.Redirect(http.StatusSeeOther, back+"?sent=1")
}

// sendCustomerReply 用自己的发信邮箱回复一封客户回信（网页和 MCP 共用）。body 是纯文本。
func (h *Handler) sendCustomerReply(st *store.Store, r *models.InboundReply, subject, body, via string, replyAll bool, attachments []int64) error {
	rs, err := st.ResolveSettings(h.cfg)
	if err != nil {
		return fmt.Errorf("读取发信设置失败: %w", err)
	}
	if err := checkSend(rs, 1); err != nil {
		return err
	}
	files, err := st.LoadAttachments(attachments)
	if err != nil {
		_, msg := attachErr(err)
		return errors.New(msg)
	}
	mailer := h.mailerFromSettings(rs)
	mailer.Counter = st
	var cc []string
	if replyAll {
		cc = h.store.ReplyAllCC(r.RecipientID, r.ContactEmail)
	}
	res, err := mailer.SendMail(services.Envelope{To: r.ContactEmail, CC: cc, InReplyTo: r.OriginalMessageID, Attachments: files, Kind: services.SendReply}, subject, plainTextToHTML(body))
	if err != nil {
		log.Printf("[reply] 回复 %s 失败: %v", r.ContactEmail, err)
		return fmt.Errorf("发送失败: %w", err)
	}
	if err := st.RecordInboundAnswer(r.ID, body, res.MessageID, r.ContactEmail, res.CC, attachments); err != nil {
		log.Printf("[reply] 记录回复出错 inbound=%d: %v", r.ID, err)
	}
	who := r.ContactEmail
	if len(res.CC) > 0 {
		who += "（抄送 " + strings.Join(res.CC, ", ") + "）"
	}
	_ = h.store.AddSystemLog("info", "reply", fmt.Sprintf("已通过%s回复客户 %s", via, who))
	return nil
}
