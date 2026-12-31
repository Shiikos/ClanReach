package services

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"log"
	"strings"
	"time"

	"clanreach/internal/models"
)

// ReplyStore 是读回信需要的存储接口。
type ReplyStore interface {
	// 收信进度：邮箱的 UIDVALIDITY 和已经处理到的最后一个 UID。
	GetIMAPPollState() (uidValidity, lastUID uint32, err error)
	SetIMAPPollState(uidValidity, lastUID uint32) error
	FindRecipientForReply(email string, receivedAt time.Time) (recipientID, campaignID int64, ok bool, err error)
	MarkRecipientReplied(email string, receivedAt time.Time) (int64, error)
	SaveInboundReply(models.InboundReply) (bool, error)
	AddSystemLog(level, source, message string) error
	BounceStore
	ThreadStore
	// 回信自动处理
	AddDoNotContact(email, reason string) error
	PostponeFollowups(email string, until time.Time) (int64, error)
	StopFollowupsForEmail(email string, receivedAt time.Time) (int64, error)
	MarkInboundReplyReadBySource(sourceID int64) error
}

// IncomingMail 是收件箱里一封信的信封，不含正文。
type IncomingMail struct {
	UID      uint32
	From     string
	FromName string
	Subject  string
	Date     time.Time

	MessageID   string
	InReplyTo   string
	References  string
	ContentType string
	Bulk        bool // 群发或自动发的信（有退订、列表这类信头）
	Junk        bool // 在垃圾箱里
}

// MailSession 是一次打开的收件箱连接。
type MailSession interface {
	// State 返回 UIDVALIDITY 和下一封新信会用的 UID。
	State() (uidValidity, uidNext uint32)
	// List 返回 UID 大于 after 的信，从旧到新。
	List(after uint32) ([]IncomingMail, error)
	// Raw 返回一封信的原文，最多前 limit 字节。
	Raw(uid uint32, limit int) ([]byte, error)
	Close()
}

// ReplyPoller 读一个收件箱，找出客户对活动邮件的回信：
// 标成「已回复」（自动跟进就不会再发），并把回信内容存进系统，方便在系统里查看和回复。
// 邮件服务器寄回来的退信也在这里认，见 bounce_handle.go。
// 先看这封信回的是哪封（客户可能换了邮箱），再看发件邮箱，见 reply_match.go。
// 只保存对上了活动收件人的信；只有公司域名一样的存成「可能是客户回信」。其他邮件不读正文、不保存。
type ReplyPoller struct {
	Store ReplyStore
	// Open 每次检查时按当前设置打开收件箱；没设置收信邮箱时返回 nil, nil。
	Open func(ctx context.Context) (MailSession, error)
	// Account 返回发件邮箱，自己发给自己的信要跳过。
	Account func() string
	// Key 是收信账号的标识。不同邮箱里信的编号可能一样，靠它区分。
	Key string
	// Classify 给回信分类；为空时只用关键词规则。
	Classify func(subject, body string, received time.Time) ReplyClass

	failing bool
}

func NewReplyPoller(st ReplyStore, open func(context.Context) (MailSession, error), account func() string) *ReplyPoller {
	return &ReplyPoller{Store: st, Open: open, Account: account}
}

func (p *ReplyPoller) runOnce() {
	n, err := p.Poll(context.Background())
	if n > 0 {
		log.Printf("[Reply] 新回信 %d 封", n)
	}
	if err != nil {
		log.Printf("[Reply] 收信失败: %v", err)
		// 连不上时会一直失败，只在第一次失败和恢复时各记一条日志。
		p.setError(err.Error())
		if !p.failing {
			_ = p.Store.AddSystemLog("warning", "imap", "读取 "+p.Account()+" 的回信失败，请检查这个邮箱的 IMAP："+err.Error())
		}
		p.failing = true
		return
	}
	p.setError("")
	if p.failing {
		_ = p.Store.AddSystemLog("info", "imap", "已恢复读取 "+p.Account()+" 的回信")
		p.failing = false
	}
}

// setError 把失败原因存给本人看。
func (p *ReplyPoller) setError(msg string) {
	if s, ok := p.Store.(interface{ SetMyPollError(string) error }); ok {
		_ = s.SetMyPollError(msg)
	}
}

// Poll 检查一次，返回新存入的回信数量。
func (p *ReplyPoller) Poll(ctx context.Context) (int, error) {
	box, err := p.Open(ctx)
	if err != nil || box == nil {
		return 0, err
	}
	defer box.Close()
	n, err := p.pollFolder(box, "")
	if err != nil {
		return n, err
	}
	return n + p.pollJunk(ctx, box), nil
}

// folderState、setFolderState 是一个文件夹的收信进度，folder 为空是收件箱。
func (p *ReplyPoller) folderState(folder string) (validity, lastUID uint32, err error) {
	if folder == "" {
		return p.Store.GetIMAPPollState()
	}
	return p.Store.GetFolderState(p.Key, folder)
}

func (p *ReplyPoller) setFolderState(folder string, validity, lastUID uint32) error {
	if folder == "" {
		return p.Store.SetIMAPPollState(validity, lastUID)
	}
	return p.Store.SetFolderState(p.Key, folder, validity, lastUID)
}

