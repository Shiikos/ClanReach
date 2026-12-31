package handlers

import (
	"clanreach/internal/services"
	"fmt"
	"net/http"
	"strings"
	"time"

	"clanreach/internal/auth"
	"clanreach/internal/models"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

// zone 是系统时区，页面上的时间都按它显示。
func zone() *time.Location { return services.ScheduleLocation() }

// roundRow 是首页、统计页里「一轮」的概况。
type roundRow struct {
	ID          int64
	Name        string
	Subject     string
	Status      string
	StatusLabel string
	StatusClass string
	DateText    string
	SentAt      time.Time
	Total       int
	Sent        int
	Failed      int
	Bounced     int
	Read        int
	Replied     int
	Sales       int
	ReadRate    string
	IsAI        bool
	Busy        bool // 发送中，不能编辑删除
	Archived    bool
	ABTesting   bool
	LimitHold   string // 到每天上限停着时，说明什么时候接着发
}

func roundStatus(c models.CampaignWithStats) (string, string) {
	switch c.Status {
	case "draft":
		return "草稿", "tag-muted"
	case "scheduled":
		return "已排期", "tag-warn"
	case "sending":
		return "发送中", "tag-warn"
	case "ab_testing":
		return "A/B 测试中", "tag-sales"
	case "sent":
		return "已发送", "tag-ok"
	}
	return c.Status, "tag-muted"
}

func shortDate(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.In(zone()).Format("2006-01-02")
}

func monthDayCN(t time.Time) string {
	t = t.In(zone())
	return fmt.Sprintf("%d 月 %d 日", int(t.Month()), t.Day())
}

func relTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d 小时前", int(d.Hours()))
	case d < 48*time.Hour:
		return "昨天"
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%d 天前", int(d.Hours()/24))
	}
	return monthDayCN(t)
}

// buildRounds 把活动列表整理成「一轮一轮」，带回复家数和转销售家数。
func (h *Handler) buildRounds() ([]roundRow, error) {
	campaigns, err := h.store.ListCampaigns()
	if err != nil {
		return nil, err
	}
	sums, _ := h.store.CampaignReplySummaries()
	dates, _ := h.store.CampaignSendDates()
	archived, _ := h.store.ArchivedCampaignIDs()
	holds, _ := h.store.LimitHolds()
	out := make([]roundRow, 0, len(campaigns))
	for _, c := range campaigns {
		label, cls := roundStatus(c)
		r := roundRow{
			ID: c.ID, Name: c.Name, Subject: c.Subject, Status: c.Status, StatusLabel: label, StatusClass: cls,
			Total: c.Stats.Total, Sent: c.Stats.Sent, Failed: c.Stats.Failed, Bounced: c.Stats.Bounced, Read: c.Stats.Read,
			Replied: sums[c.ID].Replied, Sales: sums[c.ID].Sales, ReadRate: store.ReadRate(c.Stats),
			IsAI: c.Source == models.CampaignSourceAIOutreach || c.Source == models.CampaignSourceAIPersonalized,
			Busy: c.Status == "sending", ABTesting: c.Status == "ab_testing", Archived: archived[c.ID],
		}
		if r.Replied < c.Stats.Replied && sums[c.ID].Replied == 0 {
			r.Replied = c.Stats.Replied
		}
		if hold, ok := holds[c.ID]; ok {
			r.LimitHold = limitHoldText(hold, time.Now())
			r.StatusLabel, r.StatusClass = "到每天上限，自动继续", "tag-warn"
		}
		if t, ok := dates[c.ID]; ok {
			r.SentAt = t
			r.DateText = shortDate(t)
		} else if c.ScheduledAt != nil && c.Status == "scheduled" {
			r.DateText = "定于 " + c.ScheduledAt.In(zone()).Format("01-02 15:04")
		} else {
			r.DateText = "创建于 " + shortDate(c.CreatedAt)
		}
		out = append(out, r)
	}
	return out, nil
}

type homeStep struct {
	Name  string
	Sub   string
	Class string // done / cur / half
}

// ListCampaigns 是首页：这一轮做到哪了、下一步做什么、新回信、以前的几轮。
func (h *Handler) ListCampaigns(c *gin.Context) {
	rs, _ := h.mySettings(c)
	rounds, err := h.buildRounds()
	if err != nil {
		c.String(http.StatusInternalServerError, "加载活动失败: %v", err)
		return
	}
	smtpReady := rs != nil && rs.SMTPHost != "" && rs.SMTPFrom != ""
	// 第一次打开、什么都没设置时，先去三步引导。
	if !smtpReady && len(rounds) == 0 && rs != nil && !rs.OnboardingDone && c.Query("skip") == "" && currentUser(c).Can(auth.PermSettings) {
		c.Redirect(http.StatusSeeOther, "/welcome")
		return
	}

	var cur *roundRow
	for i := range rounds {
		if rounds[i].Status != "draft" && !rounds[i].Archived {
			cur = &rounds[i]
			break
		}
	}
	if cur == nil && len(rounds) > 0 {
		cur = &rounds[0]
	}
	// 首页只放最近 3 轮，其余在「轮次」页。
	var others []roundRow
	moreRounds := 0
	for _, r := range rounds {
		if r.Archived || (cur != nil && r.ID == cur.ID) {
			continue
		}
		if len(others) < 3 {
			others = append(others, r)
		} else {
			moreRounds++
		}
	}

	unread, _ := h.mine(c).CountUnreadInboundReplies()
	all, _ := h.mine(c).ListInboundReplies(50)
	var newReplies []gin.H
	for _, r := range all {
		if r.IsRead || r.Category == "out_of_office" || r.Category == "unsubscribe" {
			continue
		}
		name := firstNonBlank(r.StoreName, r.FromName, r.ContactEmail)
		newReplies = append(newReplies, gin.H{"ID": r.ID, "Store": name, "Snippet": snippet(r.Body, 120), "Time": relTime(r.ReceivedAt)})
		if len(newReplies) == 5 {
			break
		}
	}

	// 发送失败提醒：所有轮次里还没重试成功的失败数。
	var failRound *roundRow
	failTotal := 0
	for i := range rounds {
		if rounds[i].Failed > 0 {
			failTotal += rounds[i].Failed
			if failRound == nil {
				failRound = &rounds[i]
			}
		}
	}

	data := gin.H{
		"Title":      "首页",
		"Cur":        cur,
		"Others":     others,
		"MoreRounds": moreRounds,
		"AllRounds":  len(rounds),
		"NewReplies": newReplies,
		"Unread":     unread,
		"FailRound":  failRound,
		"FailTotal":  failTotal,
		"SMTPReady":  smtpReady,

		"Reminders":    h.homeReminders(c),
		"ReminderForm": h.reminderForm(c),
	}
	if currentUser(c).Can(auth.PermSettings) {
		data["BackupTrouble"] = h.backupTrouble()
	}
	if cur != nil {
		steps, next := h.roundProgress(cur, unread)
		data["Steps"] = steps
		data["Next"] = next
	}
	h.page(c, http.StatusOK, "index.html", data)
}

