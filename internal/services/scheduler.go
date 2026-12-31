package services

import (
	"errors"
	"fmt"
	"log"
	"time"

	"clanreach/internal/models"
)

// StoreInterface defines the methods needed by the follow-up scheduler.
type StoreInterface interface {
	GetActiveFollowups() ([]models.CampaignFollowup, error)
	GetEligibleRecipientsForFollowup(f models.CampaignFollowup) ([]models.Recipient, error)
	// ClaimFollowup 发送前占位，同时重新检查还该不该发给 to。返回 false 就不能发。
	ClaimFollowup(recipientID, followupID int64, to string) (bool, error)
	RecordFollowup(recipientID, followupID int64) error
	RecordFollowupFailure(recipientID, followupID int64, reason string) error
	// RecordFollowupUnknown 记下结果不明的一封，不会再自动发。
	RecordFollowupUnknown(recipientID, followupID int64, reason string) error
	MarkRecipientBounced(id int64, reason string) error
	AddSystemLog(level, source, message string) error
}

// Scheduler 每小时检查一次，给符合条件的收件人发跟进信。
type Scheduler struct {
	Store         StoreInterface
	Mailer        *Mailer
	DeepSeek      *DeepSeekClient
	CheckInterval time.Duration
	BaseURL       string
	// SendIntervalMs 是两封跟进信之间的间隔，会被放慢到 Microsoft 365 允许的速度。
	SendIntervalMs int
	// Resolve 非空时，按每一轮负责人现在的邮箱更新上面几项。返回错误的那一轮这次不发，以后再看。
	Resolve func(campaignID int64) (SendOptions, error)
	stopCh  chan struct{}
	held    map[int64]string // 发不了的轮次和原因
}

func NewScheduler(store StoreInterface, mailer *Mailer, ds *DeepSeekClient, baseURL string) *Scheduler {
	return &Scheduler{
		held:          map[int64]string{},
		Store:         store,
		Mailer:        mailer,
		DeepSeek:      ds,
		CheckInterval: 1 * time.Hour,
		stopCh:        make(chan struct{}),
		BaseURL:       baseURL,
	}
}

func (s *Scheduler) Start() {
	go s.run()
}

func (s *Scheduler) Stop() {
	close(s.stopCh)
}

func (s *Scheduler) run() {
	ticker := time.NewTicker(s.CheckInterval)
	defer ticker.Stop()

	s.processFollowups()

	for {
		select {
		case <-ticker.C:
			s.processFollowups()
		case <-s.stopCh:
			return
		}
	}
}

func (s *Scheduler) processFollowups() {
	followups, err := s.Store.GetActiveFollowups()
	if err != nil {
		log.Printf("[Followup] 读取跟进设置失败: %v", err)
		return
	}

	for _, f := range followups {
		recipients, err := s.Store.GetEligibleRecipientsForFollowup(f)
		if err != nil {
			log.Printf("[Followup] 读取跟进 %d 的收件人失败: %v", f.ID, err)
			continue
		}
		if len(recipients) == 0 {
			continue
		}
		if s.Resolve != nil {
			o, err := s.Resolve(f.CampaignID)
			if err != nil {
				if s.held[f.CampaignID] != err.Error() { // 同一个原因只记一次
					s.held[f.CampaignID] = err.Error()
					_ = s.Store.AddSystemLog("warning", "followup", fmt.Sprintf("活动 #%d 的跟进先不发：%v", f.CampaignID, err))
				}
				continue
			}
			delete(s.held, f.CampaignID)
			s.Mailer, s.BaseURL, s.SendIntervalMs = o.Mailer, o.BaseURL, o.IntervalMs
		}
		var sent, failed, bounced, unknown, deferred int
	send:
		for _, r := range recipients {
			if Hooks.MaySend != nil && Hooks.MaySend(f.CampaignID) != nil {
				break // 发到一半负责人被停用
			}
			switch s.sendOne(f, r) {
			case followupSent:
				sent++
			case followupBounced:
				bounced++
			case followupUnknown:
				unknown++
			case followupDeferred:
				deferred++
			case followupSkipped:
				continue
			case followupLimited:
				// 剩下的没有占位，也不算失败，下次检查还会取到。
				s.noteLimit(f)
				break send
			default:
				failed++
			}
		}
		if sent+failed+bounced+unknown+deferred > 0 {
			summary := fmt.Sprintf("活动 #%d 第 %d 封跟进信：发出 %d 封，失败 %d 封，退信 %d 封", f.CampaignID, f.Step, sent, failed, bounced)
			if unknown > 0 {
				summary += fmt.Sprintf("，无法确认是否已送达 %d 封", unknown)
			}
			if deferred > 0 {
				summary += fmt.Sprintf("，读写资料出错、这次没发 %d 封（下次检查时再试）", deferred)
			}
			_ = s.Store.AddSystemLog("info", "followup", summary)
		}
	}
}

type followupResult int

const (
	followupSent followupResult = iota
	followupFailed
	followupBounced
	followupSkipped
	followupUnknown  // 可能已送达，不再自动发
	followupDeferred // 读写资料出错，没发，下次再试
	followupLimited  // 今天到上限了，没发，明天接着发
)

// noteLimit 记下这封跟进今天到上限停下了，一天只写一次日志。
func (s *Scheduler) noteLimit(f models.CampaignFollowup) {
	l, ok := s.Store.(followupLimiter)
	if !ok {
		return
	}
	first, err := l.MarkFollowupHeld(f.ID, time.Now())
	if err != nil {
		log.Printf("[Followup] 记录到上限出错 followup=%d: %v", f.ID, err)
	} else if first {
		_ = s.Store.AddSystemLog("info", "followup", fmt.Sprintf("活动 #%d 第 %d 封跟进信：今天到每天的发信上限了，到期没发的明天自动接着发", f.CampaignID, f.Step))
	}
}