// pollFolder 处理 box 当前打开的文件夹里新来的信。
func (p *ReplyPoller) pollFolder(box MailSession, folder string) (int, error) {
	validity, uidNext := box.State()
	savedValidity, lastUID, err := p.folderState(folder)
	if err != nil {
		return 0, err
	}
	if savedValidity != validity {
		// 第一次运行、换了邮箱或邮箱被重建：从现在开始，只处理之后新来的信，不回头扫旧信。
		if uidNext > 0 {
			lastUID = uidNext - 1
		} else {
			lastUID = 0
		}
		return 0, p.setFolderState(folder, validity, lastUID)
	}
	if uidNext != 0 && uidNext-1 <= lastUID {
		return 0, nil
	}
	mails, err := box.List(lastUID)
	if err != nil {
		return 0, err
	}

	account := strings.ToLower(strings.TrimSpace(p.Account()))
	key := p.Key
	if folder != "" {
		key += "|folder:" + folder
	}
	saved := 0
	for _, m := range mails {
		m.Junk = folder != ""
		isNew, err := p.handle(box, sourceID(key, validity, m.UID), m, account)
		if err != nil {
			return saved, err // 进度停在上一封，下次从这封重试
		}
		if isNew {
			saved++
		}
		if err := p.setFolderState(folder, validity, m.UID); err != nil {
			return saved, err
		}
	}
	return saved, nil
}

// sourceID 由收信账号、邮箱标识和 UID 算出，同一封信永远一样，用来去重。
func sourceID(key string, validity, uid uint32) int64 {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s|%d|%d", key, validity, uid))
	return int64(binary.BigEndian.Uint64(sum[:8]) >> 1)
}

func (p *ReplyPoller) handle(box MailSession, id int64, m IncomingMail, account string) (bool, error) {
	from := strings.ToLower(strings.TrimSpace(m.From))
	if from == "" || from == account {
		return false, nil
	}
	if looksLikeBounce(m) {
		if done, err := p.handleBounce(box, m); err != nil || done {
			return false, err
		}
	}
	t, byThread, ok, possible, err := p.match(m, from, account)
	if err != nil || (!ok && !possible) {
		return false, err
	}
	text, files, err := readMail(box, m.UID)
	if err != nil {
		return false, err
	}
	body := clipReplyBody(StripQuotedReply(text))
	r := models.InboundReply{
		SourceID: id, RecipientID: t.RecipientID, CampaignID: t.CampaignID, AsEmail: t.Original,
		ContactEmail: from, FromName: m.FromName, Subject: m.Subject, Body: body,
		ReceivedAt: m.Date, InJunk: m.Junk, MailID: m.MessageID,
	}
	seen := p.Store.SeenInboundReply
	if possible {
		seen = p.Store.SeenPossibleReply
	}
	if old, err := seen(r); err != nil || old {
		return false, err
	}
	// 先存附件再存信：反过来的话中间断了，信就算处理过了，附件再也补不上。
	if err := p.Store.SaveInboundAttachments(id, files); err != nil {
		return false, err
	}
	if possible {
		isNew, err := p.Store.SavePossibleReply(r)
		if err == nil && isNew {
			_ = p.Store.AddSystemLog("info", "imap", fmt.Sprintf("%s 来的信可能是客户 %s 那家店的回信，请到「回信」里确认", from, t.Original))
		}
		return false, err
	}
	return ApplyReply(p.Store, r, p.classify(m.Subject, body, m.Date), byThread)
}

func (p *ReplyPoller) classify(subject, body string, received time.Time) ReplyClass {
	if p.Classify != nil {
		return p.Classify(subject, body, received)
	}
	c, _ := RuleClassifyReply(subject, body, received)
	return c
}

const maxReplyBodyChars = 20000

func clipReplyBody(body string) string {
	if r := []rune(body); len(r) > maxReplyBodyChars {
		return string(r[:maxReplyBodyChars]) + "\n……（内容过长，已截断）"
	}
	return body
}

// StripQuotedReply 去掉回信里引用的原信（"On ... wrote:"、"From: ..."、"> " 开头的行等）。
func StripQuotedReply(body string) string {
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	cut := len(lines)
	for i, l := range lines {
		t := strings.TrimSpace(l)
		lower := strings.ToLower(t)
		if (strings.HasPrefix(lower, "on ") && strings.HasSuffix(lower, "wrote:")) ||
			strings.HasPrefix(lower, "-----original message-----") ||
			strings.HasPrefix(t, "________________________________") ||
			(strings.HasPrefix(lower, "from:") && i > 0 && strings.Contains(strings.ToLower(strings.Join(lines[i:min(i+5, len(lines))], "\n")), "subject:")) ||
			strings.HasPrefix(t, "发件人:") || strings.HasPrefix(t, "发件人：") ||
			(strings.HasPrefix(t, "在") && strings.HasSuffix(t, "写道：")) {
			cut = i
			break
		}
	}
	kept := lines[:cut]
	var out []string
	for _, l := range kept {
		if strings.HasPrefix(strings.TrimSpace(l), ">") {
			continue
		}
		out = append(out, l)
	}
	s := strings.TrimSpace(strings.Join(out, "\n"))
	if s == "" {
		// 整封都是引用（比如只转发），保留原文。
		return strings.TrimSpace(body)
	}
	return s
}
