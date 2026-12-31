package handlers

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/mail"
	"regexp"
	"strconv"
	"strings"

	"clanreach/internal/models"
	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

const (
	maxForwardNote = 1000
	maxForwardMail = 20000 // 来信和原信各最多带这么多字
)

var (
	forwardTokenRe = regexp.MustCompile(`^[0-9a-f]{32}$`)
	// 我们自己的追踪、退订链接。销售点了会算成客户点的，转出去之前去掉。
	ownLinkRe = regexp.MustCompile(`(?i)https?://[^\s<>"']+/(?:u|c|track)/[^\s<>"')\]]+`)
)

// checkMailAddress 只收单个普通邮箱。它会直接写进信头，换行、逗号、尖括号都不行。
func checkMailAddress(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	a, err := mail.ParseAddress(s)
	if err != nil || a.Address != s || len(s) > 254 || strings.ContainsAny(s, " \t\r\n,;:<>\"()[]\\") {
		return "", errors.New("邮箱写得不对")
	}
	for _, r := range s {
		if r < 0x21 || r > 0x7e {
			return "", errors.New("邮箱写得不对")
		}
	}
	return s, nil
}

// forwardData 是回信页「转给销售」那一块。
func (h *Handler) forwardData(c *gin.Context, id int64) gin.H {
	d := gin.H{"Trial": services.MailRedirected()}
	list, err := h.mine(c).ListForwards(id)
	if err != nil {
		log.Printf("[Web] 读取转发记录失败: %v", err)
		d["Failed"] = true
	}
	d["List"] = list
	if rs, err := h.resolveSettings(); err == nil {
		d["To"] = rs.SalesEmails
	} else {
		log.Printf("[Web] 读取设置失败: %v", err)
		d["Failed"] = true
	}
	return d
}