// roundProgress 算出这一轮的四步进度和「下一步」。
func (h *Handler) roundProgress(r *roundRow, unread int) ([]homeStep, gin.H) {
	steps := []homeStep{
		{Name: "1 名单", Sub: fmt.Sprintf("%d 家", r.Total), Class: "done"},
		{Name: "2 写信", Sub: "已写好", Class: "done"},
		{Name: "3 发送"},
		{Name: "4 看回信"},
	}
	detail := fmt.Sprintf("/campaigns/%d", r.ID)
	var next gin.H
	switch r.Status {
	case "draft":
		steps[2].Sub, steps[2].Class = "还没发出", "cur"
		steps[3].Sub = "发出后开始"
		next = gin.H{"Eyebrow": "下一步", "Title": "这一轮还没发出", "Action": "去发送", "Link": detail}
	case "scheduled":
		steps[2].Sub, steps[2].Class = "已排期，到点自动发", "cur"
		steps[3].Sub = "发出后开始"
		next = gin.H{"Eyebrow": "等待中", "Title": "已经排好时间，到点会自动发出", "Action": "查看这一轮", "Link": detail}
	case "sending":
		steps[2].Sub, steps[2].Class = fmt.Sprintf("发送中 %d / %d", r.Sent, r.Total), "cur"
		steps[3].Sub = "发出后开始"
		next = gin.H{"Eyebrow": "进行中", "Title": fmt.Sprintf("正在发送，已发出 %d 封", r.Sent), "Action": "查看进度", "Link": detail}
	default:
		steps[2].Sub, steps[2].Class = fmt.Sprintf("已发出 %d 封", r.Sent), "done"
		steps[3].Class = "half cur"
		steps[3].Name = "4 看回信 · 进行中"
		steps[3].Sub = h.followupHint(r.ID)
		switch {
		case unread > 0:
			next = gin.H{"Eyebrow": "下一步", "Title": fmt.Sprintf("有 %d 封新回信等你看", unread), "Action": "去看回信", "Link": "/replies"}
		case r.Failed > 0:
			next = gin.H{"Eyebrow": "下一步", "Title": fmt.Sprintf("有 %d 封没发出去", r.Failed), "Action": "去重试", "Link": detail}
		default:
			next = gin.H{"Eyebrow": "现在", "Title": "暂时没有新回信，回信到了会出现在这里", "Action": "开始新一轮", "Link": "/campaigns/new"}
		}
	}
	if r.LimitHold != "" {
		steps[2].Sub, steps[2].Class = fmt.Sprintf("已发出 %d / %d，到上限了", r.Sent, r.Total), "cur"
		next = gin.H{"Eyebrow": "自动继续", "Title": r.LimitHold, "Action": "查看这一轮", "Link": detail}
	}
	return steps, next
}

func (h *Handler) followupHint(campaignID int64) string {
	fs, err := h.store.ListCampaignFollowups(campaignID)
	if err != nil {
		return "回信会自动出现在「回信」里"
	}
	for _, f := range fs {
		if f.Status != "active" {
			continue
		}
		who := "没回的"
		if f.Condition == models.FollowupConditionUnread {
			who = "没打开的"
		}
		return fmt.Sprintf("第 %d 天自动跟进%s", f.DelayDays, who)
	}
	return "没有设自动跟进"
}

func firstNonBlank(v ...string) string {
	for _, s := range v {
		if strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func snippet(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func timeOf(v interface{}) (time.Time, bool) {
	switch t := v.(type) {
	case time.Time:
		return t, !t.IsZero()
	case *time.Time:
		if t == nil || t.IsZero() {
			return time.Time{}, false
		}
		return *t, true
	}
	return time.Time{}, false
}

// shortTimeAny 显示「12-10 15:02」，今年以前的带年份。模板里 time.Time 和 *time.Time 都能用。
func shortTimeAny(v interface{}) string {
	t, ok := timeOf(v)
	if !ok {
		return "—"
	}
	t = t.In(zone())
	if t.Year() != time.Now().In(zone()).Year() {
		return t.Format("2006-01-02 15:04")
	}
	return t.Format("01-02 15:04")
}

func relTimeAny(v interface{}) string {
	t, ok := timeOf(v)
	if !ok {
		return ""
	}
	return relTime(t)
}
