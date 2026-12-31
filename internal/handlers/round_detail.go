package handlers

import (
	"fmt"
	"time"

	"clanreach/internal/models"
	"clanreach/internal/services"

	"github.com/gin-gonic/gin"
)

type personRow struct {
	models.Recipient
	Result    string
	ResultCls string
	Group     string // replied / opened / none / bad / wait
	Variant   string
	Snippet   string
	// 客户库里对应的店（按邮箱实时查，客户库改了这里跟着变）
	Linked      bool
	AccountID   int64
	StoreName   string
	ContactName string
	OldName     string // 发信时写的名字，和客户库现在不一样才填
}

// addRoundDetail 给「这一轮的详情」补上四个页签要的数据。
func (h *Handler) addRoundDetail(c *gin.Context, campaign *models.CampaignWithStats, recipients []models.Recipient, data gin.H) {
	tab := c.DefaultQuery("tab", "result")
	switch tab {
	case "people", "follow", "more":
	default:
		tab = "result"
	}
	data["Tab"] = tab

	variants, _ := h.store.RecipientVariants(campaign.ID)
	rs, _ := h.resolveSettings()
	base := ""
	if rs != nil {
		base = rs.BaseURL
	}
	byEmail, _ := h.store.CustomersByEmail()
	forwarded, _ := h.store.ForwardedRecipients(campaign.ID)
	counts := map[string]int{}
	rows := make([]personRow, 0, len(recipients))
	for _, r := range recipients {
		p := personRow{Recipient: r, Variant: variants[r.ID]}
		if rc, ok := linkPerson(r, byEmail); ok {
			p.Linked, p.AccountID, p.StoreName, p.ContactName = true, rc.AccountID, rc.StoreName, rc.ContactName
			if p.StoreName == "" {
				p.StoreName = "未命名店铺"
			}
			p.OldName = oldNameIfChanged(r.Name, rc)
		}
		if p.Variant == "W" {
			p.Variant = "胜出版"
			if ab, ok := data["AB"].(gin.H); ok && ab["Won"] == false {
				p.Variant = fmt.Sprintf("%v（剩下的人）", ab["Winner"])
			}
		}
		switch r.Status {
		case "replied":
			p.Result, p.ResultCls, p.Group = "回复了", "tag-ok", "replied"
		case "read":
			p.Result, p.ResultCls, p.Group = "打开过", "tag-muted", "opened"
		case "sent":
			p.Result, p.ResultCls, p.Group = "没打开", "tag-none", "none"
		case "failed":
			p.Result, p.ResultCls, p.Group = "发送失败", "tag-bad", "bad"
		case "bounced":
			p.Result, p.ResultCls, p.Group = "地址无效", "tag-bad", "bad"
		case "skipped":
			p.Result, p.ResultCls, p.Group = "已跳过", "tag-none", "wait"
		case "scheduled":
			p.Result, p.ResultCls, p.Group = "已排期", "tag-warn", "wait"
		case "ab_hold":
			p.Result, p.ResultCls, p.Group = "等 A/B 结果", "tag-warn", "wait"
		default:
			p.Result, p.ResultCls, p.Group = "待发送", "tag-warn", "wait"
		}
		if forwarded[r.ID] && p.Group == "replied" {
			p.Result, p.ResultCls = "已转销售", "tag-sales"
		}
		counts[p.Group]++
		rows = append(rows, p)
	}
	data["People"] = rows
	if tab == "result" {
		data["ByCountry"], data["ByType"] = h.reviewTables([]int64{campaign.ID})
	}
	data["PeopleCounts"] = counts
	data["TrackBase"] = base

	sums, _ := h.store.CampaignReplySummaries()
	sum := sums[campaign.ID]
	replied := sum.Replied
	if replied == 0 {
		replied = campaign.Stats.Replied
	}
	data["RepliedStores"] = replied
	data["SalesStores"] = sum.Sales

	label, cls := roundStatus(*campaign)
	data["StatusText"] = label
	data["StatusCls"] = cls
	if dates, err := h.store.CampaignSendDates(); err == nil {
		if t, ok := dates[campaign.ID]; ok {
			data["StatusText"] = label + " · " + monthDayCN(t)
		}
	}
	if campaign.Status == "scheduled" && campaign.ScheduledAt != nil {
		data["StatusText"] = "定于 " + campaign.ScheduledAt.In(zone()).Format("1 月 2 日 15:04") + " 发出"
	}
	data["CanSend"] = campaign.Stats.Pending > 0 && campaign.Status != "sending" && campaign.Status != "scheduled"
	data["DefaultAt"] = time.Now().In(zone()).Add(24 * time.Hour).Truncate(time.Hour).Format("2006-01-02T15:04")
	data["IsAI"] = campaign.Source == models.CampaignSourceAIOutreach || campaign.Source == models.CampaignSourceAIPersonalized
	data["TrackWarn"] = services.IsLocalBaseURL(base)
	if p, a, err := h.store.GetCampaignPurpose(campaign.ID); err == nil {
		data["Purpose"] = p
		data["Audience"] = a
	}
	data["PreviewSubject"] = campaign.Subject
	data["PreviewBody"] = campaign.HTMLBody
	if campaign.HTMLBody == "" {
		for _, r := range recipients {
			if r.HTMLBody != "" {
				data["PreviewSubject"] = r.Subject
				data["PreviewBody"] = r.HTMLBody
				data["PreviewNote"] = fmt.Sprintf("这一轮是 AI 逐个写的，下面是写给 %s 的那封。", r.Email)
				break
			}
		}
	}
}
