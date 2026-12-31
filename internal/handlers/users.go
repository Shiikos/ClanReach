package handlers

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"clanreach/internal/auth"
	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

// authError 把登录服务的错误变成响应。
func authError(c *gin.Context, what string, err error) {
	var bad auth.InputError
	var wait auth.ErrTooMany
	switch {
	case errors.As(err, &bad):
		c.JSON(http.StatusBadRequest, gin.H{"error": bad.Error()})
	case errors.As(err, &wait):
		c.Header("Retry-After", strconv.Itoa(int(wait.Wait.Seconds())+1))
		c.JSON(http.StatusTooManyRequests, gin.H{"error": wait.Error()})
	default:
		serverError(c, what, err)
	}
}

// fresh 包住敏感操作：10 分钟内没验证过身份的，先让页面弹出验证。
func (h *Handler) fresh(next gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !h.auth.IsFresh(currentSession(c)) {
			c.JSON(http.StatusForbidden, gin.H{"error": "请先确认是你本人", "verify": true})
			return
		}
		next(c)
	}
}

// Verify 用密码重新确认身份。
func (h *Handler) Verify(c *gin.Context) {
	var req struct {
		Password string `json:"password"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对"})
		return
	}
	if err := h.auth.Verify(c.Request.Context(), currentSession(c), req.Password, clientOf(c)); err != nil {
		authError(c, "验证身份", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func fmtDay(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.In(services.ScheduleLocation()).Format("2006-01-02 15:04")
}

func (h *Handler) ShowUsers(c *gin.Context) {
	ctx := c.Request.Context()
	users, err := h.auth.Users(ctx)
	if err != nil {
		c.String(http.StatusInternalServerError, "加载用户失败，请稍后再试")
		return
	}
	roles, _ := h.auth.Roles(ctx)
	invites, _ := h.auth.Invites(ctx)
	boxes, _ := h.store.MailboxInfos()
	open, _ := h.store.OwnerCounts()
	reminders, _ := h.store.OpenReminderCounts()
	customers, _ := h.store.AccountOwnerCounts()
	var rows, active []gin.H
	for _, u := range users {
		b := boxes[u.ID]
		var limit gin.H
		if b.CanSend && b.Assigned {
			limit, _ = h.limitView(u.ID)
		}
		rows = append(rows, gin.H{"Limit": limit, "U": u, "Box": b, "LastLogin": fmtDay(u.LastLoginAt), "Open": open[u.ID], "Reminders": reminders[u.ID], "Customers": customers[u.ID], "IsMe": u.ID == currentUser(c).ID})
		if u.Active {
			active = append(active, gin.H{"ID": u.ID, "Name": u.Name})
		}
	}
	var inv []gin.H
	for _, i := range invites {
		inv = append(inv, gin.H{"I": i, "Until": fmtDay(i.ExpiresAt)})
	}
	h.page(c, http.StatusOK, "users.html", gin.H{"Title": "用户管理", "Rows": rows, "Active": active, "Roles": roles, "Invites": inv,
		"Blank": gin.H{"Box": store.Mailbox{SMTPPort: 587, IMAPPort: 993, Security: "starttls", Auth: "auto", SaveToSent: true}}})
}

// PublicURL 是设置里的公网地址。
func (h *Handler) PublicURL() string {
	rs, err := h.resolveSettings()
	if err != nil {
		return ""
	}
	return strings.TrimRight(rs.BaseURL, "/")
}

// linkURL 拼出发给对方的链接。公网地址还没填时，用管理员现在打开的地址。
func (h *Handler) linkURL(c *gin.Context, path, token string) string {
	base := ""
	if rs, err := h.resolveSettings(); err == nil && !services.IsLocalBaseURL(rs.BaseURL) {
		base = strings.TrimRight(rs.BaseURL, "/")
	}
	if base == "" {
		base = "http://" + c.Request.Host
		if h.isHTTPS(c) {
			base = "https://" + c.Request.Host
		}
	}
	return base + path + "?t=" + url.QueryEscape(token)
}

func (h *Handler) InviteUser(c *gin.Context) {
	var req struct{ Name, Email, Role string }
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对"})
		return
	}
	token, err := h.auth.CreateInvite(c.Request.Context(), currentUser(c), req.Name, req.Email, req.Role, clientOf(c))
	if err != nil {
		authError(c, "邀请用户", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"url": h.linkURL(c, "/invite", token), "days": 7})
}

func (h *Handler) RevokeInvite(c *gin.Context) {
	var req struct{ ID string }
	_ = c.ShouldBindJSON(&req)
	if err := h.auth.RevokeInvite(c.Request.Context(), currentUser(c), req.ID, clientOf(c)); err != nil {
		authError(c, "撤销邀请", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "邀请已撤销"})
}

func userParam(c *gin.Context) int64 {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	return id
}

func (h *Handler) SetUserActive(c *gin.Context) {
	var req struct{ Active bool }
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对"})
		return
	}
	if err := h.auth.SetActive(c.Request.Context(), currentUser(c), userParam(c), req.Active, clientOf(c)); err != nil {
		authError(c, "启停用户", err)
		return
	}
	msg := "已停用，他的登录已经失效，没发的信先不发"
	if req.Active {
		msg = "已启用"
	}
	c.JSON(http.StatusOK, gin.H{"message": msg})
}

func (h *Handler) SetUserRole(c *gin.Context) {
	var req struct{ Role string }
	_ = c.ShouldBindJSON(&req)
	if err := h.auth.SetRole(c.Request.Context(), currentUser(c), userParam(c), req.Role, clientOf(c)); err != nil {
		authError(c, "修改角色", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "角色已修改，马上生效"})
}

func (h *Handler) ForceLogoutUser(c *gin.Context) {
	if err := h.auth.ForceLogout(c.Request.Context(), currentUser(c), userParam(c), clientOf(c)); err != nil {
		authError(c, "强制下线", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "已让他在所有设备上退出"})
}

func (h *Handler) ResetUserPassword(c *gin.Context) {
	token, err := h.auth.CreateReset(c.Request.Context(), currentUser(c).ID, userParam(c), clientOf(c))
	if err != nil {
		authError(c, "生成重置链接", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"url": h.linkURL(c, "/reset", token)})
}

// TransferUserCampaigns 把一个人的轮次转给另一个启用中的人。
func (h *Handler) TransferUserCampaigns(c *gin.Context) {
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
	n, err := h.store.TransferCampaigns(from, to.ID)
	if err != nil {
		serverError(c, "转交轮次", err)
		return
	}
	h.auth.Audit(c.Request.Context(), "campaigns.transferred", currentUser(c).ID, from, clientOf(c), strconv.FormatInt(n, 10)+" 轮转给 "+to.Name)
	c.JSON(http.StatusOK, gin.H{"message": strconv.FormatInt(n, 10) + " 轮已转给 " + to.Name + "，以后从他的邮箱发"})
}

// AssignMailbox 给用户分配邮箱。会替换本人自己填的，但看不到原来的密码。
func (h *Handler) AssignMailbox(c *gin.Context) {
	id := userParam(c)
	if _, err := h.auth.UserByID(c.Request.Context(), id); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "找不到这个用户，或者他已经停用"})
		return
	}
	if m := h.saveMailboxForm(c, id, true); m != nil {
		h.auth.Audit(c.Request.Context(), "mailbox.assigned", currentUser(c).ID, id, clientOf(c), m.From)
		c.JSON(http.StatusOK, gin.H{"message": "已分配 " + m.From})
	}
}

func (h *Handler) ClearUserMailbox(c *gin.Context) {
	id := userParam(c)
	if err := h.store.ClearMailbox(id); err != nil {
		serverError(c, "收回邮箱", err)
		return
	}
	h.auth.Audit(c.Request.Context(), "mailbox.removed", currentUser(c).ID, id, clientOf(c), "")
	c.JSON(http.StatusOK, gin.H{"message": "邮箱已停用，他暂时不能发信"})
}

// ---- 邀请和重置密码的公开页面 ----

func (h *Handler) renderLink(c *gin.Context, status int, token, msg string) {
	authPage(c)
	c.Header("Referrer-Policy", "no-referrer")
	l, err := h.auth.CheckLink(c.Request.Context(), token)
	data := gin.H{"Token": token, "Error": msg, "Name": c.PostForm("name")}
	if err != nil {
		data["Bad"] = auth.ErrBadLink.Error()
		c.HTML(http.StatusNotFound, "link.html", data)
		return
	}
	data["Link"] = l
	if c.Request.Method == http.MethodGet {
		data["Name"] = l.Name
	}
	c.HTML(status, "link.html", data)
}

// ShowLink 是 /invite 和 /reset 页。
func (h *Handler) ShowLink(c *gin.Context) {
	if !h.loginIPs.allow(limitKey(c.ClientIP())) {
		c.String(http.StatusTooManyRequests, "试的次数太多，请一分钟后再试")
		return
	}
	h.renderLink(c, http.StatusOK, c.Query("t"), "")
}

func (h *Handler) UseLink(c *gin.Context) {
	if !h.loginIPs.allow(limitKey(c.ClientIP())) {
		c.String(http.StatusTooManyRequests, "试的次数太多，请一分钟后再试")
		return
	}
	link := c.PostForm("t")
	if c.PostForm("password") != c.PostForm("again") {
		h.renderLink(c, http.StatusBadRequest, link, "两次输入的密码不一样")
		return
	}
	token, err := h.auth.UseLink(c.Request.Context(), link, c.PostForm("name"), c.PostForm("password"), clientOf(c))
	var bad auth.InputError
	if errors.As(err, &bad) {
		h.renderLink(c, http.StatusBadRequest, link, bad.Error())
		return
	}
	if err != nil {
		h.renderLink(c, http.StatusInternalServerError, link, "系统出错，请稍后再试")
		return
	}
	h.setSessionCookie(c, token)
	c.Redirect(http.StatusSeeOther, "/")
}

// ---- 安全记录 ----

var auditDetails = map[string]string{"password": "用密码", "oauth": "用第三方账号", "passkey": "用 Passkey", "bad_credentials": "账号或密码错误", "disabled": "账号已停用"}

var auditLabels = map[string]string{
	"setup.admin_created": "创建了管理员", "login.succeeded": "登录成功", "login.throttled": "登录太频繁，已拦下", "login.failed": "登录失败", "logout": "退出",
	"password.changed": "修改密码", "password.change_failed": "修改密码失败", "password.reset": "重置了密码", "password.reset_link": "生成重置密码链接",
	"user.invited": "邀请用户", "user.invite_revoked": "撤销邀请", "user.joined": "接受邀请加入", "user.enabled": "启用用户", "user.disabled": "停用用户",
	"user.role_changed": "修改角色", "user.forced_logout": "强制下线", "password.removed": "移除密码", "verify.failed": "确认身份失败",
	"mailbox.saved": "填写邮箱", "mailbox.assigned": "分配邮箱", "mailbox.removed": "停用邮箱", "mailbox.limit": "改每天的发信上限", "campaigns.transferred": "转交轮次", "reminders.transferred": "转交提醒", "customers.transferred": "转交客户",
	"api_token.created": "生成 AI 助手令牌", "api_token.revoked": "停用 AI 助手令牌",
	"backup.downloaded": "下载备份",
	"oauth.linked":      "绑定第三方账号", "oauth.unlinked": "解绑第三方账号", "oauth.failed": "第三方登录失败", "oauth.provider_saved": "修改第三方登录设置", "oauth.provider_deleted": "删除第三方登录",
	"passkey.added": "添加 Passkey", "passkey.removed": "删除 Passkey", "passkey.failed": "Passkey 登录失败", "passkey.cloned": "Passkey 疑似被复制，已停用",
}

func (h *Handler) ShowAudit(c *gin.Context) {
	logs, err := h.auth.AuditLog(c.Request.Context(), 300)
	if err != nil {
		c.String(http.StatusInternalServerError, "加载安全记录失败，请稍后再试")
		return
	}
	var rows []gin.H
	for _, l := range logs {
		rows = append(rows, gin.H{"At": fmtDay(l.At), "What": firstNonBlank(auditLabels[l.Event], l.Event), "Actor": l.Actor, "Target": l.Target, "IP": l.IP, "Detail": firstNonBlank(auditDetails[l.Detail], l.Detail)})
	}
	h.page(c, http.StatusOK, "audit.html", gin.H{"Title": "安全记录", "Rows": rows})
}
