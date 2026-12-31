package handlers

import (
	"database/sql"
	"fmt"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"

	"clanreach/internal/models"
	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

type customerRow struct {
	ID       int64
	Store    string
	Name     string
	Email    string
	Region   string // 州；不在美国的显示国家
	Intent   string
	IntentCl string
	Last     string
	Status   string
	Thin     bool
	Grade    string
	GradeAI  bool // AI 评的
	Grading  bool // 正在评
	Owner    string
}

// intentLevel 把意向分换成 高 / 中 / 低；从没发过信、还是默认分的显示 —。分数本身不给用户看。
func intentLevel(score int, status string) (string, string) {
	if status == store.AccountStatusNew && score == 50 {
		return "—", "tag-none"
	}
	switch {
	case score >= 70:
		return "高", "tag-high"
	case score >= 30:
		return "中", "tag-mid"
	}
	return "低", "tag-low"
}

func intentScore(level string) (int, bool) {
	switch level {
	case "高", "high":
		return 80, true
	case "中", "mid":
		return 55, true
	case "低", "low":
		return 10, true
	}
	return 0, false
}

// ListCustomers 是客户页：左边列表，右边详情或写信。
func (h *Handler) ListCustomers(c *gin.Context) {
	h.renderCustomers(c, 0)
}

func (h *Handler) renderCustomers(c *gin.Context, selID int64) {
	flt := customerFilterFrom(c)
	list, err := h.listFilteredCustomers(flt)
	if err != nil {
		c.String(http.StatusInternalServerError, "加载客户列表失败: %v", err)
		return
	}
	if u := currentUser(c); u != nil {
		list.mineFirst(u.ID)
	}
	noQuery := flt
	noQuery.Query = ""
	batch := h.store.CurrentGradeBatch()
	// 「补全」按钮一起管两件事：缺资料的补信息，没评级的由 AI 评级。一家店两样都缺只算一家。
	thinOn, ungradedOn := flt.Thin == "1", flt.has(dimGrade, services.RegionBlank)
	fillable, toGrade, both := 0, 0, 0
	if (thinOn || ungradedOn) && batch.Active == 0 {
		missing := map[int64]bool{}
		ids, _ := h.store.AccountsMissingInfo(store.MissingInfoLimit, h.canSearch())
		for _, id := range ids {
			missing[id] = true
		}
		ungraded := h.store.UngradedIDs()
		for _, id := range ungraded {
			if missing[id] {
				both++
			}
		}
		fillable, toGrade = len(ids), len(ungraded)
	}
	data := gin.H{
		"Title":       "客户",
		"Rows":        list.Rows,
		"TotalText":   list.totalText(flt),
		"NoContact":   list.NoContact,
		"Query":       flt.Query,
		"Filtered":    flt.active(),
		"FilterQuery": template.URL(flt.query()),
		"NoQueryHref": "/customers" + noQuery.query(),
		"ClearHref":   "/customers" + customerFilter{Dealer: flt.Dealer, Query: flt.Query}.query(),
		"Hidden":      noQuery.params(),
		"Tabs":        list.Tabs,
		"Groups":      list.Groups,
		"Active":      list.Active,
		"PanelOpen":   c.Query("panel") != "",
		"ThinOn":      thinOn,
		"FillOn":      thinOn || ungradedOn,
		"Fillable":    fillable,
		"ToGrade":     toGrade,
		"BothMissing": both,
		"Todo":        fillable + toGrade - both,
		"Batch":       batch,
		"BatchDone":   batch.Done(),
		"BatchSlow":   h.pace.slow(),
		"Troubles":    h.health.Troubles(),
		// 从「开始新一轮」过来选客户。名字和勾选存在浏览器里，这里只管显示提示条。
		"Pick": c.Query("pick") != "",

		"ReminderForm": h.reminderForm(c),
		"Owners":       list.Owners,
	}
	if selID > 0 {
		panel, err := h.customerPanel(c, selID)
		if err == nil {
			data["Sel"] = panel
		}
	}
	h.page(c, http.StatusOK, "customers.html", data)
}

// ShowCustomer 打开一家店：整页时是客户页加右侧详情；partial=1 时只给右侧面板。
func (h *Handler) ShowCustomer(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.String(http.StatusBadRequest, "无效的客户 ID")
		return
	}
	if c.Query("partial") != "1" {
		h.renderCustomers(c, id)
		return
	}
	panel, err := h.customerPanel(c, id)
	if err != nil {
		if err == sql.ErrNoRows {
			c.String(http.StatusNotFound, "这家店不存在")
			return
		}
		c.String(http.StatusInternalServerError, "加载失败: %v", err)
		return
	}
	c.HTML(http.StatusOK, "customer_panel", panel)
}

