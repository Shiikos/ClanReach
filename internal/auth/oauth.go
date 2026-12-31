package auth

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const (
	KindOIDC   = "oidc"
	KindOAuth2 = "oauth2"

	oauthFlowTTL = 10 * time.Minute
)

// Provider 是一个第三方身份源，全部来自设置，代码里没有哪一家的专门逻辑。
type Provider struct {
	ID                                  int64
	Key                                 string // 出现在回调地址里
	Name, Kind                          string
	Issuer                              string // 只有 OIDC 用
	ClientID, ClientSecret              string
	Scopes                              string
	AuthURL, TokenURL, UserinfoURL      string // 只有普通 OAuth2 用
	SubjectField, EmailField, NameField string
	Enabled                             bool
}

var (
	ErrNotLinked = errors.New("这个账号还没有绑定。请先用密码或 Passkey 登录，再到「我的账号」绑定")
	errOAuth     = InputError("第三方登录没有成功，请再试一次")
)

// oauthHTTP 只连 https（本机除外），有超时。
var oauthHTTP = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
	if len(via) > 3 {
		return errors.New("跳转太多次")
	}
	return safeURL(req.URL.String())
}}

func safeURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return InputError("网址格式不对：" + raw)
	}
	ip := net.ParseIP(u.Hostname())
	local := u.Hostname() == "localhost" || ip != nil && ip.IsLoopback()
	if u.Scheme != "https" && (u.Scheme != "http" || !local) {
		return InputError("网址要用 https：" + raw)
	}
	return nil
}

// Check 检查填写是否完整；OIDC 会真的去读一次对方的配置。
func (p *Provider) Check(ctx context.Context) error {
	if strings.TrimSpace(p.Name) == "" || strings.TrimSpace(p.ClientID) == "" {
		return InputError("名称和 Client ID 都要填")
	}
	switch p.Kind {
	case KindOIDC:
		if err := safeURL(p.Issuer); err != nil {
			return err
		}
		if _, err := discover(ctx, p.Issuer); err != nil {
			return InputError("读不到对方的配置，请检查 Issuer：" + err.Error())
		}
	case KindOAuth2:
		for _, u := range []string{p.AuthURL, p.TokenURL, p.UserinfoURL} {
			if err := safeURL(u); err != nil {
				return err
			}
		}
		if p.SubjectField == "" {
			return InputError("要填「用户编号」是哪个字段")
		}
	default:
		return InputError("请选类型")
	}
	return nil
}

var (
	discoverMu    sync.Mutex
	discoverCache = map[string]discovered{}
)

type discovered struct {
	p  *oidc.Provider
	at time.Time
}

// discover 读 OIDC 配置，缓存一小时。
func discover(ctx context.Context, issuer string) (*oidc.Provider, error) {
	discoverMu.Lock()
	d, ok := discoverCache[issuer]
	discoverMu.Unlock()
	if ok && time.Since(d.at) < time.Hour {
		return d.p, nil
	}
	// 公钥以后还要用这个客户端去取，所以不跟着这次请求一起取消。
	p, err := oidc.NewProvider(oidc.ClientContext(context.WithoutCancel(ctx), oauthHTTP), issuer)
	if err != nil {
		return nil, err
	}
	discoverMu.Lock()
	discoverCache[issuer] = discovered{p, time.Now()}
	discoverMu.Unlock()
	return p, nil
}

func (p *Provider) config(ctx context.Context, redirect string) (*oauth2.Config, *oidc.Provider, error) {
	c := &oauth2.Config{ClientID: p.ClientID, ClientSecret: p.ClientSecret, RedirectURL: redirect, Scopes: strings.Fields(p.Scopes),
		Endpoint: oauth2.Endpoint{AuthURL: p.AuthURL, TokenURL: p.TokenURL}}
	if p.Kind != KindOIDC {
		return c, nil, nil
	}
	op, err := discover(ctx, p.Issuer)
	if err != nil {
		return nil, nil, err
	}
	c.Endpoint = op.Endpoint()
	if len(c.Scopes) == 0 {
		c.Scopes = []string{"openid", "profile", "email"}
	} else if !strings.Contains(" "+strings.Join(c.Scopes, " ")+" ", " openid ") {
		c.Scopes = append([]string{"openid"}, c.Scopes...)
	}
	return c, op, nil
}

type oauthFlow struct {
	Provider                        int64
	Nonce, Verifier, Redirect, Next string
}

