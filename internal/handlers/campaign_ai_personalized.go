package handlers

import (
	"fmt"
	"html"
	"log"
	"strings"
	"sync"
	"time"

	"clanreach/internal/models"
	"clanreach/internal/services"
	"clanreach/internal/store"
)

const aiPersonalizedCampaignSubject = "千人千面（按收件人生成）"

type aiPersonalizedJob = store.AIPersonalizedJob

func normalizeEmailLength(v string) string {
	if v == models.EmailLengthStandard {
		return models.EmailLengthStandard
	}
	return models.EmailLengthConcise
}

func normalizeEmailStyle(v string) string {
	switch v {
	case models.EmailStyleWarm, models.EmailStyleConsultative:
		return v
	default:
		return models.EmailStyleProfessional
	}
}

func aiPersonalizedPlaceholderHTML(brief string) string {
	safe := html.EscapeString(strings.TrimSpace(brief))
	if len(safe) > 500 {
		safe = safe[:500] + "…"
	}
	return fmt.Sprintf(
		`<p>本活动为 AI 千人千面开发信：主题与正文均按收件人官网与活动卖点分别生成。</p><p><strong>活动说明摘要：</strong></p><p>%s</p>`,
		safe,
	)
}

func (h *Handler) validateAIPersonalizedSettings(rs *store.RuntimeSettings) error {
	if rs == nil {
		return fmt.Errorf("系统设置未准备好")
	}
	if strings.TrimSpace(rs.ProductContext) == "" {
		return fmt.Errorf("请先在「系统设置」中填写「产品介绍」")
	}
	if strings.TrimSpace(rs.SenderName) == "" {
		return fmt.Errorf("请先在「系统设置」中填写发信人姓名")
	}
	ds := h.deepseekFromSettings(rs)
	if ds.APIKey == "" {
		return fmt.Errorf("请先配置 AI 秘钥")
	}
	return nil
}

// startAIPersonalizedGeneration 先把生成参数存进数据库，再在后台生成。
// 服务中途重启时，ResumeAIPersonalizedJobs 会用存下的参数接着生成剩下的收件人。
func (h *Handler) startAIPersonalizedGeneration(job aiPersonalizedJob) {
	if err := h.store.SaveAIPersonalizedJob(job); err != nil {
		h.store.AddSystemLog("error", "ai_personalized", fmt.Sprintf("活动 #%d 保存生成参数失败，重启后无法自动继续: %v", job.CampaignID, err))
	}
	go h.processAIPersonalizedCampaign(job)
}

// ResumeAIPersonalizedJobs 在服务启动时调用，继续上次没生成完的千人千面活动。
func (h *Handler) ResumeAIPersonalizedJobs() {
	if n, err := h.store.FailOrphanedPendingGenerations(); err != nil {
		log.Printf("[ai_personalized] 整理遗留的生成任务失败: %v", err)
	} else if n > 0 {
		h.store.AddSystemLog("warning", "ai_personalized", fmt.Sprintf("有 %d 个收件人的 AI 内容在旧版本里没生成完，且没有保存生成参数，已标为生成失败", n))
	}
	jobs, err := h.store.ListUnfinishedAIPersonalizedJobs()
	if err != nil {
		log.Printf("[ai_personalized] 读取未完成的生成任务失败: %v", err)
		return
	}
	for _, job := range jobs {
		h.store.AddSystemLog("info", "ai_personalized", fmt.Sprintf("服务重启，继续为活动 #%d 生成千人千面内容", job.CampaignID))
		go h.processAIPersonalizedCampaign(job)
	}
}

