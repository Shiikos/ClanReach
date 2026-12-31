package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

// 客户页一键打电话：浏览器 ⇄ tracker ⇄ HiDeck。
// 浏览器只和 tracker 说话；tracker 登录 HiDeck、检查号码、记通话记录。
// 只转打出电话需要的几个接口，HiDeck 的其他功能（设置、短信、卸载……）一个都不转。

// 「设置」里保存的网页电话配置；没填的项用服务器 .env 里的值。
const (
	keyHiDeckURL       = "hideck_url"
	keyHiDeckUser      = "hideck_user"
	keyHiDeckPass      = "hideck_pass"
	keyHiDeckAllowlist = "hideck_test_allowlist"
	keyHiDeckDevice    = "hideck_device" // 用哪个模块打；"auto" = 第一个能打的
)

type phoneSettings struct {
	URL, User, Pass, Allowlist, Device string
}

func (h *Handler) phoneSettings() phoneSettings {
	get := func(key, fallback string) string {
		switch v := h.setting(key); v {
		case "":
			return strings.TrimSpace(fallback)
		case store.Cleared:
			return ""
		default:
			return v
		}
	}
	device := get(keyHiDeckDevice, h.cfg.HiDeckDevice)
	if device == "auto" {
		device = ""
	}
	return phoneSettings{
		Device:    device,
		URL:       strings.TrimRight(get(keyHiDeckURL, h.cfg.HiDeckURL), "/"),
		User:      get(keyHiDeckUser, h.cfg.HiDeckUser),
		Pass:      get(keyHiDeckPass, h.cfg.HiDeckPassword),
		Allowlist: get(keyHiDeckAllowlist, h.cfg.HiDeckTestAllowlist),
	}
}

// phoneClient 返回当前设置对应的 HiDeck 客户端；没填地址时 ok=false（客户页不显示拨打按钮）。
func (h *Handler) phoneClient() (*services.HiDeckClient, bool) {
	s := h.phoneSettings()
	if s.URL == "" {
		return nil, false
	}
	key := s.URL + "\x00" + s.User + "\x00" + s.Pass
	h.phoneMu.Lock()
	defer h.phoneMu.Unlock()
	if h.phone == nil || h.phoneKey != key {
		h.phone = services.NewHiDeckClient(s.URL, s.User, s.Pass)
		h.phoneProxy = h.phone.Proxy()
		h.phoneKey = key
	}
	return h.phone, true
}

func (h *Handler) phoneOn() bool { return h.phoneSettings().URL != "" }

func phoneErr(c *gin.Context, err error) {
	status := http.StatusBadGateway
	var he *services.HiDeckError
	if errors.As(err, &he) && he.Status >= 400 && he.Status < 500 && he.Status != http.StatusUnauthorized {
		status = he.Status
	}
	if errors.Is(err, services.ErrHiDeckOff) {
		status = http.StatusServiceUnavailable
	}
	c.JSON(status, gin.H{"error": err.Error()})
}

// PhoneConfig 告诉页面：电话能不能用、是不是测试环境。
func (h *Handler) PhoneConfig(c *gin.Context) {
	_, on := h.phoneClient()
	c.JSON(http.StatusOK, gin.H{
		"enabled":   on,
		"test_mode": h.phoneTestMode(),
		"allowlist": len(h.phoneAllowlist()),
		"countries": services.DialCountries(),
		"assist":    h.assistReady(c),
	})
}

