package services

import (
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"clanreach/internal/models"
)

type CampaignSchedulerStore interface {
	GetDueScheduledCampaigns() ([]models.Campaign, error)
	GetPendingRecipients(campaignID int64) ([]models.Recipient, error)
	ClaimScheduledCampaign(id int64) (bool, error)
	GetDueSTORecipients(limit int) ([]RecipientWithCampaignRow, error)
	MarkCampaignSendingIfNeeded(campaignID int64) error
	CountRecipientsByGenStatus(campaignID int64, genStatus string) (int, error)
	CampaignSendStore
}

// RecipientWithCampaignRow mirrors store.RecipientWithCampaign for the scheduler interface.
type RecipientWithCampaignRow struct {
	Recipient models.Recipient
	Subject   string
	HTMLBody  string
}

// Microsoft 365 的 SMTP AUTH 提交上限是 30 封/分钟，所有发送都按此节流。
// 是变量只为了让测试可以调小，正式运行不要修改。
var MinSendIntervalMs = 2000

// SendOptions 是发一批信要用的设置。
type SendOptions struct {
	Mailer     *Mailer
	BaseURL    string
	IntervalMs int
}

type CampaignScheduler struct {
	Store CampaignSchedulerStore
	// Resolve 每批发送前取这一轮负责人现在的邮箱、公网地址和间隔。返回错误时这一轮先不发，留在排期里。
	Resolve       func(campaignID int64) (SendOptions, error)
	CheckInterval time.Duration
	stopCh        chan struct{}

	mu       sync.Mutex
	inFlight map[int64]bool
	held     map[int64]string // 发不了的轮次和原因，同一个原因只记一次日志
}

func NewCampaignScheduler(store CampaignSchedulerStore, resolve func(campaignID int64) (SendOptions, error)) *CampaignScheduler {
	return &CampaignScheduler{
		Store:         store,
		Resolve:       resolve,
		CheckInterval: 1 * time.Minute,
		stopCh:        make(chan struct{}),
		inFlight:      make(map[int64]bool),
	}
}

// acquire 保证同一活动同时只有一批在发送，否则下一次 tick 会重新取到还没标记为已发送的收件人，造成重复投递。
func (cs *CampaignScheduler) acquire(campaignID int64) bool {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.inFlight == nil {
		cs.inFlight = make(map[int64]bool)
	}
	if cs.inFlight[campaignID] {
		return false
	}
	cs.inFlight[campaignID] = true
	return true
}

func (cs *CampaignScheduler) release(campaignID int64) {
	cs.mu.Lock()
	delete(cs.inFlight, campaignID)
	cs.mu.Unlock()
}

// options 取这一轮的发信设置；发不了时记一次日志。
func (cs *CampaignScheduler) options(campaignID int64) (SendOptions, bool) {
	o, err := cs.Resolve(campaignID)
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if err == nil {
		delete(cs.held, campaignID)
		return o, true
	}
	if cs.held == nil {
		cs.held = map[int64]string{}
	}
	if cs.held[campaignID] != err.Error() {
		cs.held[campaignID] = err.Error()
		_ = cs.Store.AddSystemLog("warning", "campaign_send", fmt.Sprintf("活动 #%d 到时间了但先不发：%v", campaignID, err))
	}
	return o, false
}

// sendBatch 在独立 goroutine 中发送一批，并在结束后释放活动占用。
func (cs *CampaignScheduler) sendBatch(opts SendOptions, campaignID int64, subject, htmlBody string, recipients []models.Recipient) {
	go func() {
		defer cs.release(campaignID)
		SendCampaignBatch(cs.Store, opts.Mailer, opts.BaseURL, throttledInterval(opts.IntervalMs), campaignID, subject, htmlBody, recipients)
	}()
}

func filterReadyPersonalizedBodies(recipients []models.Recipient) []models.Recipient {
	var out []models.Recipient
	for _, r := range recipients {
		if r.GenStatus == models.GenStatusReady &&
			strings.TrimSpace(r.Subject) != "" &&
			strings.TrimSpace(r.HTMLBody) != "" {
			out = append(out, r)
		}
	}
	return out
}

func (cs *CampaignScheduler) Start() {
	go cs.run()
}

func (cs *CampaignScheduler) Stop() {
	close(cs.stopCh)
}

func (cs *CampaignScheduler) run() {
	ticker := time.NewTicker(cs.CheckInterval)
	defer ticker.Stop()

	cs.processDueCampaigns()
	cs.processDueSTORecipients()

	for {
		select {
		case <-ticker.C:
			cs.processDueCampaigns()
			cs.processDueSTORecipients()
		case <-cs.stopCh:
			return
		}
	}
}

