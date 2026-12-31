package handlers

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"clanreach/internal/auth"
	"clanreach/internal/brand"

	"github.com/gin-gonic/gin"
)

// 第三方登录和 Passkey 的网页层。

const (
	keyRPID      = "webauthn_rp_id"
	keyRPOrigins = "webauthn_origins"
	// keyNextProvider 是下一个第三方登录用的编号
	keyNextProvider = "oauth_next_key"
)

// flowCookie 只在登录过程中用，几分钟就过期。
func (h *Handler) flowCookieName(c *gin.Context, kind string) string {
	if h.isHTTPS(c) {
		return "__Host-cr_" + kind
	}
	return "cr_" + kind
}

func (h *Handler) setFlowCookie(c *gin.Context, kind, v string) {
	ck := &http.Cookie{Name: h.flowCookieName(c, kind), Value: v, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: h.isHTTPS(c), MaxAge: 600}
	if v == "" {
		ck.MaxAge = -1
	}
	http.SetCookie(c.Writer, ck)
}

func (h *Handler) takeFlowCookie(c *gin.Context, kind string) string {
	v, _ := c.Cookie(h.flowCookieName(c, kind))
	h.setFlowCookie(c, kind, "")
	return v
}

// siteURL 是现在打开的网址，例如 https://crm.example.com。
func (h *Handler) siteURL(c *gin.Context) string {
	if h.isHTTPS(c) {
		return "https://" + c.Request.Host
	}
	return "http://" + c.Request.Host
}

// relyingParty 决定 Passkey 绑定哪个域名：先看环境变量和设置，再看公网地址，本机测试时用 localhost。
// ok 为假表示现在的地址用不了 Passkey（要 HTTPS 域名或 localhost）。
func (h *Handler) relyingParty(c *gin.Context) (rp auth.RP, ok bool) {
	rp.Name = brand.Name
	rp.ID = firstNonBlank(h.cfg.WebAuthnRPID, h.setting(keyRPID))
	rp.Origins = h.cfg.WebAuthnOrigins
	if len(rp.Origins) == 0 {
		rp.Origins = splitList(h.setting(keyRPOrigins))
	}
	if rp.ID != "" {
		if len(rp.Origins) == 0 {
			rp.Origins = []string{"https://" + rp.ID}
		}
		return rp, true
	}
	if rs, err := h.resolveSettings(); err == nil {
		u, err := url.Parse(rs.BaseURL)
		if err == nil && u.Scheme == "https" && net.ParseIP(u.Hostname()) == nil && strings.Contains(u.Hostname(), ".") {
			rp.ID, rp.Origins = u.Hostname(), []string{"https://" + u.Host}
			return rp, true
		}
	}
	host := c.Request.Host
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	if host == "localhost" {
		rp.ID, rp.Origins = "localhost", []string{h.siteURL(c)}
		return rp, true
	}
	return rp, false
}

func (h *Handler) needRP(c *gin.Context) (auth.RP, bool) {
	rp, ok := h.relyingParty(c)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Passkey 要用 HTTPS 域名打开才能用。请管理员先在设置里填好公网地址"})
	}
	return rp, ok
}

// ---- 第三方登录 ----

func (h *Handler) provider(c *gin.Context) *auth.Provider {
	p, err := h.store.ProviderByKey(c.Param("key"))
	if err != nil {
		log.Printf("[Auth] 读取第三方登录设置失败: %v", err)
	}
	if p == nil || !p.Enabled {
		return nil
	}
	return p
}

func callbackPath(key string) string { return "/auth/oauth/" + key + "/callback" }

func loginNotice(c *gin.Context, page, code string) {
	c.Redirect(http.StatusSeeOther, page+"?note="+code)
}

// StartOAuth 从登录页跳去第三方。
func (h *Handler) StartOAuth(c *gin.Context) {
	p := h.provider(c)
	if p == nil || !h.loginIPs.allow(limitKey(c.ClientIP())) {
		loginNotice(c, "/login", "oauth_failed")
		return
	}
	target, browser, err := h.auth.StartOAuth(c.Request.Context(), p, h.siteURL(c)+callbackPath(p.Key), safeNext(c.Query("next")), 0)
	if err != nil {
		log.Printf("[Auth] 开始第三方登录失败: %v", err)
		loginNotice(c, "/login", "oauth_failed")
		return
	}
	h.setFlowCookie(c, "oauth", browser)
	c.Header("Cache-Control", "no-store")
	c.Redirect(http.StatusSeeOther, target)
}

