package handlers

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"clanreach/internal/auth"
	"clanreach/internal/models"
	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

const maxReminderNote = 200

// reminderView 是页面上的一条提醒。
type reminderView struct {
	store.Reminder
	When    string // 3 月 5 日 15:00
	Tag     string // 过期 2 天 / 今天 / 明天
	TagCls  string
	Mine    bool
	CanEdit bool
	ByOther string // 别人指派来的，写他的名字
}

func canEditReminder(u *auth.User, r store.Reminder) bool {
	return u != nil && (u.ID == r.UserID || u.ID == r.CreatedBy || u.Can(auth.PermUsers))
}

func reminderWhen(date, clock string, now time.Time) string {
	t, err := time.ParseInLocation("2006-01-02", date, now.Location())
	if err != nil {
		return date
	}
	s := monthDayCN(t)
	if t.Year() != now.Year() {
		s = fmt.Sprintf("%d 年 %s", t.Year(), s)
	}
	return strings.TrimSpace(s + " " + clock)
}

func reminderViews(list []store.Reminder, u *auth.User, now time.Time) []reminderView {
	today, _ := time.Parse("2006-01-02", now.Format("2006-01-02"))
	out := make([]reminderView, 0, len(list))
	for _, r := range list {
		if r.Store == "" {
			r.Store = "未命名店铺"
		}
		v := reminderView{Reminder: r, When: reminderWhen(r.Date, r.Time, now), CanEdit: canEditReminder(u, r), Mine: u != nil && u.ID == r.UserID}
		if r.CreatedBy != r.UserID {
			v.ByOther = r.CreatorName
		}
		if day, err := time.Parse("2006-01-02", r.Date); err == nil {
			switch n := int(day.Sub(today).Hours() / 24); {
			case n < 0:
				v.Tag, v.TagCls = fmt.Sprintf("过期 %d 天", -n), "tag-bad"
			case n == 0 && r.Time != "" && r.Due(now):
				v.Tag, v.TagCls = "今天，时间到了", "tag-bad"
			case n == 0:
				v.Tag, v.TagCls = "今天", "tag-warn"
			case n == 1:
				v.Tag, v.TagCls = "明天", "tag-muted"
			}
		}
		out = append(out, v)
	}
	return out
}

// reminderForm 是设提醒的弹窗要的东西：能指派给谁、快捷日期。
func (h *Handler) reminderForm(c *gin.Context) gin.H {
	now := time.Now().In(zone())
	f := gin.H{"Today": now.Format("2006-01-02")}
	for key, preset := range map[string]string{"Tomorrow": "tomorrow", "Week": "week", "Month": "month"} {
		f[key], _ = services.ReminderDay(preset, now)
	}
	if u := currentUser(c); u != nil && h.auth != nil {
		f["Me"] = u.ID
		if users, err := h.auth.Users(c.Request.Context()); err != nil {
			log.Printf("[Web] 读取用户失败: %v", err)
		} else {
			var active []gin.H
			for _, x := range users {
				if x.Active {
					active = append(active, gin.H{"ID": x.ID, "Name": x.Name})
				}
			}
			f["Users"] = active
		}
	}
	return f
}

// accountReminders 是一家店没做完的提醒，谁的都列出来。
func (h *Handler) accountReminders(c *gin.Context, accountID int64) []reminderView {
	list, err := h.store.ListReminders(store.ReminderFilter{AccountID: accountID})
	if err != nil {
		log.Printf("[Web] 读取提醒失败: %v", err)
	}
	return reminderViews(list, currentUser(c), time.Now().In(zone()))
}

// withReminderEvents 把设提醒、做完提醒加进往来记录。只在页面上加，不放进给 AI 写信用的记录里。
func (h *Handler) withReminderEvents(events []store.AccountEvent, accountID int64) []store.AccountEvent {
	list, err := h.store.ListReminders(store.ReminderFilter{AccountID: accountID, WithDone: true})
	if err != nil {
		log.Printf("[Web] 读取提醒失败: %v", err)
		return events
	}
	now := time.Now().In(zone())
	for _, r := range list {
		what := firstNonBlank(r.CreatorName, "有人") + "设了提醒：" + reminderWhen(r.Date, r.Time, now) + " " + r.Note
		if r.UserID != r.CreatedBy && r.UserName != "" {
			what += "（" + r.UserName + "来做）"
		}
		events = append(events, store.AccountEvent{What: what, At: r.CreatedAt})
		if !r.DoneAt.IsZero() {
			events = append(events, store.AccountEvent{What: firstNonBlank(r.DoneByName, "有人") + "做完了提醒：" + r.Note, At: r.DoneAt})
		}
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].At.After(events[j].At) })
	return events[:min(len(events), 40)]
}