type panelContact struct {
	models.Contact
	Role      string // primary / cc / 空
	CCOff     bool
	Removed   bool
	STO       string
	Intent    string
	IntentCls string
	// WhatsApp：这个人自己的号码。WhatsAppSaved = 单独填过的；没填时用他自己的电话。
	WhatsAppSaved string
	WhatsAppNum   string
	WhatsAppURL   string
	// 打电话用：原样号码、默认区号、显示写法；没有电话时为空。
	Call callTarget
	// 编辑表单里的号码框
	Nums contactNumbers
}

// waLink 是客户详情顶部「WhatsApp」里可以选的一项。
type waLink struct {
	Label string
	Num   string
	URL   string
}

// customerPanel 是页面上的客户详情：在 customerPanelData 之外，加上和当前登录的人有关的部分。
func (h *Handler) customerPanel(c *gin.Context, id int64) (gin.H, error) {
	d, err := h.customerPanelData(id)
	if err != nil {
		return nil, err
	}
	d["Owner"] = h.ownerPanel(id)
	d["Reminders"] = h.accountReminders(c, id)
	d["Events"] = h.withReminderEvents(d["Events"].([]store.AccountEvent), id)
	return d, nil
}

func (h *Handler) customerPanelData(id int64) (gin.H, error) {
	account, err := h.store.GetAccountByID(id)
	if err != nil {
		return nil, err
	}
	_ = h.store.NormalizeAccountRoles(id)
	contacts, err := h.store.ListContactsByAccountID(id)
	if err != nil {
		return nil, err
	}
	roles := map[int64]store.MailGroupMember{}
	grouped := false
	if g, err := h.store.AccountMailGroup(id); err == nil {
		for _, m := range g {
			roles[m.ContactID] = m
			if m.Role != "" {
				grouped = true
			}
		}
	}
	var people []panelContact
	waSaved, _ := h.store.ContactWhatsAppByAccount(id)
	top := 0
	var primary *models.Contact
	for i, ct := range contacts {
		if i == 0 {
			primary = &contacts[0]
		}
		if ct.Score > top {
			top = ct.Score
		}
		m := roles[ct.ID]
		pc := panelContact{Contact: ct, Role: m.Role, CCOff: m.CCOff, Removed: m.Removed}
		pc.WhatsAppSaved = waSaved[ct.ID]
		if u := services.WhatsAppURL(firstNonBlank(pc.WhatsAppSaved, ct.Phone), account.Country); u != "" {
			pc.WhatsAppURL = u
			pc.WhatsAppNum = "+" + strings.TrimPrefix(u, "https://wa.me/")
		}
		pc.Nums = h.newContactNumbers(ct.Phone, pc.WhatsAppSaved, account.Country)
		pc.Call = h.newCallTarget(firstNonBlank(ct.ManagerName, ct.Email), ct.Phone, account.Country, ct.ID)
		if m.Role == store.RolePrimary {
			primary = &contacts[i]
		}
		if hour, samples, err := h.store.GetSTOHourForEmail(ct.Email); err == nil {
			if samples > 0 {
				pc.STO = fmt.Sprintf("%s %02d:00 左右（按 %d 次打开）", services.ScheduleZoneLabel(), hour, samples)
			} else {
				pc.STO = "还没有打开记录"
			}
		}
		people = append(people, pc)
	}
	acts, _ := h.store.AccountActivities()
	act := acts[id]
	if act.Status == "" {
		act.Status = store.AccountStatusNew
	}
	level, levelCls := intentLevel(top, act.Status)
	for i := range people {
		people[i].Intent, people[i].IntentCls = intentLevel(people[i].Score, act.Status)
	}
	statusLabel, statusCls := accountStatusLabel(act.Status)
	events, _ := h.store.AccountEvents(id, 30)
	notes, _ := h.store.GetAccountNotes(id)
	dnc, _ := h.store.AccountDoNotContact(id)
	phone := firstNonBlank(account.Phone)
	if phone == "" && primary != nil {
		phone = primary.Phone
	}
	name := account.DisplayName
	if name == "" || name == "未命名店铺" {
		name = firstNonBlank(account.Domain, "未命名店铺")
	}
	dialCode, phoneLocal := services.ParsePhoneForEdit(phone, account.Country)
	// WhatsApp 跟人走：每个有号码的联系人一项（TO 排最前），同一个号码只列一次；
	// 店铺电话放最后，只在它跟所有人的号码都不一样时才列。
	var waLinks []waLink
	seenWA := map[string]bool{}
	addWA := func(label, num, url string) {
		if url == "" || seenWA[url] {
			return
		}
		seenWA[url] = true
		waLinks = append(waLinks, waLink{Label: label, Num: num, URL: url})
	}
	for pass := 0; pass < 2; pass++ {
		for _, p := range people {
			if (pass == 0) != (p.Role == store.RolePrimary) || p.Removed {
				continue
			}
			addWA(firstNonBlank(p.ManagerName, p.Email), p.WhatsAppNum, p.WhatsAppURL)
		}
	}
	if u := services.WhatsAppURL(account.Phone, account.Country); u != "" {
		addWA("店铺电话", "+"+strings.TrimPrefix(u, "https://wa.me/"), u)
	}
	// 打电话：跟 WhatsApp 一样按人列，TO 排最前，同一个号码只列一次，店铺电话放最后。
	var callTargets []callTarget
	seenCall := map[string]bool{}
	addCall := func(t callTarget) {
		key := firstNonBlank(t.Number, digitsOnly(t.Raw))
		if key == "" || seenCall[key] {
			return
		}
		seenCall[key] = true
		callTargets = append(callTargets, t)
	}
	for pass := 0; pass < 2; pass++ {
		for _, p := range people {
			if (pass == 0) != (p.Role == store.RolePrimary) {
				continue
			}
			addCall(p.Call)
		}
	}
	storeCall := h.newCallTarget("店铺电话", account.Phone, account.Country, 0)
	addCall(storeCall)
	var calls []callView
	if logs, err := h.store.AccountCallLogs(id, 5); err == nil {
		var open []store.CallLog
		for _, l := range logs {
			if l.EndedAt == "" && services.CallActive(l.Status) {
				open = append(open, l)
			}
		}
		if len(open) > 0 {
			h.syncCallLogs(open)
			logs, _ = h.store.AccountCallLogs(id, 5)
		}
		texts := h.store.CallLogsWithTranscript(id)
		for _, l := range logs {
			v := callLogView(l)
			v.HasText = texts[l.ID]
			calls = append(calls, v)
		}
	}
	grade, gradeJob := h.store.AccountGradeInfo(id), h.store.GradeJob(id)
	gradeNote := ""
	if gradeJob.Status == "done" && grade.AI {
		gradeNote = gradeJob.Note
	}
	gradeErr := ""
	if gradeJob.Status == "failed" && (gradeJob.Kind == store.GradeJobOne || grade.Grade == "") {
		gradeErr = gradeJob.Error
	}
	return gin.H{
		"PhoneOn":     h.phoneOn(),
		"AssistOn":    h.setting(keyAssistOff) != "1",
		"CallTargets": callTargets,
		"StoreCall":   storeCall,
		"Calls":       calls,
		"Account":     account,
		"Name":        name,
		"People":      people,
		"NewNums":     h.newContactNumbers("", "", account.Country),
		"Grouped":     grouped,
		"Dealer":      h.store.IsAccountDealer(id),
		"Grade":       grade.Grade,
		"GradeAI":     grade.AI,
		"Grading":     gradeJob.Busy(),
		"GradeErr":    gradeErr,
		"GradeNote":   gradeNote,
		"Extra":       h.store.GetStoreExtra(id),
		"ResearchAt":  researchAt(h.store, id),
		"Primary":     primary,
		"Intent":      level,
		"IntentCls":   levelCls,
		"StatusLabel": statusLabel,
		"StatusCls":   statusCls,
		"Phone":       phone,
		"WALinks":     waLinks,
		"Events":      events,
		"Notes":       notes,
		"DNC":         dnc,
		"DialCodes":   services.DialCodeOptions(),
		"DialCode":    dialCode,
		"PhoneLocal":  phoneLocal,
		"Now":         time.Now().In(zone()).Add(24 * time.Hour).Truncate(time.Hour).Format("2006-01-02T15:04"),
	}, nil
}

