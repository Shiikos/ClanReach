package handlers

import (
	"fmt"
	"html"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"clanreach/internal/models"
	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

// 个性化开头按邮箱缓存：写信页预览过的，真正发送时不再重复花钱。
type introCache struct {
	mu sync.Mutex
	m  map[string]string
}

func (c *introCache) get(k string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.m[k]
	return v, ok
}

func (c *introCache) set(k, v string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]string{}
	}
	if len(c.m) > 5000 {
		c.m = map[string]string{}
	}
	c.m[k] = v
}

var intros introCache

// installSendHooks 让发送流程能查客户资料、写个性化开头、加签名和退订链接。
func (h *Handler) installSendHooks() {
	services.Hooks = services.SendHooks{
		Profile:     h.recipientProfile,
		Intro:       h.personalIntro,
		Footer:      h.mailFooter,
		Unsubscribe: h.unsubscribeHeader,
		MaySend:     h.maySend,
	}
}

func (h *Handler) recipientProfile(email string) services.RecipientProfile {
	c, err := h.store.GetCustomerByEmailNormalized(email)
	if err != nil {
		return services.RecipientProfile{Email: email}
	}
	return services.RecipientProfile{Email: email, Name: c.ManagerName, Store: c.StoreName, Country: c.Country, City: c.State, Website: c.Website}
}

// personalIntro 用分析用模型（便宜的）按店名、城市和网站写一句个性化开头。没配 AI 或失败时返回空串，信里就不放这一句。
func (h *Handler) personalIntro(p services.RecipientProfile) string {
	if p.Website == "" {
		p.Website = services.GuessWebsiteFromEmail(p.Email)
	}
	research := h.store.ResearchForEmail(p.Email)
	key := introKey(p, research)
	if key == "" {
		return ""
	}
	if v, ok := intros.get(key); ok {
		return v
	}
	rs, err := h.resolveSettings()
	if err != nil || rs.AIKey() == "" {
		return ""
	}
	ai := h.deepseekFromSettings(rs)
	v, err := ai.WriteOpener(p.Store, p.City, p.Country, p.Website, rs.BrandProfile, research)
	if err != nil {
		log.Printf("[intro] %s 个性化开头没写成: %v", p.Store, err)
		return ""
	}
	intros.set(key, v)
	return v
}

// mailFooter 是信末的签名、寄件地址和退订链接。签名用这一轮负责人的。
func (h *Handler) mailFooter(r models.Recipient) string {
	rs, bulk, err := h.footerSettings(r)
	if err != nil {
		return ""
	}
	var b strings.Builder
	if rs.EmailSignature != "" {
		b.WriteString(`<p style="margin-top:16px">`)
		b.WriteString(strings.ReplaceAll(html.EscapeString(rs.EmailSignature), "\n", "<br>"))
		b.WriteString(`</p>`)
	}
	small := `<p style="margin-top:20px;font-size:12px;color:#888">`
	if u := h.unsubscribeLink(rs, r); u != "" && (bulk || rs.UnsubscribeLink) {
		b.WriteString(small + `If you'd rather not hear from us, <a href="` + html.EscapeString(u) + `" style="color:#888">unsubscribe here</a>.</p>`)
	}
	if bulk && rs.PostalAddress != "" {
		b.WriteString(small + strings.ReplaceAll(html.EscapeString(rs.PostalAddress), "\n", "<br>") + `</p>`)
	}
	return b.String()
}

func (h *Handler) unsubscribeHeader(r models.Recipient) string {
	rs, bulk, err := h.footerSettings(r)
	if err != nil || !bulk && !rs.UnsubscribeLink {
		return ""
	}
	return h.unsubscribeLink(rs, r)
}

// unsubscribeLink 是发给 r.Email（实际的 TO）的信里的退订链接，k 对应这个地址，以后换了 TO 也不会退订错人。
func (h *Handler) unsubscribeLink(rs *store.RuntimeSettings, r models.Recipient) string {
	u := unsubscribeURL(rs, r.TrackingToken)
	if u == "" || r.ID == 0 {
		return u
	}
	code, err := h.store.UnsubscribeCode(r.ID, r.Email, services.NewTrackingToken())
	if err != nil {
		log.Printf("[unsubscribe] 记录退订链接失败 recipient=%d: %v", r.ID, err)
		return u
	}
	return u + "?k=" + code
}

// footerSettings 取这一轮负责人的设置，bulk 表示收件人不止一位。
func (h *Handler) footerSettings(r models.Recipient) (*store.RuntimeSettings, bool, error) {
	st, n := h.store, 0
	if r.CampaignID != 0 {
		if s, err := h.store.CampaignSender(r.CampaignID); err == nil {
			st = s
		}
		n, _ = h.store.CountRecipients(r.CampaignID)
	}
	rs, err := st.ResolveSettings(h.cfg)
	return rs, n > 1, err
}