// PhoneCreateMedia 开一条声音通道（WebSocket 方式），返回 media_id 和 lease。
func (h *Handler) PhoneCreateMedia(c *gin.Context) {
	cl, ok := h.phoneClient()
	if !ok {
		phoneErr(c, services.ErrHiDeckOff)
		return
	}
	var req struct {
		ReceiveOnly bool `json:"receive_only"`
	}
	_ = c.ShouldBindJSON(&req)
	raw, err := cl.Do(http.MethodPost, "/api/phone/media", map[string]any{"transport": "ws", "receive_only": req.ReceiveOnly}, "")
	if err != nil {
		phoneErr(c, err)
		return
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", raw)
}

// PhoneReleaseMedia 关掉声音通道。
func (h *Handler) PhoneReleaseMedia(c *gin.Context) {
	cl, ok := h.phoneClient()
	if !ok {
		phoneErr(c, services.ErrHiDeckOff)
		return
	}
	if _, err := cl.Do(http.MethodDelete, "/api/phone/media/"+url.PathEscape(c.Param("id")), nil, c.GetHeader("X-Phone-Lease")); err != nil {
		phoneErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// PhoneMediaWS 把浏览器的声音 WebSocket 转给 HiDeck。
func (h *Handler) PhoneMediaWS(c *gin.Context) {
	if _, ok := h.phoneClient(); !ok {
		phoneErr(c, services.ErrHiDeckOff)
		return
	}
	h.phoneMu.Lock()
	proxy := h.phoneProxy
	h.phoneMu.Unlock()
	if c.Query("lease") == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少 lease"})
		return
	}
	mediaID, lease := c.Param("id"), c.Query("lease")
	// 通话助手：把两边的声音（HiDeck 发回来的是对方，浏览器发过去的是我）各复制一份去转写。
	if deps, ok := h.assistDeps(c); ok {
		them, me := h.assist.Start(mediaID, lease, deps)
		c.Request = c.Request.WithContext(services.WithAudioTap(c.Request.Context(), them, me))
		defer h.assist.Finish(mediaID)
	}
	c.Request.URL.Path = "/api/phone/media/" + url.PathEscape(mediaID) + "/ws"
	c.Request.URL.RawPath = ""
	c.Request.URL.RawQuery = "lease=" + url.QueryEscape(lease)
	proxy.ServeHTTP(c.Writer, c.Request)
}

// PhoneActiveCalls 列出正在打的电话（用 lease 看本页面控制的那通）。
func (h *Handler) PhoneActiveCalls(c *gin.Context) {
	cl, ok := h.phoneClient()
	if !ok {
		phoneErr(c, services.ErrHiDeckOff)
		return
	}
	raw, err := cl.Do(http.MethodGet, "/api/phone/calls/active", nil, c.GetHeader("X-Phone-Lease"))
	if err != nil {
		phoneErr(c, err)
		return
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", raw)
}

// PhoneHangup 挂断。
func (h *Handler) PhoneHangup(c *gin.Context) {
	cl, ok := h.phoneClient()
	if !ok {
		phoneErr(c, services.ErrHiDeckOff)
		return
	}
	if _, err := cl.Do(http.MethodDelete, "/api/phone/calls/"+url.PathEscape(c.Param("id")), nil, c.GetHeader("X-Phone-Lease")); err != nil {
		phoneErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

var dtmfDigit = regexp.MustCompile(`^[0-9*#]$`)

// PhoneDTMF 通话中按键（对方是语音菜单时用）。
func (h *Handler) PhoneDTMF(c *gin.Context) {
	cl, ok := h.phoneClient()
	if !ok {
		phoneErr(c, services.ErrHiDeckOff)
		return
	}
	var req struct {
		Digit string `json:"digit"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || !dtmfDigit.MatchString(req.Digit) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "只能按 0–9、* 和 #"})
		return
	}
	if _, err := cl.Do(http.MethodPost, "/api/phone/calls/"+url.PathEscape(c.Param("id"))+"/dtmf", map[string]string{"digit": req.Digit}, c.GetHeader("X-Phone-Lease")); err != nil {
		phoneErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *Handler) phoneAllowlist() []string {
	var out []string
	for _, p := range strings.FieldsFunc(h.phoneSettings().Allowlist, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\n' }) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// phoneTestMode 为真时只许拨白名单：试用模式打开了，或者环境变量里限定了号码。
// 读不到设置时也按试用处理，不能误拨给客户。
func (h *Handler) phoneTestMode() bool {
	rs, err := h.resolveSettings()
	return err != nil || rs.TrialOn || h.cfg.PhoneTestMode()
}

// phoneAllowed：平时都可以拨；试用模式只许拨白名单里的号码，白名单空着就一个都不许。
func (h *Handler) phoneAllowed(number string) bool {
	if !h.phoneTestMode() {
		return true
	}
	for _, a := range h.phoneAllowlist() {
		if services.SameNumber(a, number) {
			return true
		}
	}
	return false
}

// PhoneStartCall 拨号：整理号码 → 测试环境查白名单 → 选模块 → 让 HiDeck 打 → 记一条通话记录。
func (h *Handler) PhoneStartCall(c *gin.Context) {
	cl, ok := h.phoneClient()
	if !ok {
		phoneErr(c, services.ErrHiDeckOff)
		return
	}
	var req struct {
		AccountID int64  `json:"account_id"`
		ContactID int64  `json:"contact_id"`
		Label     string `json:"label"`
		Number    string `json:"number"`
		DialCode  string `json:"dial_code"`
		MediaID   string `json:"media_id"`
		Lease     string `json:"lease"`
		Purpose   string `json:"purpose"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对"})
		return
	}
	req.Purpose = truncateRunesStr(strings.TrimSpace(req.Purpose), 1000)
	if req.MediaID == "" || req.Lease == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "声音通道还没准备好"})
		return
	}
	country := ""
	if req.AccountID > 0 {
		if acc, err := h.store.GetAccountByID(req.AccountID); err == nil {
			country = acc.Country
		}
	}
	code := strings.TrimPrefix(strings.TrimSpace(req.DialCode), "+")
	if code != "" && !services.DialCodeValid(code) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "区号不对：+" + code})
		return
	}
	picked := code != ""
	if !picked {
		code = h.callDialCode(req.Number, country)
	}
	if code == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "不知道这个号码是哪个国家的：先在电话窗口里选区号", "need_code": true})
		return
	}
	number := services.DialNumber(req.Number, code)
	if number == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "这个电话号码不完整，没法拨：" + req.Number})
		return
	}
	if picked {
		h.rememberDialCode(req.Number, country, code)
	}
	if !h.phoneAllowed(number) {
		c.JSON(http.StatusForbidden, gin.H{"error": "试用模式只能拨指定的号码，" + number + " 不在白名单里，没有拨出。到「设置 › 试用模式」里添加", "blocked": true, "number": number})
		return
	}
	device, err := cl.PickDevice(h.phoneSettings().Device)
	if err != nil {
		phoneErr(c, err)
		return
	}
	logEntry := store.CallLog{
		AccountID: req.AccountID,
		ContactID: req.ContactID,
		Label:     strings.TrimSpace(req.Label),
		Number:    number,
		DeviceID:  device,
		Purpose:   req.Purpose,
	}
	raw, err := cl.Do(http.MethodPost, "/api/phone/calls", map[string]string{"device_id": device, "callee": number, "media_id": req.MediaID}, req.Lease)
	if err != nil {
		logEntry.Status = "failed"
		logEntry.Error = err.Error()
		logEntry.EndedAt = formatUTC(time.Now())
		_, _ = h.mine(c).AddCallLog(logEntry)
		phoneErr(c, err)
		return
	}
	var call services.HiDeckCall
	_ = json.Unmarshal(raw, &call)
	logEntry.HiDeckCallID = call.CallID
	logEntry.Status = firstNonBlank(call.Status, "calling")
	id, err := h.mine(c).AddCallLog(logEntry)
	if err != nil {
		_ = h.store.AddSystemLog("warning", "phone", "通话记录没存上："+err.Error())
	}
	h.assist.Bind(req.MediaID, id, req.AccountID, req.Purpose)
	c.JSON(http.StatusOK, gin.H{"call": json.RawMessage(raw), "log_id": id, "number": number, "display": displayPhone(number)})
}