// homeReminders 是首页的「今天要做」：自己今天到期和已经过期的。
func (h *Handler) homeReminders(c *gin.Context) gin.H {
	const show = 10
	u := currentUser(c)
	if u == nil {
		return nil
	}
	now := time.Now().In(zone())
	f := store.ReminderFilter{UserID: u.ID, DueBy: now.Format("2006-01-02"), Limit: show}
	list, err := h.store.ListReminders(f)
	n, err2 := h.store.CountReminders(f)
	if err = errors.Join(err, err2); err != nil {
		log.Printf("[Web] 读取提醒失败: %v", err)
		return gin.H{"Failed": true}
	}
	data := gin.H{"Items": reminderViews(list, u, now), "Count": n, "More": n - len(list)}
	if u.Can(auth.PermUsers) {
		data["Orphans"], _ = h.store.CountReminders(store.ReminderFilter{DisabledUser: true})
	}
	return data
}

// navDueReminders 是侧边栏上到期没做的提醒数。
func navDueReminders(me *auth.User) int {
	st := navUnreadStore.Load()
	if st == nil || me == nil {
		return 0
	}
	n, _ := st.CountReminders(store.ReminderFilter{UserID: me.ID, DueBy: time.Now().In(zone()).Format("2006-01-02")})
	return n
}

// replyReminderHint 在客户说「以后再说」时给出设提醒的提示；信里写明了日期就先填上，由用户核对后保存。
func replyReminderHint(r *models.InboundReply, now time.Time) gin.H {
	if r.Category != services.ReplyLater {
		return nil
	}
	hint := gin.H{"Note": "对方说以后再说，再联系一次"}
	if day, words, ok := services.FindLaterDate(r.Body, r.ReceivedAt, now); ok {
		hint["Date"], hint["Words"], hint["Day"] = day.Format("2006-01-02"), words, reminderWhen(day.Format("2006-01-02"), "", now)
	}
	return hint
}

// ShowReminders 是全部没做完的提醒。普通用户看自己的和自己指派出去的，管理员能看所有人的。
func (h *Handler) ShowReminders(c *gin.Context) {
	u := currentUser(c)
	admin := u.Can(auth.PermUsers)
	who := c.DefaultQuery("who", "me")
	var f store.ReminderFilter
	switch {
	case who == "given":
		f.AssignedBy = u.ID
	case who == "all" && admin:
	case who == "off" && admin:
		f.DisabledUser = true
	default:
		who, f.UserID = "me", u.ID
	}
	list, err := h.store.ListReminders(f)
	if err != nil {
		log.Printf("[Web] 读取提醒失败: %v", err)
		c.String(http.StatusInternalServerError, "读取提醒失败，请稍后再试")
		return
	}
	tabs := []gin.H{{"Key": "me", "Label": "我的"}, {"Key": "given", "Label": "我指派给别人的"}}
	if admin {
		tabs = append(tabs, gin.H{"Key": "all", "Label": "所有人的"}, gin.H{"Key": "off", "Label": "已停用的人的"})
	}
	h.page(c, http.StatusOK, "reminders.html", gin.H{"Title": "提醒", "Who": who, "Tabs": tabs,
		"Items": reminderViews(list, u, time.Now().In(zone())), "ReminderForm": h.reminderForm(c)})
}

type reminderInput struct {
	Date   string `json:"date"`
	Time   string `json:"time"`
	Note   string `json:"note"`
	UserID int64  `json:"user_id"`
}

// fill 检查填的内容并写进 r。old 是改之前的，新建时是零值；没改的日期和人不再检查，过期的提醒也能改内容。
func (h *Handler) fillReminder(c *gin.Context, in reminderInput, r *store.Reminder) error {
	now := time.Now().In(zone())
	note := strings.Join(strings.Fields(in.Note), " ")
	if note == "" {
		return errors.New("写一句要做什么")
	}
	if len([]rune(note)) > maxReminderNote {
		return fmt.Errorf("太长了，最多 %d 个字", maxReminderNote)
	}
	date := strings.TrimSpace(in.Date)
	if date != r.Date || date == "" {
		if _, err := time.Parse("2006-01-02", date); err != nil {
			return errors.New("选一个日期")
		}
		if date < now.Format("2006-01-02") {
			return errors.New("这个日期已经过了，选今天或以后的")
		}
		if date > now.AddDate(10, 0, 0).Format("2006-01-02") {
			return errors.New("日期太远了")
		}
	}
	clock := strings.TrimSpace(in.Time)
	if clock != "" {
		t, err := time.Parse("15:04", clock)
		if err != nil {
			return errors.New("时间写得不对，例如 15:30")
		}
		clock = t.Format("15:04")
	}
	who := in.UserID
	if who == 0 {
		who = r.UserID
	}
	if who == 0 {
		who = currentUser(c).ID
	}
	if who != r.UserID {
		if _, err := h.auth.UserByID(c.Request.Context(), who); err != nil {
			return errors.New("选一个启用中的人")
		}
	}
	r.Date, r.Time, r.Note, r.UserID = date, clock, note, who
	return nil
}

