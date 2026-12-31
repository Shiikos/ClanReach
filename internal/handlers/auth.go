package handlers

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"clanreach/internal/auth"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
	"golang.org/x/time/rate"
)

const (
	cookieName       = "clanreach_session"
	secureCookieName = "__Host-" + cookieName
	sessionCtxKey    = "session"

	keySessionIdleHours = "session_idle_hours"
	keySessionMaxDays   = "session_max_days"
)

// UseAuth 接上登录服务。
func (h *Handler) UseAuth(s *auth.Service) {
	h.auth = s
	h.csrf = http.NewCrossOriginProtection()
	h.loginIPs = &ipLimiter{seen: map[string]*ipEntry{}}
	s.Limits = func() auth.Limits {
		idle, _ := strconv.Atoi(h.setting(keySessionIdleHours))
		days, _ := strconv.Atoi(h.setting(keySessionMaxDays))
		return auth.Limits{Idle: time.Duration(idle) * time.Hour, Max: time.Duration(days) * 24 * time.Hour}
	}
}

// ipLimiter 限制同一个 IP 每分钟最多试 10 次。
type ipLimiter struct {
	mu   sync.Mutex
	seen map[string]*ipEntry
}

type ipEntry struct {
	lim  *rate.Limiter
	last time.Time
}

func (l *ipLimiter) allow(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if len(l.seen) > 1000 {
		for k, e := range l.seen {
			if now.Sub(e.last) > 2*time.Minute { // 这么久没来，额度早就满了
				delete(l.seen, k)
			}
		}
	}
	e := l.seen[ip]
	if e == nil {
		e = &ipEntry{lim: rate.NewLimiter(rate.Every(6*time.Second), 10)}
		l.seen[ip] = e
	}
	e.last = now
	return e.lim.Allow()
}

// limitKey：IPv6 一户人家通常有整段 /64，按段算。
func limitKey(ip string) string {
	p := net.ParseIP(ip)
	if p == nil || p.To4() != nil {
		return ip
	}
	return p.Mask(net.CIDRMask(64, 128)).String()
}

// guard 挂在最外层：除了写明公开的接口，其他都要登录并且有对应的权限。
func (h *Handler) guard(access map[string]string) gin.HandlerFunc {
	return func(c *gin.Context) {
		h.useRealClient(c)
		hd := c.Writer.Header()
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("Referrer-Policy", "same-origin")
		hd.Set("Content-Security-Policy", pageCSP)

		path := c.FullPath()
		need := access[c.Request.Method+" "+path] // 没匹配到任何接口时是空的，也要先登录
		// /mcp 和退订不看登录 Cookie，别的网站发来也冒充不了谁。
		if path != "/mcp" && path != "/u/:token" {
			if err := h.csrf.Check(c.Request); err != nil || badSocketOrigin(c.Request) {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "请求来自别的网站，已拒绝"})
				return
			}
		}
		if need == public {
			c.Next()
			return
		}
		sess, err := h.auth.Lookup(c.Request.Context(), h.sessionToken(c))
		if errors.Is(err, auth.ErrNoSession) {
			h.askLogin(c)
			return
		}
		if err != nil {
			log.Printf("[Auth] 查会话失败: %v", err)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "系统出错，请稍后再试"})
			return
		}
		if path == "" {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		if !sess.User.Can(need) { // need 为空时也过不去
			if wantsPage(c) {
				c.String(http.StatusForbidden, "你没有权限打开这个页面，请找管理员")
				c.Abort()
			} else {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "你没有权限做这件事，请找管理员"})
			}
			return
		}
		hd.Set("Cache-Control", "no-store") // 退出后按返回键也看不到
		c.Set(sessionCtxKey, sess)
		c.Next()
	}
}

// badSocketOrigin：WebSocket 是 GET，跨站检查不管它，这里单独看来源。
func badSocketOrigin(r *http.Request) bool {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return false
	}
	u, err := url.Parse(r.Header.Get("Origin"))
	return err != nil || !strings.EqualFold(u.Host, r.Host)
}

func wantsPage(c *gin.Context) bool {
	return c.Request.Method == http.MethodGet && !strings.HasPrefix(c.Request.URL.Path, "/api/") && strings.Contains(c.GetHeader("Accept"), "text/html")
}