// PhoneSyncLog 电话结束后，从 HiDeck 的通话记录里取最终结果（接没接、打了多久）。
func (h *Handler) PhoneSyncLog(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的记录"})
		return
	}
	l, err := h.store.GetCallLog(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "没有这条通话记录"})
		return
	}
	if l.EndedAt == "" {
		h.syncCallLogs([]store.CallLog{l})
		l, _ = h.store.GetCallLog(id)
	}
	c.JSON(http.StatusOK, gin.H{"log": l, "view": callLogView(l)})
}

// syncCallLogs 拿 HiDeck 最近的记录，把还没结束的通话补上结果。
func (h *Handler) syncCallLogs(logs []store.CallLog) {
	cl, ok := h.phoneClient()
	if !ok || len(logs) == 0 {
		return
	}
	recs, err := cl.History(100)
	if err != nil {
		return
	}
	byID := map[string]services.HiDeckCall{}
	for _, r := range recs {
		byID[r.CallID] = r
	}
	for _, l := range logs {
		r, ok := byID[l.HiDeckCallID]
		if !ok || l.HiDeckCallID == "" {
			continue
		}
		u := store.CallLog{ID: l.ID, Status: r.Status, EndReason: r.EndReason, Duration: r.DurationSeconds,
			AnsweredAt: hiDeckTimeUTC(r.AnsweredAt), EndedAt: hiDeckTimeUTC(r.EndedAt)}
		if u.EndedAt == "" && !services.CallActive(r.Status) {
			u.EndedAt = formatUTC(time.Now())
		}
		_ = h.store.UpdateCallLog(u)
	}
}

