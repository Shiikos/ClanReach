package handlers

import (
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

// 每天发送上限、预热和域名检查的页面和接口。规则在 services/send_limit.go。

// dnsResolver 查发信域名的记录，测试时换成假的。
var dnsResolver services.TXTResolver = net.DefaultResolver

// domainCheckSlots 限制同时有几个检查在跑，免得连点把服务器拖住。
var domainCheckSlots = make(chan struct{}, 4)

// saveLimit 读表单并保存一个人的上限，本人和管理员代设共用。返回空表示已经回了错误。
func (h *Handler) saveLimit(c *gin.Context, userID int64) string {
	var req struct {
		Limit  int  `json:"daily_limit"`
		Warmup bool `json:"warmup"`
	}
	bad := func(msg string) string {
		c.JSON(http.StatusBadRequest, gin.H{"error": msg})
		return ""
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Limit < 0 || req.Limit > services.MaxDailyLimit {
		return bad(fmt.Sprintf("每天最多发几封，要填 0 到 %d 之间的整数。0 表示不限制", services.MaxDailyLimit))
	}
	if req.Warmup && req.Limit == 0 {
		return bad("打开预热时要填每天的上限，预热会慢慢加到这个数")
	}
	if err := h.store.SetSendLimit(userID, store.SendLimit{Limit: req.Limit, Warmup: req.Warmup}); err != nil {
		if errors.Is(err, store.ErrNoMailbox) {
			return bad("先填好邮箱，再设上限")
		}
		serverError(c, "保存每天的上限", err)
		return ""
	}
	if req.Limit == 0 {
		return "不限制"
	}
	if req.Warmup {
		return fmt.Sprintf("每天 %d 封，预热", req.Limit)
	}
	return fmt.Sprintf("每天 %d 封", req.Limit)
}

// SaveMyLimit 改自己邮箱的上限。管理员分配的邮箱只有管理员能改。
func (h *Handler) SaveMyLimit(c *gin.Context) {
	u := currentUser(c)
	if m, err := h.store.GetMailbox(u.ID); err != nil {
		serverError(c, "读取邮箱", err)
		return
	} else if m != nil && m.Assigned {
		c.JSON(http.StatusForbidden, gin.H{"error": "这个邮箱是管理员分配的，上限要请管理员改"})
		return
	}
	if v := h.saveLimit(c, u.ID); v != "" {
		h.auth.Audit(c.Request.Context(), "mailbox.limit", u.ID, u.ID, clientOf(c), v)
		c.JSON(http.StatusOK, gin.H{"message": "已保存，马上生效"})
	}
}

// SaveUserLimit 管理员改自己分配出去的邮箱的上限。本人自己填的邮箱由本人改。
func (h *Handler) SaveUserLimit(c *gin.Context) {
	id := userParam(c)
	m, err := h.store.GetMailbox(id)
	if err != nil {
		serverError(c, "读取邮箱", err)
		return
	}
	if m == nil || !m.Assigned {
		c.JSON(http.StatusBadRequest, gin.H{"error": "只能改管理员分配的邮箱。本人自己填的，请他在「我的邮箱」里改"})
		return
	}
	if v := h.saveLimit(c, id); v != "" {
		h.auth.Audit(c.Request.Context(), "mailbox.limit", currentUser(c).ID, id, clientOf(c), v)
		c.JSON(http.StatusOK, gin.H{"message": "已保存，马上生效"})
	}
}

// CheckMyDomain 查自己发信邮箱的域名。只查自己的，不能拿来查别的域名。
func (h *Handler) CheckMyDomain(c *gin.Context) {
	var req struct {
		Selector string `json:"selector"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对"})
		return
	}
	sel := strings.ToLower(strings.TrimSpace(req.Selector))
	if sel != "" && !services.ValidDKIMSelector(sel) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "selector 只能有字母、数字、点、横线和下划线，例如 selector1"})
		return
	}
	m, err := h.store.GetMailbox(currentUser(c).ID)
	if err != nil {
		serverError(c, "读取邮箱", err)
		return
	}
	domain := ""
	if m != nil {
		_, domain, _ = strings.Cut(strings.Trim(m.From, "<> "), "@")
	}
	if domain == "" || !strings.Contains(domain, ".") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "先填好发信邮箱，再检查域名"})
		return
	}
	select {
	case domainCheckSlots <- struct{}{}:
		defer func() { <-domainCheckSlots }()
	default:
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "正在检查的人有点多，过几秒再试"})
		return
	}
	c.JSON(http.StatusOK, services.CheckSendingDomain(c.Request.Context(), dnsResolver, domain, m.SMTPHost, sel))
}

// limitView 是上限表单要的数据。
func (h *Handler) limitView(userID int64) (gin.H, error) {
	l, err := h.store.GetSendLimit(userID)
	if err != nil {
		return nil, err
	}
	q, err := h.store.As(userID).MySendQuota()
	if err != nil {
		return nil, err
	}
	return gin.H{"Limit": l.Limit, "Warmup": l.Warmup, "Q": q, "Max": services.MaxDailyLimit, "Suggested": services.SuggestedDailyLimit,
		"Start": services.WarmupStart, "Step": services.WarmupStep,
		// 几个人用同一个邮箱，别人设得更小。
		"Shared": q.Limited() && q.Limit != l.Limit}, nil
}

// campaignQuota 是一轮用的邮箱今天的上限和用量。负责人停用或没有邮箱时当作不限制，反正也发不了。
func (h *Handler) campaignQuota(campaignID int64) (services.SendQuota, error) {
	st, err := h.store.CampaignSender(campaignID)
	if errors.Is(err, store.ErrNoMailbox) || errors.Is(err, store.ErrOwnerDisabled) {
		return services.SendQuota{}, nil
	}
	if err != nil {
		return services.SendQuota{}, err
	}
	return st.MySendQuota()
}

// limitPlanText 说明按现在的上限 n 封要几天发完；不限制时为空。
func limitPlanText(q services.SendQuota, n int) string {
	if !q.Limited() || n <= 0 {
		return ""
	}
	days := q.Days(n)
	var s string
	switch {
	case q.Full():
		s = fmt.Sprintf("今天已经发满上限 %d 封。这 %d 封从明天开始发，大约要 %d 天发完", q.Today, n, days)
	case days == 1:
		s = fmt.Sprintf("今天还能发 %d 封，够发完这 %d 封", q.Left(), n)
	default:
		s = fmt.Sprintf("今天还能发 %d 封。按现在的上限，%d 封大约要 %d 天发完，每天自动接着发，不用再点", q.Left(), n, days)
	}
	if q.Warming() {
		s += fmt.Sprintf("（预热第 %d 天，今天最多 %d 封，会慢慢加到 %d 封）", q.WarmupDay, q.Today, q.Limit)
	}
	return s + "。"
}

// limitHoldText 说明一轮为什么停着、什么时候接着发、还剩几位。
func limitHoldText(hold store.LimitHold, now time.Time) string {
	at, today := hold.Resume.In(zone()), services.DayStart(now)
	tail := fmt.Sprintf("，还剩 %d 位", hold.Left)
	clock := at.Format("15:04")
	switch {
	case !at.After(now):
		return "昨天到上限停下了，马上自动继续" + tail
	case services.DayStart(at).Equal(today):
		return "昨天到上限了，今天 " + clock + " 自动继续" + tail
	case services.DayStart(at).Equal(services.NextDayStart(now)):
		return "今天到上限了，明天 " + clock + " 自动继续" + tail
	}
	return "到每天的上限了，" + monthDayCN(at) + " " + clock + " 起自动继续" + tail
}

// holdOf 取一轮停着的情况；没有停着时 ok 为 false。
func (h *Handler) holdOf(campaignID int64) (store.LimitHold, bool) {
	holds, err := h.store.LimitHolds()
	if err != nil {
		log.Printf("[Web] 读取到上限的轮次失败: %v", err)
	}
	x, ok := holds[campaignID]
	return x, ok
}

// sendStartedText 是点了发送以后告诉用户的话。
func (h *Handler) sendStartedText(campaignID int64, n int) string {
	if hold, ok := h.holdOf(campaignID); ok {
		return limitHoldText(hold, time.Now())
	}
	s := fmt.Sprintf("已开始发送 %d 封邮件", n)
	if q, err := h.campaignQuota(campaignID); err == nil && q.Limited() && n > q.Left() {
		s += fmt.Sprintf("。今天还能发 %d 封，剩下的明天自动接着发", q.Left())
	}
	return s
}

// addLimitInfo 给轮次详情页补上上限的说明。
func (h *Handler) addLimitInfo(campaignID int64, pending int, data gin.H) {
	if hold, ok := h.holdOf(campaignID); ok {
		data["LimitHold"] = limitHoldText(hold, time.Now())
		data["StatusText"], data["StatusCls"] = "到每天上限，自动继续", "tag-warn"
	}
	if q, err := h.campaignQuota(campaignID); err == nil {
		data["LimitPlan"] = limitPlanText(q, pending)
	} else {
		log.Printf("[Web] 读取每天的上限失败: %v", err)
	}
	if n, err := h.store.FollowupsHeldToday(campaignID); err == nil && n > 0 {
		data["FollowupHeld"] = n
	}
}

// holdNewSend 今天已经发满时，直接把刚占下的一轮排到明天。返回 true 表示已经排好，不用再开始发。
func (h *Handler) holdNewSend(campaignID int64) (bool, error) {
	now := time.Now()
	q, err := h.campaignQuota(campaignID)
	if err != nil || !q.Full() {
		return false, err
	}
	_, left, err := h.store.HoldForDailyLimit(campaignID, now)
	if err != nil {
		return false, err
	}
	return left > 0, nil
}