func (h *Handler) processAIPersonalizedCampaign(job aiPersonalizedJob) {
	// 同一个活动同时只能有一个生成任务，否则会重复调用 AI、互相覆盖结果。
	if !h.aiJobs.acquire(job.CampaignID) {
		return
	}
	defer h.aiJobs.release(job.CampaignID)
	defer func() {
		if pending, _, _, _, err := h.store.CountRecipientGenStats(job.CampaignID); err == nil && pending == 0 {
			_ = h.store.DeleteAIPersonalizedJob(job.CampaignID)
		}
	}()

	h.store.AddSystemLog("info", "ai_personalized", fmt.Sprintf("开始为活动 #%d 生成千人千面主题与正文", job.CampaignID))

	recipients, err := h.store.ListRecipients(job.CampaignID)
	if err != nil {
		h.store.AddSystemLog("error", "ai_personalized", fmt.Sprintf("活动 #%d 加载收件人失败: %v", job.CampaignID, err))
		return
	}

	rs, err := h.resolveSettings()
	if err != nil {
		h.store.AddSystemLog("error", "ai_personalized", fmt.Sprintf("活动 #%d 加载设置失败: %v", job.CampaignID, err))
		return
	}
	ds := h.deepseekFromSettings(rs)

	brand := job.BrandProfile
	if strings.TrimSpace(brand) == "" {
		brand = rs.BrandProfile
	}
	product := job.ProductContext
	if strings.TrimSpace(product) == "" {
		product = rs.ProductContext
	}
	sender := job.SenderName
	if strings.TrimSpace(sender) == "" {
		sender = rs.SenderName
	}

	for i, r := range recipients {
		if r.GenStatus != "" && r.GenStatus != models.GenStatusPending {
			continue
		}

		website := strings.TrimSpace(r.Website)
		country := ""
		recipientName := strings.TrimSpace(r.Name)
		if cust, err := h.store.GetCustomerByEmailNormalized(r.Email); err == nil {
			if website == "" {
				website = strings.TrimSpace(cust.Website)
			}
			if recipientName == "" {
				recipientName = strings.TrimSpace(cust.ManagerName)
			}
			country = cust.Country
		}

		research := h.store.ResearchForEmail(r.Email)
		if website == "" && research == "" {
			_ = h.store.UpdateRecipientGeneratedContent(r.ID, "", "", models.GenStatusSkipped)
			h.store.AddSystemLog("warning", "ai_personalized", fmt.Sprintf("活动 #%d 收件人 %s 无官网，已跳过", job.CampaignID, r.Email))
			continue
		}

		h.store.AddSystemLog("info", "ai_personalized", fmt.Sprintf("活动 #%d 正在爬取 %s (%s)", job.CampaignID, r.Email, website))
		websiteText, err := "", error(nil)
		if website != "" {
			websiteText, err = services.ScrapeWebsiteText(website)
		}
		if err != nil && research != "" {
			// 官网打不开，但调研过：用调研结论写。
			h.store.AddSystemLog("info", "ai_personalized", fmt.Sprintf("活动 #%d %s 官网打不开，改用之前的调研结论写", job.CampaignID, r.Email))
			websiteText, err = "", nil
		}
		if err != nil {
			_ = h.store.UpdateRecipientGeneratedContent(r.ID, "", "", models.GenStatusFailed)
			h.store.AddSystemLog("error", "ai_personalized", fmt.Sprintf("活动 #%d 爬取 %s 失败: %v", job.CampaignID, website, err))
			continue
		}

		h.store.AddSystemLog("info", "ai_personalized", fmt.Sprintf("活动 #%d 正在为 %s 生成主题与正文…", job.CampaignID, r.Email))
		emailContent, err := ds.GeneratePersonalizedCampaignEmail(services.PersonalizedCampaignEmailOpts{
			WebsiteText:     websiteText,
			ProductContext:  product,
			BrandProfile:    brand,
			CampaignBrief:   job.CampaignBrief,
			SenderName:      sender,
			RecipientName:   recipientName,
			CustomerCountry: country,
			Length:          job.EmailLength,
			Style:           job.EmailStyle,
			Research:        research,
		})
		if err != nil {
			_ = h.store.UpdateRecipientGeneratedContent(r.ID, "", "", models.GenStatusFailed)
			h.store.AddSystemLog("error", "ai_personalized", fmt.Sprintf("活动 #%d 生成 %s 失败: %v", job.CampaignID, r.Email, err))
			continue
		}

		emailContent = strings.TrimSpace(emailContent)
		emailContent = strings.TrimPrefix(emailContent, "```html")
		emailContent = strings.TrimPrefix(emailContent, "```HTML")
		emailContent = strings.TrimPrefix(emailContent, "```")
		emailContent = strings.TrimSuffix(emailContent, "```")
		emailContent = strings.TrimSpace(emailContent)

		subject, body := services.ParseColdEmailSubjectBody(emailContent, "Introduction")
		firstName := services.FirstName(recipientName)
		body = services.ReplaceSenderPlaceholders(body, sender)
		body = services.NormalizeGreeting(body, firstName)
		subject = services.NormalizeGreeting(subject, firstName)
		body = services.WrapEmailHTML(body)

		if strings.TrimSpace(subject) == "" || strings.TrimSpace(body) == "" {
			_ = h.store.UpdateRecipientGeneratedContent(r.ID, "", "", models.GenStatusFailed)
			h.store.AddSystemLog("error", "ai_personalized", fmt.Sprintf("活动 #%d 生成 %s 结果不完整", job.CampaignID, r.Email))
			continue
		}

		if err := h.store.UpdateRecipientGeneratedContent(r.ID, subject, body, models.GenStatusReady); err != nil {
			h.store.AddSystemLog("error", "ai_personalized", fmt.Sprintf("活动 #%d 保存 %s 内容失败: %v", job.CampaignID, r.Email, err))
			continue
		}

		if i < len(recipients)-1 {
			time.Sleep(5 * time.Second)
		}
	}

	pending, ready, failed, skipped, _ := h.store.CountRecipientGenStats(job.CampaignID)
	h.store.AddSystemLog("info", "ai_personalized", fmt.Sprintf(
		"活动 #%d 千人千面生成完成：ready=%d pending=%d failed=%d skipped=%d",
		job.CampaignID, ready, pending, failed, skipped,
	))
}

func filterReadyPersonalizedRecipients(recipients []models.Recipient) []models.Recipient {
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

func (h *Handler) ensureAIPersonalizedReadyToSend(campaign *models.Campaign, recipients []models.Recipient) ([]models.Recipient, error) {
	if campaign.Source != models.CampaignSourceAIPersonalized {
		return recipients, nil
	}
	pending, err := h.store.CountRecipientsByGenStatus(campaign.ID, models.GenStatusPending)
	if err != nil {
		return nil, err
	}
	if pending > 0 {
		return nil, fmt.Errorf("仍有 %d 人内容生成中，请稍后再发送", pending)
	}
	ready := filterReadyPersonalizedRecipients(recipients)
	if len(ready) == 0 {
		return nil, fmt.Errorf("没有可发送的收件人（生成失败或已跳过）")
	}
	return ready, nil
}

// campaignLocks 记录正在处理的活动，保证同一活动同时只有一个后台任务。
type campaignLocks struct {
	mu sync.Mutex
	m  map[int64]bool
}

func (l *campaignLocks) acquire(id int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil {
		l.m = make(map[int64]bool)
	}
	if l.m[id] {
		return false
	}
	l.m[id] = true
	return true
}

func (l *campaignLocks) release(id int64) {
	l.mu.Lock()
	delete(l.m, id)
	l.mu.Unlock()
}