func accountStatusLabel(s string) (string, string) {
	switch s {
	case store.AccountStatusReplied:
		return "回复了", "tag-ok"
	case store.AccountStatusSales:
		return "已转销售", "tag-sales"
	case store.AccountStatusBounce:
		return "发不出去", "tag-bad"
	case store.AccountStatusUnsub:
		return "退订", "tag-muted"
	case store.AccountStatusNone:
		return "没回复", "tag-muted"
	}
	return "还没发过", "tag-warn"
}

// SetCustomersIntent 手动改意向（单家或批量）。
func (h *Handler) SetCustomersIntent(c *gin.Context) {
	var req struct {
		AccountIDs []int64 `json:"account_ids"`
		Level      string  `json:"level"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.AccountIDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "先选店铺"})
		return
	}
	score, ok := intentScore(req.Level)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "意向只能是 高、中、低"})
		return
	}
	n, err := h.store.SetAccountsIntent(req.AccountIDs, score)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": fmt.Sprintf("已改成意向%s", req.Level), "updated": n})
}

// SaveCustomerNotes 保存一家店的备注。
func (h *Handler) SaveCustomerNotes(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Notes string `json:"notes"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对"})
		return
	}
	if err := h.store.SetAccountNotes(id, strings.TrimSpace(req.Notes)); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "备注已保存"})
}

