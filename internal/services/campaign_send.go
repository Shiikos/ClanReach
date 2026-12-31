package services

import (
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"clanreach/internal/models"
)

type CampaignSendStore interface {
	ClaimRecipientForSend(id int64) (bool, error)
	MarkRecipientSent(id int64) error
	MarkRecipientFailed(id int64, reason string) error
	MarkRecipientBounced(id int64, reason string) error
	SettleCampaignAfterBatch(campaignID int64) error
	UpdateCustomerScore(email string, delta int) error
	AddSystemLog(level, source, message string) error
}

func SendCampaignBatch(store CampaignSendStore, mailer *Mailer, baseURL string, sendIntervalMs int, campaignID int64, subject, htmlBody string, recipients []models.Recipient) {
	// 手动发送和定时发送用同一个节流：Microsoft 365 每分钟最多提交 30 封，发太快会被临时封禁发信。
	interval := time.Duration(throttledInterval(sendIntervalMs)) * time.Millisecond

	// 不管这一批怎么结束，都要整理活动状态，否则活动会一直停在「发送中」。
	defer func() {
		if err := store.SettleCampaignAfterBatch(campaignID); err != nil {
			log.Printf("[send] 更新活动 %d 状态失败: %v", campaignID, err)
		}
	}()

	files, fileErr := campaignAttachments(store, campaignID)
	if fileErr != nil && !isAttachmentError(fileErr) {
		// 不知道有没有附件，这一批都不发，收件人还在待发送。
		log.Printf("[send] 读取附件失败，这次不发 campaign=%d: %v", campaignID, fileErr)
		_ = store.AddSystemLog("error", "campaign_send", fmt.Sprintf("活动 #%d 读不出附件，这次一封都没发，可以稍后再发：%v", campaignID, fileErr))
		return
	}

	if fileErr != nil {
		_ = store.AddSystemLog("error", "campaign_send", fmt.Sprintf("活动 #%d：%v", campaignID, fileErr))
	}

	var sentCount, failCount, unknownCount, copyFailCount, skipCount, deferCount int
	limitAt := time.Time{} // 到每天上限的时间
	for _, r := range recipients {
		// 发到一半负责人被停用：剩下的留着不发。
		if Hooks.MaySend != nil {
			if err := Hooks.MaySend(campaignID); err != nil {
				_ = store.AddSystemLog("warning", "campaign_send", fmt.Sprintf("活动 #%d 停在这里，剩下的没发：%v", campaignID, err))
				break
			}
		}
		// 今天发满了就停在这里，剩下的人还没占位，留在待发送。
		now := time.Now()
		if full, err := mailer.limitReached(); err != nil {
			log.Printf("[send] 数不出今天发了几封，这次不发 campaign=%d recipient=%d: %v", campaignID, r.ID, err)
			deferCount++
			continue
		} else if full {
			limitAt = now
			break
		}
		// 先算出这家店实际发给谁：这一行可能是抄送人，信要改投给店里的 TO。
		// 读不出来就不能发（可能发给已退订的人）。这时还没占位，收件人留在待发送，以后可以再发。
		env, skip, err := PlanEnvelope(store, r)
		if err != nil {
			log.Printf("[send] 计算收件人失败，这次不发 campaign=%d recipient=%d: %v", campaignID, r.ID, err)
			deferCount++
			continue
		}
		// 先占位再发送：同一个收件人同时出现在两批里时，只有占位成功的那一批会真正投递。
		claimed, err := store.ClaimRecipientForSend(r.ID)
		if err != nil {
			log.Printf("[send] 占用收件人失败 campaign=%d recipient=%d: %v", campaignID, r.ID, err)
			skipCount++
			continue
		}
		if !claimed {
			skipCount++
			continue
		}
		if skip {
			_ = store.MarkRecipientFailed(r.ID, "这家店的联系人都退订或退信了，不再发")
			skipCount++
			continue
		}
		// 附件丢了：宁可不发，也不能少带附件发出去。
		if fileErr != nil {
			if err := store.MarkRecipientFailed(r.ID, fileErr.Error()); err != nil {
				log.Printf("[send] 记录失败状态出错 recipient=%d: %v", r.ID, err)
			}
			failCount++
			continue
		}
		env.Attachments = files
		// 同一家店这一轮已经有一封信（或 TO 本人那一行还在等着发），这一行就不再单独发。
		if owner := sameStoreFirstMailOwner(store, r, env.To); owner != 0 {
			markSkipped(store, r.ID, fmt.Sprintf("和 %s 是同一家店，这家店的信发给 TO（%s），这一行不单独发", r.Email, env.To))
			skipCount++
			continue
		}
		// 称呼、个性化都按实际的 TO 来写（{名字} 只用 TO 的名字）。
		mr := AddressedAsTO(store, r, env.To)
		subj := strings.TrimSpace(mr.Subject)
		if subj == "" {
			subj = subject
		}
		subj = MergePlaceholders(subj, mr.Name)
		subj = MergeFields(subj, RecipientProfile{Name: mr.Name}, "")
		body := strings.TrimSpace(mr.HTMLBody)
		if body == "" {
			body = htmlBody
		}
		body = MergePlaceholders(body, mr.Name)
		body = PersonalizeForSend(body, mr)
		sentCopy := body
		body = RewriteLinksForTracking(body, baseURL, r.TrackingToken)
		body = InjectTrackingPixel(body, baseURL, r.TrackingToken)
		env.UnsubscribeURL = unsubscribeURL(mr) // 按实际的 TO 生成
		waitTurn(mailer, interval)
		now = time.Now()
		res, err := mailer.SendMail(env, subj, body)
		// 别的轮次刚好用完了名额，或者数不出来：信没有发，把人放回去。
		if errors.Is(err, ErrDailyLimit) {
			unclaim(store, r.ID)
			limitAt = now
			break
		}
		if IsQuotaError(err) {
			unclaim(store, r.ID)
			deferCount++
			continue
		}
		RecordEnvelope(store, r, env, res)
		recordSentMail(store, r.ID, SentFirst, env, res, err)
		if err != nil {
			log.Printf("[send] 失败 campaign=%d recipient=%d email=%s: %v", campaignID, r.ID, r.Email, err)
			mark := store.MarkRecipientFailed
			if IsDeliveryUnknown(err) {
				unknownCount++
				_ = store.AddSystemLog("error", "campaign_send", fmt.Sprintf("活动 #%d 发给 %s：%v。Message-ID %s", campaignID, r.Email, err, res.MessageID))
			} else {
				_ = store.AddSystemLog("error", "campaign_send", fmt.Sprintf("活动 #%d 发送 %s 失败: %v", campaignID, r.Email, err))
			}
			if IsRecipientRejected(err) {
				mark = store.MarkRecipientBounced
			}
			if markErr := mark(r.ID, err.Error()); markErr != nil {
				log.Printf("[send] 记录失败状态出错 recipient=%d: %v", r.ID, markErr)
			}
			failCount++
			continue
		}
		if err := store.MarkRecipientSent(r.ID); err != nil {
			log.Printf("[send] 标记已发送出错 recipient=%d: %v", r.ID, err)
		}
		// 存下实际发出的信，在「收件人」里点「看这封信」看到的就是对方收到的样子。
		if sc, ok := store.(interface {
			SetRecipientSentCopy(int64, string, string) error
		}); ok {
			_ = sc.SetRecipientSentCopy(r.ID, subj, sentCopy)
		}
		// 记下 Message-ID，以后在系统里回复客户时能接上同一个对话。
		if ms, ok := store.(interface {
			SetRecipientMessageID(int64, string) error
		}); ok && res.MessageID != "" {
			_ = ms.SetRecipientMessageID(r.ID, res.MessageID)
		}
		_ = store.UpdateCustomerScore(r.Email, -1)
		sentCount++
		_ = store.AddSystemLog("info", "campaign_send", fmt.Sprintf("活动 #%d 已发送 %s，Message-ID %s", campaignID, r.Email, res.MessageID))
		if res.SentErr != nil {
			copyFailCount++
			// 已发送副本失败通常是 IMAP 配置问题，整批只提示一次即可。
			if copyFailCount == 1 {
				_ = store.AddSystemLog("warning", "campaign_send", fmt.Sprintf("活动 #%d 发送 %s 成功，但保存到「已发送」失败: %v", campaignID, r.Email, res.SentErr))
			}
		}
		log.Printf("[send] 已发 campaign=%d email=%s pixel=%s", campaignID, r.Email, TrackingPixelURL(baseURL, r.TrackingToken))
	}

	limitNote := ""
	if h, ok := store.(limitHolder); ok && !limitAt.IsZero() {
		resume, left, err := h.HoldForDailyLimit(campaignID, limitAt)
		if err != nil {
			log.Printf("[send] 到上限后没能排到明天 campaign=%d: %v", campaignID, err)
			limitNote = "。今天到每天的发信上限了，但没能自动排到明天，请明天到这一轮再点一次发送"
		} else if left > 0 {
			limitNote = fmt.Sprintf("。今天到每天的发信上限了，还剩 %d 位，%s起自动接着发", left, resume.In(ScheduleLocation()).Format(" 1 月 2 日 15:04 "))
		}
	}

	log.Printf("[send] 完成 campaign=%d 成功=%d 失败=%d 跳过=%d base_url=%s", campaignID, sentCount, failCount, skipCount, baseURL)
	summary := fmt.Sprintf("活动 #%d 本批发送完成：成功 %d 封，失败 %d 封", campaignID, sentCount, failCount)
	if copyFailCount > 0 {
		summary += fmt.Sprintf("，其中 %d 封未能保存到「已发送」", copyFailCount)
	}
	if failCount > 0 {
		summary += "。失败的收件人可以在活动页点「重试失败的收件人」再发一次"
	}
	if unknownCount > 0 {
		summary += fmt.Sprintf("。失败的里面有 %d 封无法确认是否已送达，请先确认对方没有收到，再重试", unknownCount)
	}
	if deferCount > 0 {
		summary += fmt.Sprintf("。有 %d 封因为读不出资料，这次没发，还在待发送里，可以稍后再发", deferCount)
	}
	summary += limitNote
	_ = store.AddSystemLog("info", "campaign_send", summary)
}

