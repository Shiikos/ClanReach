package handlers

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"clanreach/internal/models"
	"clanreach/internal/services"

	"github.com/gin-gonic/gin"
)

// 客户换邮箱回信、可能是客户的来信：在回信页确认。收信那边见 services/reply_match.go。

const possibleTab = "maybe"

// canAddReplier：对方是用另一个邮箱回的，而且这个邮箱还不在客户库里。
func (h *Handler) canAddReplier(r *models.InboundReply) bool {
	if r.AsEmail == "" || r.AccountID == 0 {
		return false
	}
	_, err := h.store.GetContactByEmail(r.ContactEmail)
	return errors.Is(err, sql.ErrNoRows)
}

// AddReplierContact 把来信的邮箱加成这家店的联系人。
func (h *Handler) AddReplierContact(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	r, err := h.mine(c).GetInboundReply(id)
	if err != nil {
		c.String(http.StatusNotFound, "找不到这封回信")
		return
	}
	back := fmt.Sprintf("/replies/%d", id)
	fail := func(msg string) { c.Redirect(http.StatusSeeOther, back+"?error="+url.QueryEscape(msg)) }
	email := services.SanitizeEmail(r.ContactEmail)
	switch {
	case r.AccountID == 0:
		fail("这家店不在客户库里，请先到「客户」里添加")
		return
	case r.AsEmail == "" || !services.IsPlausibleEmail(email):
		fail("这个邮箱不能加为联系人")
		return
	}
	if other, err := h.store.GetContactByEmail(email); err == nil {
		if other.AccountID != r.AccountID {
			fail("这个邮箱已经在另一家店里了。要放到这家店，先在那家店把这个人删掉或拆分。")
			return
		}
		c.Redirect(http.StatusSeeOther, back+"?added=1")
		return
	} else if !errors.Is(err, sql.ErrNoRows) {
		fail("读取联系人失败，请重试")
		return
	}
	name := strings.TrimSpace(r.FromName)
	if strings.Contains(name, "@") || len([]rune(name)) > 80 {
		name = ""
	}
	ct, _, err := h.store.UpsertContactFields(email, r.AccountID, name, "")
	if err != nil {
		fail("添加失败：" + err.Error())
		return
	}
	// 和客户详情里手动加人一样：这家店已经分了 TO / 抄送时，新加的人默认抄送。
	if ct.ID > 0 && ct.AccountID == r.AccountID {
		_ = h.store.AddNewContactAsCC(ct.ID)
	}
	_ = h.store.AddSystemLog("info", "crm", fmt.Sprintf("把 %s 加成了「%s」的联系人（他用这个邮箱回了发给 %s 的信）", email, firstNonBlank(r.StoreName, r.AsEmail), r.AsEmail))
	c.Redirect(http.StatusSeeOther, back+"?added=1")
}

// classifyReply 和自动收信用同一套分类：配了 AI 用 AI，没配用关键词。
func (h *Handler) classifyReply(subject, body string, received time.Time) services.ReplyClass {
	if rs, err := h.store.ResolveSettings(h.cfg); err == nil {
		return AIClientFromSettings(rs).ClassifyReply(subject, body, received)
	}
	cl, _ := services.RuleClassifyReply(subject, body, received)
	return cl
}

// ConfirmPossibleReply 用户确认是客户回信：和自动对上的一样处理（停跟进、分类、退订）。
func (h *Handler) ConfirmPossibleReply(c *gin.Context) {
	st := h.mine(c)
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	p, err := st.GetPossibleReply(id)
	if err != nil {
		c.String(http.StatusNotFound, "找不到这封信")
		return
	}
	if p.StatusNew {
		_, err := services.ApplyReply(st, p.InboundReply, h.classifyReply(p.Subject, p.Body, p.ReceivedAt), true)
		if err == nil {
			err = st.FinishPossibleReply(id, true)
		}
		if err != nil {
			c.String(http.StatusInternalServerError, "保存失败，请重试: %v", err)
			return
		}
	}
	if rid, err := st.InboundReplyIDBySource(p.SourceID); err == nil {
		c.Redirect(http.StatusSeeOther, fmt.Sprintf("/replies/%d?f=all", rid))
		return
	}
	c.Redirect(http.StatusSeeOther, "/replies?f="+possibleTab)
}

// DismissPossibleReply 用户说不是客户回信：清空存下的内容，客户状态不变。
func (h *Handler) DismissPossibleReply(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if _, err := h.mine(c).GetPossibleReply(id); err != nil {
		c.String(http.StatusNotFound, "找不到这封信")
		return
	}
	if err := h.mine(c).FinishPossibleReply(id, false); err != nil {
		c.String(http.StatusInternalServerError, "保存失败，请重试: %v", err)
		return
	}
	h.CleanAttachments()
	c.Redirect(http.StatusSeeOther, "/replies?f="+possibleTab)
}