// SetCustomerDealer 标记或取消「老客户」。
func (h *Handler) SetCustomerDealer(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		On bool `json:"on"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对"})
		return
	}
	if err := h.store.SetAccountDealer(id, req.On); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetCustomerDoNotContact 「不再给这家发」，或者撤销。
func (h *Handler) SetCustomerDoNotContact(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		On bool `json:"on"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对"})
		return
	}
	if _, err := h.store.SetAccountDoNotContact(id, req.On); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	msg := "以后不会再给这家发信"
	if !req.On {
		msg = "已恢复，可以再给这家发信"
	}
	_ = h.store.AddSystemLog("info", "crm", fmt.Sprintf("店铺 #%d：%s", id, msg))
	c.JSON(http.StatusOK, gin.H{"message": msg})
}

// AddCustomerContact 给一家店添加联系人。
func (h *Handler) AddCustomerContact(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Email       string `json:"email"`
		ManagerName string `json:"manager_name"`
		Phone       string `json:"phone"`
		WhatsApp    string `json:"whatsapp"`
		// 表单里选的国家区号，不带 +
		PhoneCode    string `json:"phone_code"`
		WhatsAppCode string `json:"whatsapp_code"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对"})
		return
	}
	email := services.SanitizeEmail(strings.ToLower(strings.TrimSpace(req.Email)))
	if !services.IsPlausibleEmail(email) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "邮箱格式不对"})
		return
	}
	account, err := h.store.GetAccountByID(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "这家店不存在"})
		return
	}
	phone, err := contactNumber(req.Phone, req.PhoneCode, account.Country)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "电话" + err.Error()})
		return
	}
	wa, err := contactNumber(req.WhatsApp, req.WhatsAppCode, account.Country)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "WhatsApp " + err.Error()})
		return
	}
	if other, err := h.store.GetContactByEmail(email); err == nil && other.AccountID != id && other.AccountID > 0 {
		name := "另一家店"
		if a, err := h.store.GetAccountByID(other.AccountID); err == nil && strings.TrimSpace(a.DisplayName) != "" {
			name = "「" + a.DisplayName + "」"
		}
		c.JSON(http.StatusConflict, gin.H{"error": "这个邮箱已经在" + name + "里了。要放到这家店，先在那家店把这个人删掉或拆分。"})
		return
	}
	ct, _, err := h.store.UpsertContactFields(email, id, strings.TrimSpace(req.ManagerName), phone)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// 这家店已经分了 TO / 抄送：新加的人默认抄送（客户详情里可以关掉）。
	if ct.ID > 0 && ct.AccountID == id {
		_ = h.store.AddNewContactAsCC(ct.ID)
	}
	h.forgetDialCode(req.Phone, req.PhoneCode)
	if wa != "" && ct.ID > 0 {
		_ = h.store.SetContactWhatsApp(ct.ID, wa)
	}
	c.JSON(http.StatusOK, gin.H{"message": "已添加联系人"})
}

// ComposeDraftForCustomer 客户页「给这家写信」：按一句话起草。
func (h *Handler) ComposeDraftForCustomer(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Intent string `json:"intent"`
		Style  string `json:"style"`
		Email  string `json:"email"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Intent) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "先写一句想说什么"})
		return
	}
	panel, err := h.customerPanelData(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "这家店不存在"})
		return
	}
	name := ""
	for _, p := range panel["People"].([]panelContact) {
		if req.Email == "" || strings.EqualFold(p.Email, req.Email) {
			name = p.ManagerName
			break
		}
	}
	var hist []string
	for i, e := range panel["Events"].([]store.AccountEvent) {
		if i >= 6 {
			break
		}
		hist = append(hist, e.At.Format("2006-01-02")+" "+e.What)
	}
	rs, err := h.mySettings(c)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	brand := firstNonBlank(rs.BrandProfile, rs.ProductContext)
	style := ""
	switch req.Style {
	case "rephrase":
		style = "Use a different angle and wording from a typical follow-up."
	case "shorter":
		style = "Make it very short: under 60 words."
	}
	subj, body, err := h.deepseekFromSettings(rs).ComposeForOne(req.Intent, panel["Name"].(string), name, strings.Join(hist, "; "), brand, rs.SenderName, style, func() string { r, _ := h.store.ResearchReport(id); return r }())
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"subject": subj, "body": body})
}