// mailPlanner 由 store 实现：按店里的 TO / 抄送算出这一封实际发给谁。
type mailPlanner interface {
	MailPlan(email string) (string, []string, error)
}

type envelopeRecorder interface {
	SetRecipientEnvelope(recipientID int64, to string, cc []string) error
}

type contactRemover interface {
	AddDoNotContact(email, reason string) error
}

// PlanEnvelope 算出这一行收件人的 TO 和抄送。skip 为 true 表示这家店已经没人能发。
// 返回错误时不知道该发给谁，这次不能发。
func PlanEnvelope(store interface{}, r models.Recipient) (env Envelope, skip bool, err error) {
	env = Envelope{To: r.Email}
	p, ok := store.(mailPlanner)
	if !ok {
		return env, false, nil
	}
	to, cc, err := p.MailPlan(r.Email)
	if err != nil {
		return env, false, err
	}
	if to == "" {
		return env, true, nil
	}
	// 寄到这个地址的信后来退回来过，就不再发；读不出来时也不能发。
	if b, ok := store.(interface {
		IsBouncedAddress(email string) (bool, error)
	}); ok {
		if bounced, err := b.IsBouncedAddress(to); err != nil || bounced {
			return env, bounced, err
		}
	}
	env.To, env.CC = to, cc
	return env, false, nil
}