// StartOAuth 开始一次第三方登录，返回要跳去的网址和只放进浏览器 Cookie 的随机值。
// linkTo 不为 0 时是给这个已登录的人绑定账号。
func (s *Service) StartOAuth(ctx context.Context, p *Provider, redirect, next string, linkTo int64) (target, browser string, err error) {
	c, _, err := p.config(ctx, redirect)
	if err != nil {
		return "", "", err
	}
	state, _, err := newToken()
	if err != nil {
		return "", "", err
	}
	if browser, _, err = newToken(); err != nil {
		return "", "", err
	}
	f := oauthFlow{Provider: p.ID, Verifier: oauth2.GenerateVerifier(), Redirect: redirect, Next: next}
	opts := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(f.Verifier)}
	if p.Kind == KindOIDC {
		if f.Nonce, _, err = newToken(); err != nil {
			return "", "", err
		}
		opts = append(opts, oidc.Nonce(f.Nonce))
	}
	if err := s.putFlow(ctx, "oauth", state, browser, linkTo, f, oauthFlowTTL); err != nil {
		return "", "", err
	}
	return c.AuthCodeURL(state, opts...), browser, nil
}

// OAuthResult 是回调处理完的结果：Token 是新会话；Linked 为真表示绑定好了。
type OAuthResult struct {
	Token, Next string
	Linked      bool
}

// FinishOAuth 处理回调。sess 是这个浏览器现在的登录，绑定时必须还是发起的那个人。
// 出错时 linking 告诉网页层该回到哪一页。
func (s *Service) FinishOAuth(ctx context.Context, p *Provider, q url.Values, browser string, sess *Session, cl Client) (res OAuthResult, linking bool, err error) {
	var f oauthFlow
	linkTo, err := s.takeFlow(ctx, "oauth", q.Get("state"), browser, &f)
	if err != nil {
		return res, false, err
	}
	linking = linkTo != 0
	fail := func(reason string) (OAuthResult, bool, error) {
		_ = s.audit(ctx, s.db, "oauth.failed", 0, linkTo, cl, p.Name+"："+clip(reason, 200))
		return OAuthResult{}, linking, errOAuth
	}
	if f.Provider != p.ID {
		return fail("回调地址和发起时的不一致")
	}
	if e := q.Get("error"); e != "" {
		return fail("对方返回 " + e)
	}
	if linking && (sess == nil || sess.User.ID != linkTo) {
		return res, true, InputError("登录的人换了，请重新绑定")
	}
	subject, email, err := p.identify(ctx, q, f)
	if err != nil {
		return fail(err.Error())
	}
	now := s.now().Unix()
	if linking {
		r, err := s.db.ExecContext(ctx, `INSERT INTO oauth_identities (provider_id, subject, user_id, email, created_at) VALUES (?, ?, ?, ?, ?) ON CONFLICT(provider_id, subject) DO NOTHING`, p.ID, subject, linkTo, clip(email, 254), now)
		if err != nil {
			return res, true, err
		}
		if n, _ := r.RowsAffected(); n != 1 {
			return res, true, InputError("这个账号已经绑定过了")
		}
		return OAuthResult{Linked: true}, true, s.audit(ctx, s.db, "oauth.linked", linkTo, linkTo, cl, p.Name)
	}
	// 只认 (身份源, 对方的用户编号)，不看邮箱。邮箱一样也不自动合并。
	var uid int64
	err = s.db.QueryRowContext(ctx, `UPDATE oauth_identities SET last_used_at = ? WHERE provider_id = ? AND subject = ? RETURNING user_id`, now, p.ID, subject).Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) {
		_ = s.audit(ctx, s.db, "oauth.failed", 0, 0, cl, p.Name+"：没有绑定")
		return res, false, ErrNotLinked
	}
	if err != nil {
		return res, false, err
	}
	if _, err := s.UserByID(ctx, uid); errors.Is(err, ErrNoSession) {
		_ = s.audit(ctx, s.db, "login.failed", 0, uid, cl, "disabled")
		return res, false, errOAuth
	} else if err != nil {
		return res, false, err
	}
	res.Next = f.Next
	res.Token, err = s.StartSession(ctx, uid, "oauth", cl)
	return res, false, err
}