// LinkOAuth 给当前登录的人绑定第三方账号，返回要跳去的网址。
func (h *Handler) LinkOAuth(c *gin.Context) {
	p := h.provider(c)
	if p == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "这个登录方式已停用"})
		return
	}
	target, browser, err := h.auth.StartOAuth(c.Request.Context(), p, h.siteURL(c)+callbackPath(p.Key), "", currentUser(c).ID)
	if err != nil {
		log.Printf("[Auth] 开始绑定失败: %v", err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "连不上 " + p.Name + "，请稍后再试"})
		return
	}
	h.setFlowCookie(c, "oauth", browser)
	c.JSON(http.StatusOK, gin.H{"url": target})
}

// OAuthCallback 是第三方登录完跳回来的地址。
func (h *Handler) OAuthCallback(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	browser := h.takeFlowCookie(c, "oauth")
	p := h.provider(c)
	if p == nil {
		loginNotice(c, "/login", "oauth_failed")
		return
	}
	sess, _ := h.auth.Lookup(c.Request.Context(), h.sessionToken(c))
	res, linking, err := h.auth.FinishOAuth(c.Request.Context(), p, c.Request.URL.Query(), browser, sess, clientOf(c))
	page := "/login"
	if linking {
		page = "/account"
	}
	var bad auth.InputError
	switch {
	case errors.Is(err, auth.ErrNotLinked):
		loginNotice(c, page, "not_linked")
	case errors.As(err, &bad) && linking:
		loginNotice(c, page, "link_failed")
	case err != nil:
		if !errors.As(err, &bad) {
			log.Printf("[Auth] 第三方登录出错: %v", err)
		}
		loginNotice(c, page, "oauth_failed")
	case res.Linked:
		loginNotice(c, page, "linked")
	default:
		h.setSessionCookie(c, res.Token)
		c.Redirect(http.StatusSeeOther, safeNext(res.Next))
	}
}

// notices 是跳转回来后显示的话。网址里只放代号，别人没法借它显示自己的文字。
var notices = map[string]string{
	"oauth_failed": "第三方登录没有成功，请再试一次或换一种方式",
	"not_linked":   auth.ErrNotLinked.Error(),
	"link_failed":  "没有绑定成功。可能这个账号已经绑定过，或者等太久了，请再试一次",
	"linked":       "绑定好了，以后可以用它登录",
}

func (h *Handler) UnlinkOAuth(c *gin.Context) {
	rp, _ := h.relyingParty(c)
	if err := h.auth.Unlink(c.Request.Context(), currentSession(c), userParam(c), rp.ID, clientOf(c)); err != nil {
		authError(c, "解绑", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "已解绑"})
}

func (h *Handler) RemovePassword(c *gin.Context) {
	rp, _ := h.relyingParty(c)
	if err := h.auth.RemovePassword(c.Request.Context(), currentSession(c), rp.ID, clientOf(c)); err != nil {
		authError(c, "移除密码", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "密码已移除，以后用别的方式登录"})
}

// ---- Passkey ----

func (h *Handler) passkeyOptions(c *gin.Context, kind string, opts any, browser string, err error) {
	if err != nil {
		authError(c, "开始 Passkey", err)
		return
	}
	h.setFlowCookie(c, kind, browser)
	c.JSON(http.StatusOK, opts)
}

func (h *Handler) BeginPasskey(c *gin.Context) {
	if rp, ok := h.needRP(c); ok {
		o, b, err := h.auth.BeginPasskey(c.Request.Context(), currentSession(c), rp)
		h.passkeyOptions(c, "pk", o, b, err)
	}
}

type passkeyBody struct {
	Name       string          `json:"name"`
	Next       string          `json:"next"`
	Credential json.RawMessage `json:"credential"`
}

func readPasskey(c *gin.Context) (b passkeyBody, ok bool) {
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10))
	if err != nil || json.Unmarshal(raw, &b) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对"})
		return b, false
	}
	return b, true
}

func (h *Handler) FinishPasskey(c *gin.Context) {
	b, ok := readPasskey(c)
	if !ok {
		return
	}
	rp, ok := h.needRP(c)
	if !ok {
		return
	}
	if err := h.auth.FinishPasskey(c.Request.Context(), currentSession(c), rp, h.takeFlowCookie(c, "pk"), b.Name, b.Credential, clientOf(c)); err != nil {
		authError(c, "添加 Passkey", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Passkey 已添加"})
}

func (h *Handler) BeginPasskeyLogin(c *gin.Context) {
	if !h.loginIPs.allow(limitKey(c.ClientIP())) {
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "试的次数太多，请稍后再试"})
		return
	}
	var req struct{ Email string }
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4<<10)
	_ = c.ShouldBindJSON(&req)
	if rp, ok := h.needRP(c); ok {
		o, b, err := h.auth.BeginPasskeyLogin(c.Request.Context(), rp, req.Email)
		h.passkeyOptions(c, "pk", o, b, err)
	}
}