type sameStoreOwners interface {
	SameStoreFirstMailOwner(campaignID, recipientID int64, recipientEmail, to string) (int64, error)
	SameStoreFollowupOwner(campaignID, recipientID int64, to string) int64
}

func sameStoreFirstMailOwner(store interface{}, r models.Recipient, to string) int64 {
	s, ok := store.(sameStoreOwners)
	if !ok || r.CampaignID == 0 || strings.TrimSpace(to) == "" {
		return 0
	}
	id, _ := s.SameStoreFirstMailOwner(r.CampaignID, r.ID, r.Email, to)
	return id
}

// sameStoreFollowupSkip 为 true 表示这家店的跟进由同一轮里的另一行负责，这一行不发。
func sameStoreFollowupSkip(store interface{}, r models.Recipient, to string) bool {
	s, ok := store.(sameStoreOwners)
	if !ok || r.CampaignID == 0 || strings.TrimSpace(to) == "" {
		return false
	}
	return s.SameStoreFollowupOwner(r.CampaignID, r.ID, to) != r.ID
}

func markSkipped(store interface{}, id int64, reason string) {
	if s, ok := store.(interface {
		MarkRecipientSkipped(int64, string) error
	}); ok {
		_ = s.MarkRecipientSkipped(id, reason)
		return
	}
	if s, ok := store.(interface {
		MarkRecipientFailed(int64, string) error
	}); ok {
		_ = s.MarkRecipientFailed(id, reason)
	}
}

// AddressedAsTO 返回按实际 TO 来写信用的收件人资料。
// 这一行本身就是 TO 时原样返回；是抄送人时换成 TO 的邮箱和名字（TO 没名字就空着，信里写 "Hi there,"），
// 已经为这一行写好的主题、正文里的称呼也改成 TO 的。追踪用的 token 不变。
func AddressedAsTO(store interface{}, r models.Recipient, to string) models.Recipient {
	to = strings.TrimSpace(to)
	if to == "" || strings.EqualFold(to, strings.TrimSpace(r.Email)) {
		return r
	}
	mr := r
	mr.Email = to
	mr.Name = ""
	if n, ok := store.(interface{ ContactNameForEmail(string) string }); ok {
		mr.Name = n.ContactNameForEmail(to)
	}
	// 同一个人只是换了邮箱：客户库里没名字时，沿用名单里他的名字。
	if sc, ok := store.(interface{ SameContact(a, b string) bool }); ok && mr.Name == "" && sc.SameContact(r.Email, to) {
		mr.Name = r.Name
	}
	first := FirstName(mr.Name)
	if first == "" {
		first = "there"
	}
	mr.Subject = rewriteGreeting(mr.Subject, first)
	mr.HTMLBody = rewriteGreeting(mr.HTMLBody, first)
	return mr
}

// RecordEnvelope 记下实际的 TO 和抄送；抄送里被拒收的地址记为退信，以后不再抄送。
func RecordEnvelope(store interface{}, r models.Recipient, env Envelope, res SendResult) {
	if rec, ok := store.(envelopeRecorder); ok && (len(env.CC) > 0 || !strings.EqualFold(env.To, r.Email)) {
		cc := res.CC
		if cc == nil {
			cc = env.CC
		}
		_ = rec.SetRecipientEnvelope(r.ID, env.To, cc)
	}
	if rm, ok := store.(contactRemover); ok {
		for _, a := range res.RejectedCC {
			_ = rm.AddDoNotContact(a, "抄送时对方服务器拒收这个地址")
		}
	}
}