// plan 算出这封跟进发给谁。ok 为 false 时不发，原因在 result 里。
func (s *Scheduler) plan(f models.CampaignFollowup, r models.Recipient) (env Envelope, result followupResult, ok bool) {
	env, skip, err := PlanEnvelope(s.Store, r)
	if err != nil {
		log.Printf("[Followup] 计算收件人失败，这次不发 recipient=%d: %v", r.ID, err)
		return env, followupDeferred, false
	}
	if skip {
		_ = s.Store.RecordFollowupFailure(r.ID, f.ID, "这家店的联系人都退订或退信了")
		return env, followupFailed, false
	}
	// 同一家店这一轮有好几行时，跟进只由一行发（优先 TO 本人那一行），不让店里收到好几封。
	if sameStoreFollowupSkip(s.Store, r, env.To) {
		return env, followupSkipped, false
	}
	return env, followupSent, true
}

func (s *Scheduler) sendOne(f models.CampaignFollowup, r models.Recipient) followupResult {
	// 不用发的先跳过，不占发信间隔。
	if _, result, ok := s.plan(f, r); !ok {
		return result
	}
	if full, err := s.Mailer.limitReached(); err != nil {
		log.Printf("[Followup] 数不出今天发了几封，这次不发 followup=%d recipient=%d: %v", f.ID, r.ID, err)
		return followupDeferred
	} else if full {
		return followupLimited
	}
	waitTurn(s.Mailer, time.Duration(throttledInterval(s.SendIntervalMs))*time.Millisecond)
	// 名单是开始时取的，排队也要时间：轮到这一封时重新算发给谁，占位时再查一次回信、退订、退信。
	env, result, ok := s.plan(f, r)
	if !ok {
		return result
	}
	claimed, err := s.Store.ClaimFollowup(r.ID, f.ID, env.To)
	if err != nil {
		log.Printf("[Followup] 占位失败，这次不发 followup=%d recipient=%d: %v", f.ID, r.ID, err)
		return followupDeferred
	}
	if !claimed {
		return followupSkipped
	}
	// 称呼按实际的 TO 写。
	mr := AddressedAsTO(s.Store, r, env.To)
	subject := MergePlaceholders(f.Subject, mr.Name)
	body := MergePlaceholders(f.HTMLBody, mr.Name)

	body = PersonalizeForSend(body, mr)
	body = RewriteLinksForTracking(body, s.BaseURL, r.TrackingToken)
	body = InjectTrackingPixel(body, s.BaseURL, r.TrackingToken)
	// 跟进信接在第一封后面，留在同一个对话里。
	env.InReplyTo = r.MessageID
	env.UnsubscribeURL = unsubscribeURL(mr) // 按实际的 TO 生成
	res, err := s.Mailer.SendMail(env, subject, body)
	// 名额刚好用完，或者数不出来：信没有发，去掉占的位，不算一次失败。
	if limited := errors.Is(err, ErrDailyLimit); limited || IsQuotaError(err) {
		if l, ok := s.Store.(followupLimiter); ok {
			if e := l.ReleaseFollowupClaim(r.ID, f.ID); e != nil {
				log.Printf("[Followup] 去掉占的位失败 followup=%d recipient=%d: %v", f.ID, r.ID, e)
			}
		}
		if limited {
			return followupLimited
		}
		return followupDeferred
	}
	if err == nil || IsDeliveryUnknown(err) {
		RecordEnvelope(s.Store, r, env, res)
		recordSentMail(s.Store, r.ID, SentFollowup, env, res, err)
	}
	if err != nil {
		log.Printf("[Followup] 发送跟进 %d 给 %s 失败: %v", f.ID, r.Email, err)
		if IsDeliveryUnknown(err) {
			if e := s.Store.RecordFollowupUnknown(r.ID, f.ID, err.Error()); e != nil {
				log.Printf("[Followup] 记录跟进 %d 给 %s 出错: %v", f.ID, r.Email, e)
			}
			_ = s.Store.AddSystemLog("error", "followup", fmt.Sprintf("活动 #%d 第 %d 封跟进信发给 %s：%v。系统不会自动重发。Message-ID %s", f.CampaignID, f.Step, env.To, err, res.MessageID))
			return followupUnknown
		}
		_ = s.Store.RecordFollowupFailure(r.ID, f.ID, err.Error())
		if IsRecipientRejected(err) {
			_ = s.Store.MarkRecipientBounced(r.ID, err.Error())
			_ = s.Store.AddSystemLog("warning", "followup", fmt.Sprintf("%s 的地址被对方服务器拒收，已记为退信，不再跟进", env.To))
			return followupBounced
		}
		_ = s.Store.AddSystemLog("error", "followup", fmt.Sprintf("活动 #%d 第 %d 封跟进信发给 %s 失败: %v", f.CampaignID, f.Step, env.To, err))
		return followupFailed
	}
	// 记不上也不会重发：占的位还在，重启时会整理成「无法确认」。
	if err := s.Store.RecordFollowup(r.ID, f.ID); err != nil {
		log.Printf("[Followup] 记录跟进 %d 给 %s 出错: %v", f.ID, r.Email, err)
	}
	log.Printf("[Followup] 已发跟进 %d (第 %d 封) 给 %s", f.ID, f.Step, env.To)
	return followupSent
}