func formatUTC(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05") }

func hiDeckTimeUTC(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || strings.HasPrefix(s, "0001-") {
		return ""
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999999-07:00", "2006-01-02 15:04:05Z07:00", "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return formatUTC(t)
		}
	}
	return ""
}

// callView 是客户详情「通话记录」里的一行。
type callView struct {
	ID      int64
	HasText bool // 有通话助手记下的文字稿
	When    string
	Who     string
	Result  string
	Cls     string
}

func callLogView(l store.CallLog) callView {
	v := callView{ID: l.ID, Who: firstNonBlank(l.Label, l.Number)}
	if t, err := time.Parse("2006-01-02 15:04:05", l.StartedAt); err == nil {
		v.When = shortTimeAny(t)
	}
	switch l.Status {
	case "completed":
		if l.Duration > 0 || l.AnsweredAt != "" {
			v.Result, v.Cls = "通话 "+formatCallDuration(l.Duration), "tag-ok"
		} else {
			v.Result, v.Cls = "没接通", "tag-muted"
		}
	case "missed":
		v.Result, v.Cls = "没人接", "tag-muted"
	case "rejected":
		v.Result, v.Cls = "对方拒接", "tag-warn"
	case "busy":
		v.Result, v.Cls = "对方忙线", "tag-warn"
	case "failed":
		v.Result, v.Cls = "没打出去", "tag-bad"
	case "calling", "ringing", "waiting", "connected":
		v.Result, v.Cls = "结果还没同步", "tag-muted"
	default:
		v.Result, v.Cls = firstNonBlank(l.Status, "—"), "tag-muted"
	}
	return v
}

func formatCallDuration(sec int) string {
	if sec < 0 {
		sec = 0
	}
	if sec >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", sec/3600, sec%3600/60, sec%60)
	}
	return fmt.Sprintf("%02d:%02d", sec/60, sec%60)
}

// callTarget 是客户详情里可以拨的一个号码。
type callTarget struct {
	Label     string // 名字 / 店铺电话
	Raw       string // 库里存的原样号码，拨号时连同选的区号一起交给后台
	Code      string // 默认区号（不带 +）；推不出来时为空，要用户在电话窗口里选
	Number    string // +12135550101；没区号时为空
	Display   string // +1 213-555-0101；没区号时显示原样号码
	ContactID int64
}

const keyDialCodePrefix = "call_dial_code:"

// callDialCode 这个号码用哪个区号：用户上次手动选过的优先，否则按号码和店铺国家推。
func (h *Handler) callDialCode(raw, country string) string {
	if d := strings.TrimLeft(digitsOnly(raw), "0"); d != "" && !strings.HasPrefix(strings.TrimSpace(raw), "+") {
		if v, _ := h.store.GetSetting(keyDialCodePrefix + d); services.DialCodeValid(v) {
			return v
		}
	}
	return services.GuessDialCode(raw, country)
}

