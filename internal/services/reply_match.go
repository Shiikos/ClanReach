package services

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"clanreach/internal/models"
)

// ReplyThread 是一封来信回的是哪位收件人的信。
type ReplyThread struct {
	RecipientID, CampaignID int64
	// Original 是我们原来发给的人。只有来信的邮箱不在那封信上（换了邮箱或同事回的）时才有。
	Original string
}

// ThreadStore 靠邮件对话认回信，并存放等用户确认的来信。
type ThreadStore interface {
	// IsOurAddress：同事在对话里回复全部，不是客户回信。
	IsOurAddress(email string) (bool, error)
	FindReplyThread(messageIDs []string, from string) (ReplyThread, bool, error)
	FindKnownReplier(from string) (ReplyThread, bool, error)
	FindPossibleSender(from string, before time.Time) (ReplyThread, bool, error)
	SeenInboundReply(models.InboundReply) (bool, error)
	SeenPossibleReply(models.InboundReply) (bool, error)
	SavePossibleReply(models.InboundReply) (bool, error)
	// SaveInboundAttachments 存来信的附件，同一封信（sourceID 一样）只存一次。
	SaveInboundAttachments(sourceID int64, files []InboundFile) error
	MarkThreadReplied(recipientID int64, from, scoreEmail string) (bool, error)
	PostponeThread(recipientID int64, until time.Time) (bool, error)
	// 收件箱以外的文件夹各自的收信进度。
	GetFolderState(account, folder string) (uidValidity, lastUID uint32, err error)
	SetFolderState(account, folder string, uidValidity, lastUID uint32) error
	SetFolderError(account, folder, msg string) (changed bool, err error)
}

// threadIDs 取出来信引用的编号：直接回的那封最先，然后从新到旧。
func threadIDs(m IncomingMail) []string {
	refs := normalizeMessageIDs(m.References)
	ids := []string{m.InReplyTo}
	for i := len(refs) - 1; i >= 0; i-- {
		ids = append(ids, refs[i])
	}
	ids = normalizeMessageIDs(ids...)
	return ids[:min(len(ids), maxBounceIDs)]
}

// sameCompany：和发件邮箱同一个公司域名，是自己人。
func sameCompany(from, account string) bool {
	d := EmailDomain(from)
	return d != "" && d == EmailDomain(account) && !IsFreeEmailDomain(d)
}

// match 找这封信是谁回的。先看对话，再看邮箱；possible 为真表示只有公司域名对得上，要用户确认。
func (p *ReplyPoller) match(m IncomingMail, from, account string) (t ReplyThread, byThread, ok, possible bool, err error) {
	ours := sameCompany(from, account)
	if !ours {
		if ours, err = p.Store.IsOurAddress(from); err != nil {
			return
		}
	}
	trusted := !ours && !isBounceSender(from) // 看不懂的退信通知也会引用原信的编号
	if ids := threadIDs(m); trusted && len(ids) > 0 {
		if t, ok, err = p.Store.FindReplyThread(ids, from); err != nil || ok {
			return t, ok, ok, false, err
		}
	}
	if t.RecipientID, t.CampaignID, ok, err = p.Store.FindRecipientForReply(from, m.Date); err != nil || ok || !trusted {
		return t, false, ok, false, err
	}
	if t, ok, err = p.Store.FindKnownReplier(from); err != nil || ok {
		return t, ok, ok, false, err
	}
	// 群发的通知、垃圾箱里的信不拿去问用户。
	if m.Bulk || m.Junk {
		return
	}
	t, possible, err = p.Store.FindPossibleSender(from, m.Date)
	return t, false, false, possible, err
}

// OutOfOfficeDefaultDays：外出回复没写回来日期时，跟进推迟几天。
const OutOfOfficeDefaultDays = 7