// ForwardToSales 把一封回信转给销售，用当前用户自己的邮箱发。
// 顺序是先占位、再发、最后记结果；哪一步读不出数据都不发。
func (h *Handler) ForwardToSales(c *gin.Context) {
	bad := func(status int, msg string) { c.JSON(status, gin.H{"error": msg}) }
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		To    string `json:"to"`
		Note  string `json:"note"`
		Token string `json:"token"`
		Again bool   `json:"again"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || !forwardTokenRe.MatchString(req.Token) {
		bad(http.StatusBadRequest, "请求格式不对，刷新页面再试")
		return
	}
	st := h.mine(c)
	r, err := st.GetInboundReply(id)
	if errors.Is(err, sql.ErrNoRows) {
		bad(http.StatusNotFound, "找不到这封回信")
		return
	} else if err != nil {
		serverError(c, "读取回信", err)
		return
	}
	to, err := checkMailAddress(req.To)
	if err != nil {
		bad(http.StatusBadRequest, "销售的"+err.Error())
		return
	}
	note := strings.TrimSpace(strings.ReplaceAll(req.Note, "\r\n", "\n"))
	if len([]rune(note)) > maxForwardNote {
		bad(http.StatusBadRequest, fmt.Sprintf("说明太长了，最多 %d 个字", maxForwardNote))
		return
	}
	if msg, err := h.forwardBlocked(r, to); err != nil {
		serverError(c, "检查销售邮箱", err)
		return
	} else if msg != "" {
		bad(http.StatusBadRequest, msg)
		return
	}
	rs, err := h.mySettings(c)
	if err != nil {
		serverError(c, "读取发信设置", err)
		return
	}
	if err := checkSend(rs, 1); err != nil {
		bad(http.StatusBadRequest, err.Error())
		return
	}
	subject, body, err := h.forwardMail(r, currentUser(c).Name, note)
	if err != nil {
		serverError(c, "整理要转的资料", err)
		return
	}

	fid, err := st.ClaimForward(id, to, note, req.Token, req.Again)
	switch {
	case errors.Is(err, store.ErrForwardConfirm):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "confirm": h.forwardConfirmText(st, r)})
		return
	case errors.Is(err, store.ErrForwardBusy), errors.Is(err, store.ErrForwardRepeat):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	case err != nil:
		serverError(c, "转给销售", err)
		return
	}
	mailer := h.mailerFromSettings(rs)
	mailer.Counter = st
	// 和回复客户一样：算进今天发了几封，但不受每天的上限限制。
	res, sendErr := mailer.SendMail(services.Envelope{To: to, Kind: services.SendReply}, subject, body)
	status, errText := store.ForwardSent, ""
	switch {
	case services.IsDeliveryUnknown(sendErr):
		status, errText = store.ForwardUnknown, sendErr.Error()
	case sendErr != nil:
		status, errText = store.ForwardFailed, sendErr.Error()
	}
	recErr := st.FinishForward(fid, status, res.MessageID, errText)
	if recErr != nil {
		log.Printf("[forward] 记录转发结果失败 forward=%d status=%s: %v", fid, status, recErr)
	}
	who := fmt.Sprintf("回信 #%d（%s）转给销售 %s", id, r.ContactEmail, to)
	switch status {
	case store.ForwardUnknown:
		_ = h.store.AddSystemLog("error", "forward", who+"，结果不明："+errText+"。Message-ID "+res.MessageID)
		bad(http.StatusBadGateway, "不能确定有没有发出去，系统不会自动重发。先问一下销售收到没有，没收到再转一次")
	case store.ForwardFailed:
		_ = h.store.AddSystemLog("error", "forward", who+"失败："+errText)
		bad(http.StatusBadGateway, "没发出去："+errText)
	default:
		_ = h.store.AddSystemLog("info", "forward", who+"，已发出。Message-ID "+res.MessageID)
		msg := "已转给 " + to
		if services.MailRedirected() {
			msg = "试用模式：信发到了测试邮箱，没有发给 " + to
		}
		if recErr != nil {
			msg = "信已经发出，但没能记下来，请不要再转一次"
		} else if res.SentErr != nil {
			msg += "，但没能存进邮箱的「已发送」"
		}
		c.JSON(http.StatusOK, gin.H{"message": msg})
	}
}

// forwardBlocked 返回不能转给这个地址的原因；空的是可以。
func (h *Handler) forwardBlocked(r *models.InboundReply, to string) (string, error) {
	const same = "这是客户自己的邮箱，不能转给他"
	if strings.EqualFold(to, strings.TrimSpace(r.ContactEmail)) {
		return same, nil
	}
	if ct, err := h.store.GetContactByEmail(to); err == nil {
		if r.AccountID != 0 && ct.AccountID == r.AccountID {
			return same, nil
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	blocked, err := h.store.IsDoNotContact(to)
	if err == nil && !blocked {
		blocked, err = h.store.IsBouncedAddress(to)
	}
	if err != nil {
		return "", err
	}
	if blocked {
		return "这个邮箱退订过或退过信，不能再发", nil
	}
	return "", nil
}

func (h *Handler) forwardConfirmText(st *store.Store, r *models.InboundReply) string {
	list, _ := st.ListForwards(r.ID)
	for _, f := range list {
		switch f.Status {
		case store.ForwardSent:
			return fmt.Sprintf("%s已经转给 %s 了。再转一次？", shortTimeAny(f.At), f.To)
		case store.ForwardUnknown:
			return fmt.Sprintf("%s转给 %s 的那次不能确定有没有发出去，对方可能已经收到。确定再转一次？", shortTimeAny(f.At), f.To)
		}
	}
	return "这封已经转给 " + r.ForwardedTo + " 了。再转一次？"
}

// clipMail 去掉我们自己的追踪链接，并限制长度。
func clipMail(s string) string {
	s = ownLinkRe.ReplaceAllString(strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")), "[链接]")
	if r := []rune(s); len(r) > maxForwardMail {
		s = string(r[:maxForwardMail]) + "\n……（太长，后面的没带上）"
	}
	return s
}

// forwardMail 写转给销售的信：说明、客户来信、店铺资料和联系方式、我们的原信。
// 客户写的内容都按纯文本转义，信里不放图片和链接。
func (h *Handler) forwardMail(r *models.InboundReply, sender, note string) (subject, body string, err error) {
	name := firstNonBlank(r.StoreName, r.FromName, r.ContactEmail)
	subject = snippet("客户转给你跟进："+name, 100)
	var b strings.Builder
	// 信的纯文本部分是去掉标签得来的，所以换行处留一个真的换行；内容都在标签之间，引号不用转义。
	esc := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\n", "<br>\n")
	text := func(s string) string { return esc.Replace(s) }
	block := func(title, s string) {
		fmt.Fprintf(&b, `<h3 style="font-size:15px;margin:20px 0 6px">%s</h3>`+"\n"+`<div style="border-left:3px solid #ccc;padding-left:12px">%s</div>`+"\n\n", text(title), text(s))
	}
	fmt.Fprintf(&b, "<p>%s</p>\n\n", text(sender+" 把这位客户转给你跟进。请直接写信给客户："+r.ContactEmail))
	if note != "" {
		block("说明", note)
	}
	block("客户来信（"+shortTimeAny(r.ReceivedAt)+"）", clipMail("主题："+r.Subject+"\n\n"+r.Body))

	var info []string
	line := func(k, v string) {
		if v = strings.Join(strings.Fields(v), " "); v != "" {
			info = append(info, k+"："+v)
		}
	}
	line("店名", name)
	if r.AccountID != 0 {
		acc, err := h.store.GetAccountByID(r.AccountID)
		if err != nil {
			return "", "", err
		}
		contacts, err := h.store.ListContactsByAccountID(r.AccountID)
		if err != nil {
			return "", "", err
		}
		extra := h.store.GetStoreExtra(r.AccountID)
		line("网站", acc.Website)
		line("类型", extra.StoreType)
		line("地区", strings.Trim(acc.State+"，"+acc.Country, "，"))
		line("地址", acc.Address+" "+acc.ZipCode)
		line("店铺电话", acc.Phone)
		line("Instagram", extra.Instagram)
		for _, ct := range contacts[:min(len(contacts), 20)] {
			line("联系人", ct.ManagerName+" "+ct.Email+" "+ct.Phone)
		}
	} else {
		line("联系人", r.FromName+" "+r.ContactEmail)
	}
	block("店铺资料和联系方式", strings.Join(info, "\n"))

	origSubject, orig := "", ""
	if r.RecipientID != 0 {
		origSubject, orig = h.store.RecipientSentCopy(r.RecipientID)
	}
	if orig == "" {
		orig, _ = h.originalEmail(r)
	}
	if orig != "" {
		block("我们的原信", clipMail("主题："+firstNonBlank(origSubject, r.OriginalSubject)+"\n\n"+services.MailText(orig)))
	}
	return subject, b.String(), nil
}

// RecoverForwards 在服务启动时调用，见 store.RecoverInterruptedForwards。
func RecoverForwards(st *store.Store) {
	n, err := st.RecoverInterruptedForwards()
	if err != nil {
		log.Printf("[Main] 整理未完成的转发失败: %v", err)
	} else if n > 0 {
		_ = st.AddSystemLog("warning", "forward", fmt.Sprintf("服务重启时有 %d 封信正在转给销售，不能确定有没有发出，没有重发。请在回信页查看", n))
	}
}