func (h *Handler) FinishPasskeyLogin(c *gin.Context) {
	b, ok := readPasskey(c)
	if !ok {
		return
	}
	rp, ok := h.needRP(c)
	if !ok {
		return
	}
	token, err := h.auth.FinishPasskeyLogin(c.Request.Context(), rp, h.takeFlowCookie(c, "pk"), b.Credential, clientOf(c))
	if err != nil {
		authError(c, "Passkey 登录", err)
		return
	}
	h.setSessionCookie(c, token)
	c.JSON(http.StatusOK, gin.H{"next": safeNext(b.Next)})
}

func (h *Handler) BeginPasskeyVerify(c *gin.Context) {
	if rp, ok := h.needRP(c); ok {
		o, b, err := h.auth.BeginPasskeyVerify(c.Request.Context(), currentSession(c), rp)
		h.passkeyOptions(c, "pk", o, b, err)
	}
}

func (h *Handler) FinishPasskeyVerify(c *gin.Context) {
	b, ok := readPasskey(c)
	if !ok {
		return
	}
	rp, ok := h.needRP(c)
	if !ok {
		return
	}
	if err := h.auth.FinishPasskeyVerify(c.Request.Context(), currentSession(c), rp, h.takeFlowCookie(c, "pk"), b.Credential, clientOf(c)); err != nil {
		authError(c, "用 Passkey 确认身份", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *Handler) RenamePasskey(c *gin.Context) {
	var req struct{ Name string }
	_ = c.ShouldBindJSON(&req)
	if err := h.auth.RenamePasskey(c.Request.Context(), currentSession(c), userParam(c), req.Name); err != nil {
		authError(c, "改名", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "已改名"})
}

func (h *Handler) RemovePasskey(c *gin.Context) {
	rp, _ := h.relyingParty(c)
	if err := h.auth.RemovePasskey(c.Request.Context(), currentSession(c), userParam(c), rp.ID, clientOf(c)); err != nil {
		authError(c, "删除 Passkey", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "已删除"})
}

// accountData 是「我的账号」页的内容。
func (h *Handler) accountData(c *gin.Context) (gin.H, error) {
	ctx, u := c.Request.Context(), currentUser(c)
	rp, ok := h.relyingParty(c)
	hasPw, err := h.auth.HasPassword(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	ids, err := h.auth.Identities(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	keys, err := h.auth.Passkeys(ctx, u.ID, rp.ID)
	if err != nil {
		return nil, err
	}
	providers, err := h.store.Providers(true)
	if err != nil {
		return nil, err
	}
	note := c.Query("note")
	return gin.H{"Title": "我的账号", "HasPassword": hasPw, "Identities": ids, "Passkeys": keys, "Providers": providers, "PasskeyOK": ok, "Note": notices[note], "NoteOK": note == "linked"}, nil
}

// ---- 设置里的第三方登录 ----

func (h *Handler) ShowSSO(c *gin.Context) {
	list, err := h.store.Providers(false)
	if err != nil {
		log.Printf("[Web] 读取第三方登录设置失败: %v", err)
		c.String(http.StatusInternalServerError, "系统出错，请稍后再试")
		return
	}
	site := h.siteURL(c)
	var rows []gin.H
	for _, p := range list {
		rows = append(rows, gin.H{"P": p, "Callback": site + callbackPath(p.Key), "HasSecret": p.ClientSecret != ""})
	}
	// 回调地址要先抄到对方后台，所以没用掉之前一直是同一个。
	next := h.setting(keyNextProvider)
	if used := slices.ContainsFunc(list, func(p *auth.Provider) bool { return p.Key == next }); used || next == "" {
		next = strings.ToLower(rand.Text()[:10])
		if err := h.store.SetSetting(keyNextProvider, next); err != nil {
			log.Printf("[Web] 保存回调地址失败: %v", err)
		}
	}
	fresh := &auth.Provider{Key: next, Kind: auth.KindOIDC, Enabled: true}
	h.page(c, http.StatusOK, "sso.html", gin.H{"Title": "第三方登录", "Rows": rows, "New": gin.H{"P": fresh, "Callback": site + callbackPath(fresh.Key), "IsNew": true}})
}

var providerKey = regexp.MustCompile(`^[a-z0-9]{10}$`)

func (h *Handler) SaveSSO(c *gin.Context) {
	var r struct {
		Key          string `json:"key"`
		Name         string `json:"name"`
		Kind         string `json:"kind"`
		Issuer       string `json:"issuer"`
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
		Scopes       string `json:"scopes"`
		AuthURL      string `json:"auth_url"`
		TokenURL     string `json:"token_url"`
		UserinfoURL  string `json:"userinfo_url"`
		SubjectField string `json:"subject_field"`
		EmailField   string `json:"email_field"`
		Enabled      bool   `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&r); err != nil || !providerKey.MatchString(r.Key) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对"})
		return
	}
	t := strings.TrimSpace
	p := &auth.Provider{Key: r.Key, Name: t(r.Name), Kind: r.Kind, Issuer: t(r.Issuer), ClientID: t(r.ClientID), ClientSecret: t(r.ClientSecret), Scopes: t(r.Scopes),
		AuthURL: t(r.AuthURL), TokenURL: t(r.TokenURL), UserinfoURL: t(r.UserinfoURL), SubjectField: t(r.SubjectField), EmailField: t(r.EmailField), Enabled: r.Enabled}
	old, err := h.store.ProviderByKey(p.Key)
	if err != nil {
		serverError(c, "读取第三方登录设置", err)
		return
	}
	ctx := c.Request.Context()
	if old != nil {
		p.ID = old.ID
		moved := old.Kind != p.Kind || old.Issuer != p.Issuer || old.AuthURL != p.AuthURL || old.TokenURL != p.TokenURL || old.UserinfoURL != p.UserinfoURL || old.SubjectField != p.SubjectField
		if moved { // 换了身份源，对方的用户编号就不是同一套了；密钥也不能发给新地址
			if n, err := h.auth.LinkedCount(ctx, old.ID); err != nil {
				serverError(c, "读取绑定", err)
				return
			} else if n > 0 {
				c.JSON(http.StatusBadRequest, gin.H{"error": "已经有人绑定了这个登录方式，不能改成另一家。请新加一个"})
				return
			}
			if p.ClientSecret == "" && old.ClientSecret != "" {
				c.JSON(http.StatusBadRequest, gin.H{"error": "换了地址要重新填 Client Secret"})
				return
			}
		}
		if p.ClientSecret == "" {
			p.ClientSecret = old.ClientSecret
		}
	}
	if p.Enabled || old == nil { // 停用时对方可能已经连不上，不检查
		if err := p.Check(ctx); err != nil {
			authError(c, "检查第三方登录", err)
			return
		}
	}
	rp, _ := h.relyingParty(c)
	if err := h.auth.WithoutProvider(ctx, p.ID, rp.ID, func(tx *sql.Tx) error { return h.store.SaveProvider(ctx, tx, p) }); err != nil {
		authError(c, "保存第三方登录", err)
		return
	}
	h.auth.Audit(ctx, "oauth.provider_saved", currentUser(c).ID, 0, clientOf(c), p.Name)
	c.JSON(http.StatusOK, gin.H{"message": "已保存，马上生效"})
}

func (h *Handler) DeleteSSO(c *gin.Context) {
	p, err := h.store.ProviderByKey(c.Param("key"))
	if err != nil || p == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "找不到这个登录方式"})
		return
	}
	ctx := c.Request.Context()
	rp, _ := h.relyingParty(c)
	err = h.auth.WithoutProvider(ctx, p.ID, rp.ID, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM oauth_providers WHERE id = ?`, p.ID)
		return err
	})
	if err != nil {
		authError(c, "删除第三方登录", err)
		return
	}
	h.auth.Audit(ctx, "oauth.provider_deleted", currentUser(c).ID, 0, clientOf(c), p.Name)
	c.JSON(http.StatusOK, gin.H{"message": "已删除"})
}

// checkRP 检查设置页里填的 Passkey 域名。
func checkRP(id, origins string) (string, string, error) {
	id = strings.ToLower(strings.TrimSpace(id))
	list := splitList(origins)
	if id == "" {
		if len(list) > 0 {
			return "", "", errors.New("填了 Passkey 允许的网址，也要填域名")
		}
		return "", "", nil
	}
	for i, o := range list {
		o = strings.TrimRight(o, "/")
		u, err := url.Parse(o)
		if err != nil || u.Path != "" || u.Scheme != "https" && (u.Scheme != "http" || u.Hostname() != "localhost") || u.Hostname() != id && !strings.HasSuffix(u.Hostname(), "."+id) {
			return "", "", errors.New("Passkey 允许的网址要用 https，并且属于 " + id)
		}
		list[i] = o
	}
	rp := auth.RP{ID: id, Origins: list, Name: brand.Name}
	if len(list) == 0 {
		rp.Origins = []string{"https://" + id}
	}
	return id, strings.Join(list, ", "), rp.Check()
}