func (h *Handler) askLogin(c *gin.Context) {
	if !wantsPage(c) {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "登录已失效，请刷新页面重新登录"})
		return
	}
	target := "/login"
	if ok, err := h.auth.HasUsers(c.Request.Context()); err == nil && !ok {
		target = "/setup"
	} else if c.Request.URL.Path != "/" {
		target += "?next=" + url.QueryEscape(c.Request.URL.RequestURI())
	}
	c.Redirect(http.StatusSeeOther, target)
	c.Abort()
}

func currentSession(c *gin.Context) *auth.Session {
	s, _ := c.Get(sessionCtxKey)
	sess, _ := s.(*auth.Session)
	return sess
}

// currentUser 是当前登录的人，只从服务端会话来，不看请求里传的任何用户 ID。
func currentUser(c *gin.Context) *auth.User {
	if s := currentSession(c); s != nil {
		return s.User
	}
	return nil
}

func clientOf(c *gin.Context) auth.Client {
	return auth.Client{IP: c.ClientIP(), UserAgent: c.Request.UserAgent()}
}

const (
	viaHTTPSKey       = "via_https"
	keyTrustedProxies = "trusted_proxies"
)

// useRealClient 在请求来自登记过的反向代理时，换成访客真正的 IP，并记下外面是不是 HTTPS。
// 没登记的来源传什么 X-Forwarded-* 都不算数。
func (h *Handler) useRealClient(c *gin.Context) {
	host, port, err := net.SplitHostPort(c.Request.RemoteAddr)
	if err != nil {
		return
	}
	nets := h.trustedProxies()
	if !inNets(nets, net.ParseIP(host)) {
		return
	}
	if c.GetHeader("X-Forwarded-Proto") == "https" {
		c.Set(viaHTTPSKey, true)
	}
	// 从右往左找第一个不是代理的地址，左边的可能是访客自己伪造的。
	hops := strings.Split(strings.Join(c.Request.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		ip := net.ParseIP(strings.TrimSpace(hops[i]))
		if ip == nil {
			return
		}
		c.Request.RemoteAddr = net.JoinHostPort(ip.String(), port)
		if !inNets(nets, ip) {
			return
		}
	}
}

func inNets(nets []*net.IPNet, ip net.IP) bool {
	for _, n := range nets {
		if ip != nil && n.Contains(ip) {
			return true
		}
	}
	return false
}

func splitList(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(",，;； \t\r\n", r) })
}

func parseNets(list []string) ([]*net.IPNet, error) {
	var out []*net.IPNet
	for _, p := range list {
		if ip := net.ParseIP(p); ip != nil {
			if ip.To4() != nil {
				p += "/32"
			} else {
				p += "/128"
			}
		}
		_, n, err := net.ParseCIDR(p)
		if err != nil {
			return nil, fmt.Errorf("反向代理的地址 %q 不对，要填 IP 或网段，例如 172.16.0.0/12", p)
		}
		out = append(out, n)
	}
	return out, nil
}

func (h *Handler) proxySetting() string {
	switch v := h.setting(keyTrustedProxies); v {
	case "":
		return strings.Join(h.cfg.TrustedProxies, ", ")
	case store.Cleared:
		return ""
	default:
		return v
	}
}

func (h *Handler) trustedProxies() []*net.IPNet {
	nets, err := parseNets(splitList(h.proxySetting()))
	if err != nil {
		log.Printf("[Auth] %v", err)
	}
	return nets
}

// isHTTPS：程序自己不处理 HTTPS，要看可信的反向代理怎么说，或者公网地址是不是 https。
func (h *Handler) isHTTPS(c *gin.Context) bool {
	if c.Request.TLS != nil || c.GetBool(viaHTTPSKey) {
		return true
	}
	rs, err := h.resolveSettings()
	if err != nil {
		return false
	}
	u, err := url.Parse(rs.BaseURL)
	return err == nil && u.Scheme == "https" && strings.EqualFold(u.Host, c.Request.Host)
}