// identify 用授权码换令牌，验证后返回对方的用户编号。令牌用完就丢，不保存。
func (p *Provider) identify(ctx context.Context, q url.Values, f oauthFlow) (subject, email string, err error) {
	c, op, err := p.config(ctx, f.Redirect)
	if err != nil {
		return "", "", err
	}
	if iss := q.Get("iss"); iss != "" && op != nil && iss != p.Issuer {
		return "", "", errors.New("回调里的 iss 不是这个身份源")
	}
	ctx = oidc.ClientContext(ctx, oauthHTTP)
	tok, err := c.Exchange(ctx, q.Get("code"), oauth2.VerifierOption(f.Verifier))
	if err != nil {
		var re *oauth2.RetrieveError
		if errors.As(err, &re) { // 完整的错误里可能带有对方返回的内容，只留错误码
			return "", "", fmt.Errorf("换令牌失败 %d %s", re.Response.StatusCode, re.ErrorCode)
		}
		return "", "", errors.New("换令牌失败")
	}
	claims := map[string]any{}
	if op != nil {
		raw, _ := tok.Extra("id_token").(string)
		if raw == "" {
			return "", "", errors.New("对方没有返回 id_token")
		}
		id, err := op.VerifierContext(ctx, &oidc.Config{ClientID: p.ClientID}).Verify(ctx, raw)
		if err != nil {
			return "", "", errors.New("id_token 没有通过验证")
		}
		if f.Nonce == "" || subtle.ConstantTimeCompare([]byte(id.Nonce), []byte(f.Nonce)) != 1 {
			return "", "", errors.New("nonce 不对")
		}
		if err := id.Claims(&claims); err != nil {
			return "", "", err
		}
		if id.Subject == "" {
			return "", "", errors.New("id_token 里没有 sub")
		}
		return id.Subject, field(claims, p.EmailField, "email"), nil
	}
	resp, err := c.Client(ctx, tok).Get(p.UserinfoURL)
	if err != nil {
		return "", "", errors.New("读取用户信息失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("读取用户信息失败 %d", resp.StatusCode)
	}
	d := json.NewDecoder(io.LimitReader(resp.Body, 1<<20))
	d.UseNumber()
	if err := d.Decode(&claims); err != nil {
		return "", "", errors.New("用户信息不是 JSON")
	}
	if subject = field(claims, p.SubjectField, "sub"); subject == "" {
		return "", "", fmt.Errorf("用户信息里没有 %s", p.SubjectField)
	}
	return subject, field(claims, p.EmailField, "email"), nil
}

// field 取一个字段，支持 data.id 这样的多层名字。只接受文字和数字。
func field(m map[string]any, path, def string) string {
	if path == "" {
		path = def
	}
	var v any = m
	for _, k := range strings.Split(path, ".") {
		mm, _ := v.(map[string]any)
		v = mm[k]
	}
	switch x := v.(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	}
	return ""
}

// Identity 是「我的账号」里已绑定的第三方账号。
type Identity struct {
	ID              int64
	Provider, Email string
	Enabled         bool
	CreatedAt       time.Time
}

func (s *Service) Identities(ctx context.Context, userID int64) ([]Identity, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT i.id, p.name, i.email, p.enabled, i.created_at FROM oauth_identities i JOIN oauth_providers p ON p.id = i.provider_id WHERE i.user_id = ? ORDER BY i.id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Identity
	for rows.Next() {
		var i Identity
		var at int64
		if err := rows.Scan(&i.ID, &i.Provider, &i.Email, &i.Enabled, &at); err != nil {
			return nil, err
		}
		i.CreatedAt = time.Unix(at, 0)
		out = append(out, i)
	}
	return out, rows.Err()
}

func (s *Service) Unlink(ctx context.Context, sess *Session, id int64, rpID string, cl Client) error {
	return s.removeMethod(ctx, sess, rpID, cl, "oauth.unlinked", "", `DELETE FROM oauth_identities WHERE id = ? AND user_id = ?`, id, sess.User.ID)
}

// WithoutProvider 停用或删除身份源前调用：do 在事务里改，改完如果有人没有别的登录方式就撤回。
func (s *Service) WithoutProvider(ctx context.Context, id int64, rpID string, do func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT user_id FROM oauth_identities WHERE provider_id = ?`, id)
	if err != nil {
		return err
	}
	var users []int64
	for rows.Next() {
		var u int64
		if err := rows.Scan(&u); err != nil {
			rows.Close()
			return err
		}
		users = append(users, u)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if err := do(tx); err != nil {
		return err
	}
	for _, u := range users {
		var left int
		var name string
		if err := tx.QueryRowContext(ctx, `SELECT u.name, `+methodCount+` FROM users u WHERE u.id = ?`, rpID, u).Scan(&name, &left); err != nil {
			return err
		}
		if left == 0 {
			return InputError(name + " 只能用这个方式登录，要先让他加一个别的登录方式")
		}
	}
	return tx.Commit()
}

// LinkedCount 数有几个账号绑定了这个身份源。
func (s *Service) LinkedCount(ctx context.Context, providerID int64) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM oauth_identities WHERE provider_id = ?`, providerID).Scan(&n)
	return n, err
}