// Unsubscribe 是信末退订链接的落地页：GET 显示确认按钮，POST 才真正退订（防止邮件安全扫描误点）。
func (h *Handler) Unsubscribe(c *gin.Context) {
	token := strings.TrimSpace(c.Param("token"))
	r, err := h.store.GetRecipientByToken(token)
	page := func(msg string, form bool) {
		body := `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Unsubscribe</title>
<style>body{font-family:system-ui,sans-serif;background:#FCFAF2;color:#535953;display:flex;justify-content:center;padding:64px 20px}main{max-width:440px;background:#FFFFFB;border:1px solid rgba(189,192,186,.55);border-radius:12px;padding:28px}button{min-height:44px;padding:0 20px;border:0;border-radius:8px;background:#00896C;color:#fff;font-size:15px;cursor:pointer}</style></head><body><main><p>` + msg + `</p>`
		if form {
			body += `<form method="post"><button type="submit">Unsubscribe</button></form>`
		}
		body += `</main></body></html>`
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(body))
	}
	if err != nil || r == nil {
		page("This link is no longer valid.", false)
		return
	}
	// 退订的是这封信当时实际发给的人，不一定是名单里那个，也不一定是店里现在的 TO。
	const failed = "Sorry, something went wrong. Please reply to the email with “unsubscribe”."
	email, err := h.store.UnsubscribeEmail(r.ID, strings.TrimSpace(c.Query("k")))
	if err != nil {
		page(failed, false)
		return
	}
	emails, err := h.store.DoNotContactTargets(email)
	if err != nil {
		page(failed, false)
		return
	}
	shown := html.EscapeString(strings.Join(emails, " and "))
	if c.Request.Method != http.MethodPost {
		msg := "Click the button to stop receiving emails from us at " + shown + "."
		if len(r.CCList()) > 0 {
			// 抄送人收到的是同一个链接，分不出是谁点的，只退订页面上写的 TO。
			msg += "</p><p>Not your address? Reply to the email with “unsubscribe” and we will remove yours."
		}
		page(msg, true)
		return
	}
	already := true
	for _, e := range emails {
		dnc, _ := h.store.IsDoNotContact(e)
		already = already && dnc
	}
	if err := h.store.AddDoNotContact(email, "点了信里的退订链接"); err != nil {
		page(failed, false)
		return
	}
	if !already { // 邮箱服务商会重复提交，只记一次
		_ = h.store.AddSystemLog("info", "crm", fmt.Sprintf("%s 点了信里的退订链接，已加入永久不发名单", strings.Join(emails, "、")))
	}
	page("You have been unsubscribed. We will not send further emails to "+shown+".", false)
}

// introKey 是个性化开头的缓存键；空串表示信息太少，不写开头。
func introKey(p services.RecipientProfile, research string) string {
	key := strings.ToLower(strings.TrimSpace(p.Store + "|" + p.City + "|" + p.Website))
	if key == "||" && research == "" {
		return ""
	}
	if research != "" {
		// 调研过的店单独缓存，调研结论变了也会重新写。
		key += "|r" + strconv.Itoa(len(research)) + "|" + strings.ToLower(p.Email)
	}
	return key
}

// RecipientMail 是「看这封信」：发出去了的给实际发出的信；以前发的没存、或者还没发的，按这位收件人的资料换好占位符再给。
func (h *Handler) RecipientMail(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	r, err := h.store.GetRecipientByID(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "找不到这位收件人"})
		return
	}
	if subj, body := h.store.RecipientSentCopy(id); body != "" {
		c.JSON(http.StatusOK, gin.H{"subject": subj, "html": body, "exact": true})
		return
	}
	camp, err := h.store.GetCampaign(r.CampaignID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "找不到这一轮"})
		return
	}
	// 这一行是抄送人时，信实际发给店里的 TO，称呼也按 TO 写。
	to := strings.TrimSpace(r.ToAddr)
	if to == "" && r.SentAt == nil { // 已经发出、没记改投的，就是发给名单里那个邮箱
		if t, _, err := h.store.MailPlan(r.Email); err == nil && t != "" {
			to = t
		}
	}
	orig := *r
	mr := services.AddressedAsTO(h.store, orig, to)
	r = &mr
	subj := firstNonBlank(r.Subject, camp.Subject)
	body := firstNonBlank(r.HTMLBody, camp.HTMLBody)
	p := h.recipientProfile(r.Email)
	if strings.TrimSpace(p.Name) == "" {
		p.Name = r.Name
	}
	if p.Website == "" {
		p.Website = firstNonBlank(r.Website, services.GuessWebsiteFromEmail(r.Email))
	}
	// 个性化开头只用已经写好的，不为了看一眼再去花钱让 AI 写。
	intro := ""
	if services.HasIntroField(body) {
		if k := introKey(p, h.store.ResearchForEmail(r.Email)); k != "" {
			intro, _ = intros.get(k)
		}
		if intro == "" {
			intro = `<span style="background:#fff3c4">（这里是个性化开头：发信时 AI 按这家店写一句，每家不一样）</span>`
		}
	}
	subj = services.MergeFields(services.MergePlaceholders(subj, r.Name), services.RecipientProfile{Name: p.Name}, "")
	body = services.MergeFields(services.MergePlaceholders(services.WrapEmailHTML(body), r.Name), p, intro)
	if f := h.mailFooter(*r); f != "" {
		body += f
	}
	c.JSON(http.StatusOK, gin.H{"subject": subj, "html": body, "exact": false})
}