func (h *Handler) CreateReminder(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var in reminderInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对"})
		return
	}
	if _, err := h.store.GetAccountByID(id); errors.Is(err, sql.ErrNoRows) {
		c.JSON(http.StatusNotFound, gin.H{"error": "找不到这家店"})
		return
	} else if err != nil {
		serverError(c, "读取客户", err)
		return
	}
	r := store.Reminder{AccountID: id}
	if err := h.fillReminder(c, in, &r); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if _, err := h.mine(c).CreateReminder(r); err != nil {
		serverError(c, "设提醒", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "已设提醒：" + reminderWhen(r.Date, r.Time, time.Now().In(zone()))})
}

// openReminder 取出要改的那条，顺便检查能不能改。出错时已经回了页面，返回 false。
func (h *Handler) openReminder(c *gin.Context) (store.Reminder, bool) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	r, err := h.store.GetReminder(id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		c.JSON(http.StatusNotFound, gin.H{"error": store.ErrReminderDone.Error()})
	case err != nil:
		serverError(c, "读取提醒", err)
	case !canEditReminder(currentUser(c), r):
		c.JSON(http.StatusForbidden, gin.H{"error": "这是别人的提醒，只有他自己、设提醒的人和管理员能改"})
	default:
		return r, true
	}
	return r, false
}

func reminderResult(c *gin.Context, msg string, err error) {
	switch {
	case errors.Is(err, store.ErrReminderDone):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
	case err != nil:
		serverError(c, "改提醒", err)
	default:
		c.JSON(http.StatusOK, gin.H{"message": msg})
	}
}

func (h *Handler) UpdateReminder(c *gin.Context) {
	r, ok := h.openReminder(c)
	if !ok {
		return
	}
	var in reminderInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对"})
		return
	}
	if err := h.fillReminder(c, in, &r); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	reminderResult(c, "已保存", h.store.UpdateReminder(r))
}

func (h *Handler) FinishReminder(c *gin.Context) {
	if r, ok := h.openReminder(c); ok {
		reminderResult(c, "做完了", h.mine(c).FinishReminder(r.ID))
	}
}

// SnoozeReminder 从今天起往后推，写了几点的还是那个钟点。
func (h *Handler) SnoozeReminder(c *gin.Context) {
	r, ok := h.openReminder(c)
	if !ok {
		return
	}
	var req struct {
		To string `json:"to"`
	}
	_ = c.ShouldBindJSON(&req)
	now := time.Now().In(zone())
	day, err := services.ReminderDay(req.To, now)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "选推迟到哪天"})
		return
	}
	r.Date = day
	reminderResult(c, "推迟到 "+reminderWhen(r.Date, r.Time, now), h.store.UpdateReminder(r))
}

func (h *Handler) DeleteReminder(c *gin.Context) {
	if r, ok := h.openReminder(c); ok {
		reminderResult(c, "已删除", h.store.DeleteReminder(r.ID))
	}
}

// TransferUserReminders 把一个人没做完的提醒转给另一个启用中的人。
func (h *Handler) TransferUserReminders(c *gin.Context) {
	var req struct {
		To int64 `json:"to"`
	}
	_ = c.ShouldBindJSON(&req)
	from := userParam(c)
	to, err := h.auth.UserByID(c.Request.Context(), req.To)
	if err != nil || req.To == from {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请选一个启用中的人来接手"})
		return
	}
	n, err := h.store.TransferReminders(from, to.ID)
	if err != nil {
		serverError(c, "转交提醒", err)
		return
	}
	h.auth.Audit(c.Request.Context(), "reminders.transferred", currentUser(c).ID, from, clientOf(c), strconv.FormatInt(n, 10)+" 条转给 "+to.Name)
	c.JSON(http.StatusOK, gin.H{"message": strconv.FormatInt(n, 10) + " 条提醒已转给 " + to.Name})
}