func (h *Handler) sessionToken(c *gin.Context) string {
	name := cookieName
	if h.isHTTPS(c) {
		name = secureCookieName
	}
	v, _ := c.Cookie(name)
	return v
}

// setSessionCookie 存登录令牌；token 为空就是删掉。
func (h *Handler) setSessionCookie(c *gin.Context, token string) {
	ck := &http.Cookie{Name: cookieName, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode}
	if h.isHTTPS(c) {
		ck.Name, ck.Secure = secureCookieName, true
	}
	if token == "" {
		ck.MaxAge = -1
	} else if l := h.auth.Limits(); l.Max > 0 {
		ck.MaxAge = int(l.Max.Seconds())
	} else {
		ck.MaxAge = int(auth.DefaultLimits.Max.Seconds())
	}
	http.SetCookie(c.Writer, ck)
}

// pageCSP 是所有页面默认的内容策略。页面里有很多内联 <script>，没法整个禁掉；
// 但可以禁止 onerror= 这类写在标签上的脚本：信件 HTML 万一漏了清洗，也执行不了。
const pageCSP = "script-src-attr 'none'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// authPage 给登录类页面加上严格的内容策略：只许加载本站的样式和脚本。
func authPage(c *gin.Context) {
	c.Header("Content-Security-Policy", "default-src 'none'; style-src 'self'; script-src 'self'; connect-src 'self'; img-src 'self' data:; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
	c.Header("Cache-Control", "no-store")
}

func (h *Handler) renderSetup(c *gin.Context, status int, msg string) {
	authPage(c)
	c.HTML(status, "setup.html", gin.H{"Title": "创建管理员账号", "Error": msg, "NeedToken": h.cfg.BootstrapToken != "",
		"Name": c.PostForm("name"), "Email": c.PostForm("email")})
}

// ShowSetup 是装好后第一次打开的注册页。有了用户以后就关闭。
func (h *Handler) ShowSetup(c *gin.Context) {
	used, err := h.auth.HasUsers(c.Request.Context())
	if err != nil {
		c.String(http.StatusInternalServerError, "系统出错，请稍后再试")
		return
	}
	if used {
		c.Redirect(http.StatusSeeOther, "/login")
		return
	}
	h.renderSetup(c, http.StatusOK, "")
}

func (h *Handler) Setup(c *gin.Context) {
	if !h.loginIPs.allow(limitKey(c.ClientIP())) {
		h.renderSetup(c, http.StatusTooManyRequests, "试的次数太多，请一分钟后再试")
		return
	}
	if want := h.cfg.BootstrapToken; want != "" && subtle.ConstantTimeCompare([]byte(want), []byte(c.PostForm("bootstrap_token"))) != 1 {
		h.renderSetup(c, http.StatusForbidden, "安装口令不对")
		return
	}
	u, err := h.auth.CreateFirstAdmin(c.Request.Context(), c.PostForm("name"), c.PostForm("email"), c.PostForm("password"), clientOf(c))
	var bad auth.InputError
	switch {
	case errors.Is(err, auth.ErrAlreadySetUp):
		c.Redirect(http.StatusSeeOther, "/login")
		return
	case errors.As(err, &bad):
		h.renderSetup(c, http.StatusBadRequest, bad.Error())
		return
	case err != nil:
		log.Printf("[Auth] 创建管理员失败: %v", err)
		h.renderSetup(c, http.StatusInternalServerError, "系统出错，请稍后再试")
		return
	}
	// 以前全系统共用的邮箱设置，归到第一个管理员名下。
	if err := h.store.AdoptMailbox(h.cfg); err != nil {
		log.Printf("[Auth] 转移原来的邮箱设置失败: %v", err)
	}
	token, err := h.auth.StartSession(c.Request.Context(), u.ID, "password", clientOf(c))
	if err != nil {
		log.Printf("[Auth] 建会话失败: %v", err)
		c.Redirect(http.StatusSeeOther, "/login")
		return
	}
	h.setSessionCookie(c, token)
	c.Redirect(http.StatusSeeOther, "/")
}

func (h *Handler) ShowLogin(c *gin.Context) {
	next := safeNext(c.Query("next"))
	if ok, err := h.auth.HasUsers(c.Request.Context()); err == nil && !ok {
		c.Redirect(http.StatusSeeOther, "/setup")
		return
	}
	if _, err := h.auth.Lookup(c.Request.Context(), h.sessionToken(c)); err == nil { // 已经登录了
		c.Redirect(http.StatusSeeOther, next)
		return
	}
	authPage(c)
	providers, err := h.store.Providers(true)
	if err != nil {
		log.Printf("[Auth] 读取第三方登录设置失败: %v", err)
	}
	_, passkey := h.relyingParty(c)
	c.HTML(http.StatusOK, "login.html", gin.H{"Next": next, "Providers": providers, "PasskeyOK": passkey, "Note": notices[c.Query("note")]})
}

// navData 是左边菜单要用的：当前是哪一页、谁在登录。
type navData struct {
	Active string
	Me     *auth.User
}

// page 渲染带左边菜单的页面，并带上当前登录的人。
func (h *Handler) page(c *gin.Context, status int, name string, data gin.H) {
	data["Me"] = currentUser(c)
	c.HTML(status, name, data)
}

func (h *Handler) ShowAccount(c *gin.Context) {
	data, err := h.accountData(c)
	if err != nil {
		log.Printf("[Auth] 打开我的账号失败: %v", err)
		c.String(http.StatusInternalServerError, "系统出错，请稍后再试")
		return
	}
	h.page(c, http.StatusOK, "account.html", data)
}

func (h *Handler) Login(c *gin.Context) {
	fail := func(status int, msg string) { c.JSON(status, gin.H{"error": msg}) }
	if !h.loginIPs.allow(limitKey(c.ClientIP())) {
		c.Header("Retry-After", "60")
		fail(http.StatusTooManyRequests, "试的次数太多，请稍后再试")
		return
	}
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		Next     string `json:"next"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8<<10)
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(http.StatusBadRequest, "请求格式不对")
		return
	}
	token, _, err := h.auth.Login(c.Request.Context(), req.Email, req.Password, clientOf(c))
	var wait auth.ErrTooMany
	switch {
	case errors.As(err, &wait):
		c.Header("Retry-After", strconv.Itoa(int(wait.Wait.Seconds())+1))
		fail(http.StatusTooManyRequests, wait.Error())
		return
	case errors.Is(err, auth.ErrBadLogin):
		fail(http.StatusUnauthorized, err.Error())
		return
	case err != nil:
		log.Printf("[Auth] 登录出错: %v", err)
		fail(http.StatusInternalServerError, "系统出错，请稍后再试")
		return
	}
	h.setSessionCookie(c, token)
	c.JSON(http.StatusOK, gin.H{"next": safeNext(req.Next)})
}

// safeNext 只许跳回本站的页面。
func safeNext(next string) string {
	u, err := url.Parse(next)
	if err != nil || u.IsAbs() || u.Host != "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.ContainsAny(next, "\\\r\n\t") {
		return "/"
	}
	return next
}

func (h *Handler) Logout(c *gin.Context) {
	if err := h.auth.Logout(c.Request.Context(), currentSession(c), clientOf(c)); err != nil {
		log.Printf("[Auth] 退出失败: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "没退出成功，请再试一次"})
		return
	}
	h.setSessionCookie(c, "")
	c.JSON(http.StatusOK, gin.H{"next": "/login"})
}

func (h *Handler) ChangePassword(c *gin.Context) {
	var req struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对"})
		return
	}
	token, err := h.auth.ChangePassword(c.Request.Context(), currentSession(c), req.Current, req.New, clientOf(c))
	var bad auth.InputError
	var wait auth.ErrTooMany
	switch {
	case errors.As(err, &bad):
		c.JSON(http.StatusBadRequest, gin.H{"error": bad.Error()})
	case errors.As(err, &wait):
		c.JSON(http.StatusTooManyRequests, gin.H{"error": wait.Error()})
	case err != nil:
		log.Printf("[Auth] 改密码出错: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "系统出错，请稍后再试"})
	default:
		h.setSessionCookie(c, token)
		c.JSON(http.StatusOK, gin.H{"message": "密码已修改，其他设备都已退出"})
	}
}
