package handlers

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"time"

	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

// ChooseAB 是轮次页上 A/B 测试的三个按钮：现在就用 A 版、用 B 版发给剩下的人，或再等 24 小时。
func (h *Handler) ChooseAB(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的活动 ID"})
		return
	}
	var req struct {
		Choice    string `json:"choice"`
		WaitHours int    `json:"wait_hours"` // 页面上看到的等待时间，防止点两次加两次
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.Choice != "A" && req.Choice != "B" && req.Choice != "wait") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的请求数据"})
		return
	}
	if req.Choice == "wait" {
		at, err := h.store.ExtendABWait(id, req.WaitHours, time.Now())
		if err != nil {
			abError(c, err)
			return
		}
		when := at.In(zone()).Format("1 月 2 日 15:04")
		_ = h.store.AddSystemLog("info", "abtest", fmt.Sprintf("活动 #%d 的 A/B 测试手动加了等待时间，改到 %s 看结果", id, when))
		c.JSON(http.StatusOK, gin.H{"message": "好的，改到 " + when + " 看结果"})
		return
	}

	campaign, err := h.store.GetCampaign(id)
	if err != nil {
		abError(c, err)
		return
	}
	// 选了马上就要接着发，邮箱用不了就先说清楚。
	if campaign.Status == "ab_testing" {
		if _, err := h.SendOptions(id); err != nil {
			c.JSON(sendStatus(err), gin.H{"error": err.Error()})
			return
		}
	}
	moved, was, err := h.store.ChooseABVersion(id, req.Choice)
	if err != nil {
		abError(c, err)
		return
	}
	_ = h.store.AddSystemLog("info", "abtest", fmt.Sprintf("活动 #%d「%s」手动选了用 %s 版，剩下 %d 位", id, campaign.Name, req.Choice, moved))
	msg := fmt.Sprintf("好的，剩下的 %d 位都用 %s 版。", moved, req.Choice)
	switch was {
	case "ab_testing":
		msg += "一分钟内开始发。"
		if q, err := h.campaignQuota(id); err == nil {
			msg += limitPlanText(q, int(moved))
		}
	case "scheduled":
		msg += "还是按原来排好的时间发。"
	default:
		msg += "这一轮是草稿，点「发送」才会开始。"
	}
	c.JSON(http.StatusOK, gin.H{"message": msg})
}

func abError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		c.JSON(http.StatusNotFound, gin.H{"error": "活动不存在"})
	case errors.Is(err, store.ErrABDecided), errors.Is(err, store.ErrABSending), errors.Is(err, store.ErrABChanged):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
	default:
		log.Printf("[ABTest] 手动操作没生效: %v", err)
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	}
}

// abView 把 A/B 成绩整理成活动页要显示的样子。
func abView(r *store.ABResult) gin.H {
	v := gin.H{
		"Winner": r.Winner, "Note": r.Note, "WaitHours": r.WaitHours,
		// 只有真的比出来了才写「胜出」；没有记录怎么定的，是旧规则定的，照旧显示。
		"Won":      r.Winner != "" && (r.Outcome == store.ABWon || r.Outcome == ""),
		"SubjectA": r.SubjectA, "SubjectB": r.SubjectB,
		"SentA": r.SentA, "SentB": r.SentB, "ReplyA": r.ReplyA, "ReplyB": r.ReplyB,
		"ReplyRateA": ratePct(r.ReplyA, r.SentA), "ReplyRateB": ratePct(r.ReplyB, r.SentB),
		"OpenRateA": ratePct(r.OpenA, r.SentA), "OpenRateB": ratePct(r.OpenB, r.SentB),
	}
	switch {
	case r.Winner != "" && r.Outcome == store.ABNoDiff:
		v["Head"] = "没比出明显差别，剩下的人按原版（A 版）发"
	case r.Winner != "" && r.Outcome == store.ABManual:
		v["Head"] = fmt.Sprintf("手动选了 %s 版，剩下的人都用 %s 版", r.Winner, r.Winner)
	case r.Winner != "":
		v["Head"] = fmt.Sprintf("%s 版胜出，剩下的人都用 %s 版", r.Winner, r.Winner)
	}
	if r.Winner != "" {
		return v
	}

	rest := r.Hold + r.TestLeft
	v["Rest"], v["MinSent"], v["MinReplies"] = rest, store.ABMinSent, store.ABMinReplies
	v["Small"] = r.GroupA < store.ABMinSent || r.GroupB < store.ABMinSent
	v["GroupA"], v["GroupB"] = r.GroupA, r.GroupB
	at := r.DecideAt()
	switch {
	case r.Status == "sending":
		v["Head"] = "测试组正在发"
		v["Hint"] = "等测试组这一批发完，就可以在这里手动选。"
	case r.Status != "ab_testing":
		v["Head"] = fmt.Sprintf("测试组还有 %d 封没发", r.TestLeft)
		v["Hint"] = fmt.Sprintf("测试组发完后等 %d 小时看结果。也可以不等了，现在就选一版：测试组没发的和剩下的人都用这一版，发送时间不变。", r.WaitHours)
		v["CanChoose"] = rest > 0
	case at == nil:
		v["Head"] = "测试组一封都没发出去"
		v["Hint"] = "没有结果可看，系统不会自动往下发。先重试发送失败的，或者自己选一版。"
		v["CanChoose"] = rest > 0
	default:
		v["Head"] = "约 " + at.In(zone()).Format("1 月 2 日 15:04") + " 看结果"
		v["CanChoose"] = rest > 0
		v["CanWait"] = r.WaitHours+24 <= store.ABMaxWaitHours
	}
	return v
}