func (cs *CampaignScheduler) processDueCampaigns() {
	campaigns, err := cs.Store.GetDueScheduledCampaigns()
	if err != nil {
		log.Printf("[CampaignScheduler] Error fetching due campaigns: %v", err)
		return
	}

	for _, campaign := range campaigns {
		if campaign.Source == models.CampaignSourceAIPersonalized {
			pendingGen, err := cs.Store.CountRecipientsByGenStatus(campaign.ID, models.GenStatusPending)
			if err != nil {
				log.Printf("[CampaignScheduler] Error checking gen status for campaign %d: %v", campaign.ID, err)
				continue
			}
			if pendingGen > 0 {
				log.Printf("[CampaignScheduler] Campaign %d still generating %d personalized bodies, defer send", campaign.ID, pendingGen)
				continue
			}
		}

		if !cs.acquire(campaign.ID) {
			continue
		}

		opts, ok := cs.options(campaign.ID)
		if !ok {
			cs.release(campaign.ID)
			continue
		}

		claimed, err := cs.Store.ClaimScheduledCampaign(campaign.ID)
		if err != nil {
			log.Printf("[CampaignScheduler] Error claiming campaign %d: %v", campaign.ID, err)
			cs.release(campaign.ID)
			continue
		}
		if !claimed {
			cs.release(campaign.ID)
			continue
		}

		recipients, err := cs.Store.GetPendingRecipients(campaign.ID)
		if err != nil {
			log.Printf("[CampaignScheduler] Error fetching recipients for campaign %d: %v", campaign.ID, err)
			_ = cs.Store.SettleCampaignAfterBatch(campaign.ID) // 已经标成发送中了，不能停在那里
			cs.release(campaign.ID)
			continue
		}
		if campaign.Source == models.CampaignSourceAIPersonalized {
			recipients = filterReadyPersonalizedBodies(recipients)
		}
		if len(recipients) == 0 {
			log.Printf("[CampaignScheduler] Campaign %d has no pending recipients", campaign.ID)
			_ = cs.Store.SettleCampaignAfterBatch(campaign.ID)
			cs.release(campaign.ID)
			continue
		}

		log.Printf("[CampaignScheduler] Sending scheduled campaign %d (%d recipients)", campaign.ID, len(recipients))
		cs.sendBatch(opts, campaign.ID, campaign.Subject, campaign.HTMLBody, recipients)
	}
}

func throttledInterval(intervalMs int) int {
	if intervalMs < MinSendIntervalMs {
		return MinSendIntervalMs
	}
	return intervalMs
}

func (cs *CampaignScheduler) processDueSTORecipients() {
	due, err := cs.Store.GetDueSTORecipients(50)
	if err != nil {
		log.Printf("[CampaignScheduler] Error fetching STO recipients: %v", err)
		return
	}
	if len(due) == 0 {
		return
	}

	type batch struct {
		campaignID int64
		subject    string
		htmlBody   string
		recipients []models.Recipient
	}
	batches := make(map[int64]*batch)
	order := make([]int64, 0)
	skipped := make(map[int64]bool)
	for _, item := range due {
		if item.Recipient.GenStatus == models.GenStatusPending ||
			item.Recipient.GenStatus == models.GenStatusFailed ||
			item.Recipient.GenStatus == models.GenStatusSkipped {
			continue
		}
		campaignID := item.Recipient.CampaignID
		if skipped[campaignID] {
			continue
		}
		if batches[campaignID] == nil && !cs.acquire(campaignID) {
			// 上一批还在发，跳过本轮，避免同一收件人被重复投递。
			skipped[campaignID] = true
			continue
		}
		if batches[campaignID] == nil {
			order = append(order, campaignID)
			batches[campaignID] = &batch{
				campaignID: campaignID,
				subject:    item.Subject,
				htmlBody:   item.HTMLBody,
			}
		}
		b := batches[campaignID]
		b.recipients = append(b.recipients, item.Recipient)
	}

	for _, campaignID := range order {
		b := batches[campaignID]
		opts, ok := cs.options(campaignID)
		if !ok {
			cs.release(campaignID)
			continue
		}
		_ = cs.Store.MarkCampaignSendingIfNeeded(campaignID)
		log.Printf("[CampaignScheduler] STO send campaign %d (%d recipients)", campaignID, len(b.recipients))
		cs.sendBatch(opts, campaignID, b.subject, b.htmlBody, b.recipients)
	}
}