// ApplyReply 处理一封对上了的客户回信：先停跟进、退订，再存进系统。中间出错时返回错误，
// 整封可以重来，不会出现信存下了、跟进却还在发的情况。
// byThread 表示靠对话对上了 r.RecipientID 这一行。返回是否新存入。
func ApplyReply(st ReplyStore, r models.InboundReply, class ReplyClass, byThread bool) (bool, error) {
	if seen, err := st.SeenInboundReply(r); err != nil || seen {
		return false, err
	}
	r.Category = class.Category
	msg := ""
	who := r.ContactEmail
	if r.AsEmail != "" {
		who = fmt.Sprintf("%s（用 %s 回的）", r.AsEmail, r.ContactEmail)
		byThread = true
	}
	// 这封信算谁的，就停谁的跟进；换了邮箱回的，两个邮箱都算。
	emails := []string{r.ContactEmail}
	if r.AsEmail != "" {
		emails = append(emails, r.AsEmail)
	}
	auto := false
	switch class.Category {
	case ReplyOutOfOffice:
		auto = true
		until := r.ReceivedAt.AddDate(0, 0, OutOfOfficeDefaultDays)
		if class.BackOn != nil {
			until = class.BackOn.AddDate(0, 0, 1)
		}
		var n int64
		for _, e := range emails {
			k, err := st.PostponeFollowups(e, until)
			if err != nil {
				return false, err
			}
			n += k
		}
		if byThread {
			if changed, err := st.PostponeThread(r.RecipientID, until); err != nil {
				return false, err
			} else if changed && n == 0 {
				n = 1
			}
		}
		msg = fmt.Sprintf("客户 %s 外出自动回复，不算回复；%d 封自动跟进推迟到 %s 之后", who, n, until.In(ScheduleLocation()).Format("2006-01-02"))
	case ReplyUnsubscribe:
		auto = true
		for _, e := range emails {
			if err := st.AddDoNotContact(e, "回信要求退订"); err != nil {
				return false, err
			}
		}
		msg = fmt.Sprintf("客户 %s 要求退订，已加入永久不发名单，以后不会再给这个邮箱发信", who)
		if r.AsEmail != "" {
			if _, err := st.MarkThreadReplied(r.RecipientID, r.ContactEmail, ""); err != nil {
				return false, err
			}
			msg = fmt.Sprintf("客户 %s 要求退订，两个邮箱都已加入永久不发名单，以后不会再发信", who)
		}
	case ReplyNotInterested:
		for _, e := range emails {
			if _, err := st.StopFollowupsForEmail(e, r.ReceivedAt); err != nil {
				return false, err
			}
		}
		if byThread {
			if _, err := st.MarkThreadReplied(r.RecipientID, r.ContactEmail, ""); err != nil {
				return false, err
			}
		}
		msg = fmt.Sprintf("客户 %s 回信：不感兴趣。自动跟进已停止，不加意向分", who)
	default:
		label := ReplyCategoryLabel(class.Category)
		var n int64
		for _, e := range emails {
			k, err := st.MarkRecipientReplied(e, r.ReceivedAt)
			if err != nil {
				return false, err
			}
			n += k
		}
		if byThread {
			score := ""
			if n == 0 {
				score = emails[len(emails)-1]
			}
			if changed, err := st.MarkThreadReplied(r.RecipientID, r.ContactEmail, score); err != nil {
				return false, err
			} else if changed {
				n++
			}
		}
		msg = fmt.Sprintf("客户 %s 又来了一封回信（%s）", who, label)
		if n > 0 {
			msg = fmt.Sprintf("客户 %s 回信了（%s），意向分 +%d，自动跟进停止", who, label, replyScoreForLog)
		}
	}
	isNew, err := st.SaveInboundReply(r)
	if err != nil || !isNew {
		return false, err
	}
	if auto { // 外出和退订由系统处理完了，不再提醒
		_ = st.MarkInboundReplyReadBySource(r.SourceID)
	}
	if r.InJunk {
		msg += "。这封信是在垃圾箱里找到的"
	}
	_ = st.AddSystemLog("info", "imap", msg)
	return true, nil
}

// replyScoreForLog 和 store.ReplyScore 一致（services 不能引用 store）。
const replyScoreForLog = 20

// junkOpener 是能打开垃圾箱的收信连接。打开后 State、List、Raw 都是垃圾箱里的信。
type junkOpener interface {
	// OpenJunk 以只读方式打开垃圾箱，返回它的名字；邮箱里没有垃圾箱时返回空。
	OpenJunk() (string, error)
}

// pollJunk 收件箱读完后再看一眼垃圾箱。出错只记日志，不影响收件箱。
func (p *ReplyPoller) pollJunk(ctx context.Context, box MailSession) int {
	j, ok := box.(junkOpener)
	if !ok || ctx.Err() != nil {
		return 0
	}
	n := 0
	folder, err := j.OpenJunk()
	if err == nil && folder != "" {
		n, err = p.pollFolder(box, folder)
	}
	msg := ""
	if err != nil {
		msg = clipText(err.Error(), 300)
		log.Printf("[Reply] 读垃圾箱失败: %v", err)
	}
	// 一直失败时只记一次。
	if changed, e := p.Store.SetFolderError(p.Key, "", msg); e == nil && changed && msg != "" {
		_ = p.Store.AddSystemLog("warning", "imap", "读不了 "+p.Account()+" 的垃圾箱，收件箱不受影响："+msg)
	}
	return n
}

func clipText(s string, n int) string {
	if r := []rune(strings.TrimSpace(s)); len(r) > n {
		return string(r[:n]) + "…"
	}
	return strings.TrimSpace(s)
}