// SendToCustomer 客户页单独给一家写的信：现在发、定时、按对方习惯时间或存草稿。
// 每封都建成只有一位收件人的一轮，这样打开、回复、跟进都和群发一样记下来。
func (h *Handler) SendToCustomer(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Email   string  `json:"email"`
		Subject string  `json:"subject"`
		Body    string  `json:"body"`
		Mode    string  `json:"mode"`
		At      string  `json:"at"`
		Files   []int64 `json:"attachments"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对"})
		return
	}
	if strings.TrimSpace(req.Subject) == "" || strings.TrimSpace(req.Body) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "主题和正文都要写"})
		return
	}
	account, err := h.store.GetAccountByID(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "这家店不存在"})
		return
	}
	contacts, _ := h.store.ListContactsByAccountID(id)
	var to *models.Contact
	for i := range contacts {
		if req.Email == "" || strings.EqualFold(contacts[i].Email, req.Email) {
			to = &contacts[i]
			break
		}
	}
	if to == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "这家店还没有联系人邮箱"})
		return
	}
	if dnc, _ := h.store.IsDoNotContact(to.Email); dnc {
		c.JSON(http.StatusBadRequest, gin.H{"error": "这个邮箱在「不再发」名单里，不能发"})
		return
	}
	opts := store.CampaignScheduleOpts{Status: "draft", ScheduleMode: models.ScheduleModeUniform}
	var at time.Time
	switch req.Mode {
	case "now", "draft", "":
	case "schedule", "sto":
		t, err := services.ParseScheduledAt(req.At)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if err := services.ValidateFutureSchedule(t); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		at = *t
		if req.Mode == "sto" {
			opts = store.CampaignScheduleOpts{Status: "scheduled", ScheduleMode: models.ScheduleModeSTO, StoStartAt: t, ScheduledAt: t}
		}
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "不认识的发法"})
		return
	}
	if _, err := h.mine(c).CheckAttachments(req.Files); err != nil {
		code, msg := attachErr(err)
		c.JSON(code, gin.H{"error": msg})
		return
	}
	storeName := firstNonBlank(account.DisplayName, account.Domain, to.Email)
	name := "单独写给 " + storeName
	html := services.WrapEmailHTML(plainTextToHTML(req.Body))
	cid, err := h.mine(c).CreateCampaignScheduled(name, strings.TrimSpace(req.Subject), html, false, models.CampaignSourceManual, opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if err := h.mine(c).SetCampaignAttachments(cid, req.Files); err != nil {
		_ = h.store.DeleteCampaign(cid)
		code, msg := attachErr(err)
		c.JSON(code, gin.H{"error": msg})
		return
	}
	_ = h.store.SetCampaignPurpose(cid, "单独写信", "单家")
	if err := h.store.AddRecipient(cid, to.Email, to.ManagerName, services.NewTrackingToken()); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	msg := "已存草稿，可以在首页「以前的几轮」里找到"
	switch req.Mode {
	case "now":
		if _, status, err := h.startCampaignSend(cid); err != nil {
			c.JSON(status, gin.H{"error": err.Error()})
			return
		}
		msg = "已发出给 " + to.Email
		if hold, ok := h.holdOf(cid); ok {
			msg = "今天到每天的发信上限了，" + hold.Resume.In(zone()).Format("1 月 2 日 15:04") + " 自动发给 " + to.Email
		}
	case "schedule":
		if err := h.store.SetCampaignSchedule(cid, at); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		msg = "已排好，" + at.In(zone()).Format("1 月 2 日 15:04") + " 发出"
	case "sto":
		if err := h.store.AssignRecipientSTOSchedule(cid, at); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		msg = "已排好，按对方平时打开邮件的时间发出"
	}
	c.JSON(http.StatusOK, gin.H{"message": msg, "campaign_id": cid})
}

// researchAt 是这家店上次完整调研的日期（按系统时区），没调研过为空。
func researchAt(st *store.Store, accountID int64) string {
	report, at := st.ResearchReport(accountID)
	if report == "" {
		return ""
	}
	if at.IsZero() {
		return "之前"
	}
	return at.In(zone()).Format("1 月 2 日")
}

// CustomerResearch 返回这家店存下的完整调研报告。
func (h *Handler) CustomerResearch(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	report, at := h.store.ResearchReport(id)
	if report == "" {
		c.JSON(http.StatusNotFound, gin.H{"error": "这家店还没做过完整调研"})
		return
	}
	when := ""
	if !at.IsZero() {
		when = at.In(zone()).Format("2006-01-02 15:04")
	}
	c.JSON(http.StatusOK, gin.H{"result": report, "at": when})
}

// SetCustomerGrade 设置手动评级 A/B/C/D，空串清空。手动选的会固定住，AI 不会自动改。
func (h *Handler) SetCustomerGrade(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Grade string `json:"grade"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对"})
		return
	}
	if err := h.store.SetAccountGrade(id, req.Grade); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "grade": h.store.AccountGrade(id)})
}
