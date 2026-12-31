package services

import (
	"fmt"
	"strings"
	"time"
)

// SentMail 是我们发出过的一封信。
type SentMail struct {
	RecipientID, CampaignID int64
	Kind                    string // first、followup、reply
	To                      string // 实际发给的人，小写
	CC                      []string
	Email                   string // 名单里那一行的邮箱
}

const (
	SentFirst    = "first"
	SentFollowup = "followup"
	SentReply    = "reply"
)

// BounceStore 核对并记录退信。
type BounceStore interface {
	// FindSentMail 按 Message-ID 找我们发过的信，前面的编号优先。
	FindSentMail(messageIDs []string) (SentMail, bool, error)
	// FindSentMailTo 找在 before 之前从这个邮箱发给 addr 的最近一封。
	FindSentMailTo(addr string, before time.Time) (SentMail, bool, error)
	// RecordBounce 把 addr 记成退信，返回实际做了什么，见 Bounced* 常量。
	RecordBounce(m SentMail, addr, reason string) (string, error)
}

const (
	BouncedTO      = "to"      // 收件人标成了退信
	BouncedCC      = "cc"      // 抄送人退信，以后不再抄送他
	BouncedAddress = "address" // 只记下地址，名单里那一行不变
	BouncedReplied = "replied" // 对方已经回复过，状态不变
	BouncedAlready = "already" // 早就记过了
)

type sentMailRecorder interface {
	RecordSentMail(recipientID int64, kind, messageID, to string, cc []string) error
}

// recordSentMail 记下发出去的信的 Message-ID，以后退信和回信靠它对上。
// 结果不明的也记：对方可能真的收到了。确定没发出去的不记。
func recordSentMail(store interface{}, recipientID int64, kind string, env Envelope, res SendResult, sendErr error) {
	r, ok := store.(sentMailRecorder)
	if !ok || res.MessageID == "" || (sendErr != nil && !IsDeliveryUnknown(sendErr)) {
		return
	}
	cc := res.CC
	if cc == nil {
		cc = env.CC
	}
	if err := r.RecordSentMail(recipientID, kind, res.MessageID, env.To, cc); err != nil {
		// 记不上不影响发信，只是以后退信、换邮箱回信可能对不上。
		if s, ok := store.(interface {
			AddSystemLog(level, source, message string) error
		}); ok {
			_ = s.AddSystemLog("warning", "campaign_send", fmt.Sprintf("发给 %s 的信没记下编号（%v），对方退信或换邮箱回信时可能认不出来", env.To, err))
		}
	}
}

// 退信通知只取前 2 MB：说明和原信的信头都在前面。
const maxBounceBytes = 2 << 20

// handleBounce 处理一封像退信的信。返回 false 表示它其实不是退信，按普通来信处理。
func (p *ReplyPoller) handleBounce(box MailSession, m IncomingMail) (bool, error) {
	raw, err := box.Raw(m.UID, maxBounceBytes)
	if err != nil {
		return false, err
	}
	notice, ok := ParseBounce(raw)
	if !ok {
		return false, nil
	}
	mail, byID, err := p.Store.FindSentMail(notice.MessageIDs)
	if err != nil {
		return false, err
	}
	for _, f := range notice.Failures {
		sent, addr := mail, ""
		if byID {
			addr = bouncedRecipient(mail, f)
		} else if !m.Junk && (!f.Weak || len(notice.Failures) == 1) { // 垃圾箱里的假退信多，只认编号
			// 有的发信服务器会改掉 Message-ID：退而求其次，看这个地址我们是不是真的发过。
			for _, a := range f.Addresses {
				found := false
				if sent, found, err = p.Store.FindSentMailTo(a, m.Date); err != nil {
					return false, err
				} else if found {
					addr = a
					break
				}
			}
		}
		if addr == "" {
			if byID && f.Kind == BouncePermanent {
				_ = p.Store.AddSystemLog("warning", "imap", fmt.Sprintf("收到一封退信，是活动 #%d 发给 %s 的信，但分不清退的是哪个地址，没有改状态：%s", mail.CampaignID, mail.To, f.Reason))
			}
			continue
		}
		if f.Kind != BouncePermanent {
			_ = p.Store.AddSystemLog("info", "imap", fmt.Sprintf("发给 %s 的信暂时没送到，不算退信：%s", addr, f.Reason))
			continue
		}
		did, err := p.Store.RecordBounce(sent, addr, f.Reason)
		if err != nil {
			return false, err // 进度不前移，下次重试；重复记不会出错
		}
		switch did {
		case BouncedTO:
			_ = p.Store.AddSystemLog("warning", "imap", fmt.Sprintf("活动 #%d 发给 %s 的信被退回，已记为退信，不再跟进：%s", sent.CampaignID, addr, f.Reason))
		case BouncedCC:
			_ = p.Store.AddSystemLog("warning", "imap", fmt.Sprintf("活动 #%d 抄送给 %s 的信被退回，以后不再抄送他；收件人 %s 不受影响：%s", sent.CampaignID, addr, sent.To, f.Reason))
		case BouncedAddress:
			_ = p.Store.AddSystemLog("warning", "imap", fmt.Sprintf("发给 %s 的信被退回，以后不再发到这个地址：%s", addr, f.Reason))
		case BouncedReplied:
			_ = p.Store.AddSystemLog("warning", "imap", fmt.Sprintf("发给 %s 的信被退回，但对方已经回复过，「已回复」不变：%s", addr, f.Reason))
		}
	}
	return true, nil
}

// bouncedRecipient 算出退回来的是这封信的哪个收件人；分不清时返回空。
func bouncedRecipient(m SentMail, f BounceFailure) string {
	is := func(list []string, a string) bool {
		for _, x := range list {
			if strings.EqualFold(x, a) {
				return true
			}
		}
		return false
	}
	all := append([]string{m.To}, m.CC...)
	for _, a := range f.Addresses {
		if is(all, a) && !(f.Weak && len(m.CC) > 0) {
			return strings.ToLower(a)
		}
	}
	if len(m.CC) > 0 {
		return ""
	}
	if len(f.Addresses) == 0 {
		return m.To
	}
	// 只有一个收件人，退信写的是同一家公司的另一个地址：对方服务器把别名转给了真正的邮箱。
	// 换了域名的可能是对方自己设的转发，本人多半收到了，不算。
	for _, a := range f.Addresses {
		if d := EmailDomain(a); d != "" && d == EmailDomain(m.To) && !IsFreeEmailDomain(d) && !f.Weak {
			return m.To
		}
	}
	return ""
}