// rememberDialCode 用户手动选的区号跟推出来的不一样时记下来，下次默认用它。
func (h *Handler) rememberDialCode(raw, country, code string) {
	d := strings.TrimLeft(digitsOnly(raw), "0")
	if d == "" || strings.HasPrefix(strings.TrimSpace(raw), "+") {
		return
	}
	key := keyDialCodePrefix + d
	if code == services.GuessDialCode(raw, country) {
		if v, _ := h.store.GetSetting(key); v != "" {
			_ = h.store.SetSetting(key, "")
		}
		return
	}
	_ = h.store.SetSetting(key, code)
}

// newCallTarget 给客户详情里的「拨打」按钮准备号码、默认区号和显示写法。
func (h *Handler) newCallTarget(label, raw, country string, contactID int64) callTarget {
	t := callTarget{Label: label, Raw: strings.TrimSpace(raw), ContactID: contactID}
	if digitsOnly(t.Raw) == "" {
		return callTarget{}
	}
	t.Code = h.callDialCode(t.Raw, country)
	t.Display = t.Raw
	if t.Code != "" {
		if t.Number = services.DialNumber(t.Raw, t.Code); t.Number != "" {
			t.Display = services.PrettyDial(t.Code, strings.TrimPrefix(t.Number, "+"+t.Code))
		} else {
			t.Code = ""
		}
	}
	return t
}

func digitsOnly(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// displayPhone 把通话记录里的完整号码（+区号号码）排成好读的写法。
func displayPhone(e164 string) string {
	d := strings.TrimPrefix(e164, "+")
	code := services.GuessDialCode(e164, "")
	if !strings.HasPrefix(e164, "+") || code == "" {
		return e164
	}
	return services.PrettyDial(code, d[len(code):])
}

// phoneSettingsView 给「设置」页用：密码只告诉有没有设置，不回显。
func (h *Handler) phoneSettingsView() gin.H {
	s := h.phoneSettings()
	return gin.H{
		"URL":       s.URL,
		"User":      s.User,
		"HasPass":   s.Pass != "",
		"Device":    s.Device,
		"Allowlist": strings.ReplaceAll(s.Allowlist, ",", ", "),
		"TestMode":  h.phoneTestMode(),
	}
}

// TestPhone「测试连接」：用页面上填的地址和账号（密码没填就用已保存的）登录 HiDeck，看有没有能打电话的模块。
func (h *Handler) TestPhone(c *gin.Context) {
	var req struct {
		URL  string `json:"url"`
		User string `json:"user"`
		Pass string `json:"pass"`
	}
	_ = c.ShouldBindJSON(&req)
	s := h.phoneSettings()
	url := strings.TrimRight(firstNonBlank(req.URL, s.URL), "/")
	user := firstNonBlank(req.User, s.User)
	pass := req.Pass
	if pass == "" {
		pass = s.Pass
	}
	if url == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "先填 HiDeck 地址"})
		return
	}
	if user == "" || pass == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "先填 HiDeck 的用户名和密码"})
		return
	}
	cl := services.NewHiDeckClient(url, user, pass)
	cl.HTTP.Timeout = 8 * time.Second
	devs, err := cl.Devices()
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	var ready []string
	list := []gin.H{}
	for _, d := range devs {
		if d.ID != "" {
			list = append(list, gin.H{"id": d.ID, "name": firstNonBlank(d.Name, d.ID)})
		}
		if d.ID != "" && d.IsReady() {
			ready = append(ready, firstNonBlank(d.Name, d.ID))
		}
	}
	if len(ready) == 0 {
		c.JSON(http.StatusOK, gin.H{"message": "登录成功，但 HiDeck 里现在没有能打电话的模块（检查 SIM 卡和模块是否在线）", "warn": true, "devices": list})
		return
	}
	c.JSON(http.StatusOK, gin.H{"devices": list, "message": "连上了，可以打电话：" + strings.Join(ready, "、")})
}
