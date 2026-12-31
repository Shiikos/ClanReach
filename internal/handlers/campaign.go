package handlers

import (
	"clanreach/internal/attach"
	"clanreach/internal/auth"
	"clanreach/internal/brand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"clanreach/internal/models"
	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

// navUnreadReplies 给侧边栏显示未读回信数；New() 里接到数据库。
var navUnreadStore atomic.Pointer[store.Store]

func navUnreadReplies(me *auth.User) int {
	st := navUnreadStore.Load()
	if st == nil || me == nil {
		return 0
	}
	n, _ := st.As(me.ID).CountUnreadInboundReplies()
	return n
}

func InitTemplates() (*template.Template, error) {
	funcMap := template.FuncMap{
		"navUnreadReplies": navUnreadReplies,
		"navDueReminders":  navDueReminders,
		"nav":              func(active string, data gin.H) navData { me, _ := data["Me"].(*auth.User); return navData{active, me} },
		"trialOn":          services.MailRedirected,
		"asset":            assetURL,
		"replyLabel":       services.ReplyCategoryLabel,
		"attachMax":        func() int64 { return attach.MaxFile },
		"attachTotal":      func() int64 { return attach.MaxTotal },
		"fileSize":         attach.MB,
		"replyBadge": func(c string) string {
			switch c {
			case services.ReplyInterested, services.ReplyPricing:
				return "badge-success"
			case services.ReplyLater:
				return "badge-info"
			case services.ReplyNotInterested, services.ReplyUnsubscribe:
				return "badge-danger"
			}
			return "badge-muted"
		},
		"followupBodyForEdit": followupBodyForEdit,
		"add":                 func(a, b int) int { return a + b },
		"list":                func(v ...string) []string { return v },
		"shortTime":           shortTimeAny,
		"relTime":             relTimeAny,
		"snippet":             snippet,
		"monthDayCN": func(v interface{}) string {
			if t, ok := timeOf(v); ok {
				return monthDayCN(t)
			}
			return ""
		},
		"fmtTime": func(t *time.Time) string {
			if t == nil || t.IsZero() {
				return "-"
			}
			loc := services.ScheduleLocation()
			return t.In(loc).Format("2006-01-02 15:04:05")
		},
		"monthDay": func(t time.Time) string { return fmt.Sprintf("%d月%d日", int(t.Month()), t.Day()) },
		"fmtTimeShort": func(t time.Time) string {
			if t.IsZero() {
				return "-"
			}
			loc := services.ScheduleLocation()
			return t.In(loc).Format("2006-01-02 15:04")
		},
		"formatSTOHour": func(h int) string {
			if h < 0 || h > 23 {
				h = services.STODefaultHour()
			}
			return fmt.Sprintf("%02d:00", h)
		},
		"appName":        func() string { return brand.Name },
		"tzLabel":        services.ScheduleZoneLabel,
		"stoDefaultHour": func() string { return fmt.Sprintf("%02d:00", services.STODefaultHour()) },
		"readRate":       store.ReadRate,
		"statusLabel": func(s string) string {
			switch s {
			case "draft":
				return "草稿"
			case "scheduled":
				return "已排期"
			case "sending":
				return "发送中"
			case "sent":
				return "已发送"
			case "pending":
				return "待发送"
			case "read":
				return "已读"
			case "skipped":
				return "已跳过"
			case "failed":
				return "发送失败"
			case "replied":
				return "已回复"
			case "bounced":
				return "地址无效"
			case "ab_hold":
				return "等 A/B 结果"
			case "ab_testing":
				return "A/B 测试中"
			default:
				return s
			}
		},
		"statusClass": func(s string) string {
			switch s {
			case "read":
				return "badge-success"
			case "sent":
				return "badge-info"
			case "scheduled", "ab_testing":
				return "badge-warning"
			case "pending", "ab_hold":
				return "badge-muted"
			case "sending":
				return "badge-warning"
			case "failed", "bounced":
				return "badge-danger"
			case "replied":
				return "badge-success"
			default:
				return "badge-muted"
			}
		},
		"genStatusLabel": func(s string) string {
			switch s {
			case models.GenStatusPending:
				return "生成中"
			case models.GenStatusReady:
				return "已完成"
			case models.GenStatusFailed:
				return "失败"
			case models.GenStatusSkipped:
				return "跳过"
			default:
				return "-"
			}
		},
		"genStatusClass": func(s string) string {
			switch s {
			case models.GenStatusReady:
				return "badge-success"
			case models.GenStatusPending:
				return "badge-warning"
			case models.GenStatusFailed:
				return "badge-warning"
			case models.GenStatusSkipped:
				return "badge-muted"
			default:
				return "badge-muted"
			}
		},
		"jsString": func(v interface{}) template.JS {
			s, _ := v.(string)
			b, _ := json.Marshal(s)
			return template.JS(b)
		},
		"formatURL": func(u string) template.URL {
			if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
				return template.URL("http://" + u)
			}
			return template.URL(u)
		},
		"whatsappURL": func(phone, country string) template.URL {
			return template.URL(services.WhatsAppURL(phone, country))
		},
		"urlquery": url.QueryEscape,
		"trackingURL": func(baseURL, token string) string {
			return services.TrackingPixelURL(baseURL, token)
		},
		"trackingSnippet": func(baseURL, token string) string {
			return services.TrackingPixelHTML(baseURL, token)
		},
	}

	return template.New("").Funcs(funcMap).ParseGlob("web/templates/*.html")
}

func (h *Handler) NewCampaignForm(c *gin.Context) {
	accountIDs := parseAccountIDsParam(c.Query("account_ids"))
	var recipients []models.Customer
	var noEmail []string
	if len(accountIDs) > 0 {
		customers, err := h.store.ListCustomersByAccountIDs(accountIDs)
		if err != nil {
			c.String(http.StatusInternalServerError, "加载客户失败: %v", err)
			return
		}
		recipients = h.groupByStore(customers)
		noEmail = h.storesWithoutEmail(accountIDs, customers)
	}
	dealerSet, _ := h.store.DealerEmailSet()
	if dealerSet == nil {
		dealerSet = map[string]bool{}
	}

	data := gin.H{
		"DealerSet":     dealerSet,
		"Title":         "开始新一轮",
		"HTMLBody":      "",
		"AccountIDs":    c.Query("account_ids"),
		"Recipients":    recipients,
		"FromCustomers": len(recipients) > 0,
		"NoEmail":       noEmail,
	}
	// 「复制成新一轮」：带上原来那一轮的由头、主题和正文。
	if from, err := strconv.ParseInt(c.Query("from"), 10, 64); err == nil && from > 0 {
		if src, err := h.store.GetCampaign(from); err == nil {
			data["Name"] = src.Name + "（第二轮）"
			if src.Source != models.CampaignSourceAIPersonalized {
				data["Subject"] = src.Subject
				data["HTMLBody"] = services.ExtractBodyHTML(src.HTMLBody)
			}
			if p, a, err := h.store.GetCampaignPurpose(from); err == nil {
				data["Purpose"], data["Audience"] = p, a
			}
			data["CopiedFrom"] = src.Name
			data["Attachments"], _ = h.store.ListCampaignAttachments(from)
		}
	}
	h.page(c, http.StatusOK, "new_campaign.html", h.withWizardExtras(c, data))
}

func (h *Handler) loadCampaignContacts(c *gin.Context) ([]models.Customer, string, error) {
	accountIDsRaw := c.PostForm("account_ids")
	accountIDs := parseAccountIDsParam(accountIDsRaw)

	if len(accountIDs) > 0 {
		customers, err := h.store.ListCustomersByAccountIDs(accountIDs)
		if err != nil {
			return nil, accountIDsRaw, err
		}
		contacts := applyGroupEdits(h.groupByStore(customers), c.PostForm("groups"))
		if len(contacts) == 0 {
			return nil, accountIDsRaw, fmt.Errorf("所选客户中没有有效邮箱，请重新选择")
		}
		return contacts, accountIDsRaw, nil
	}

	rows, _, err := readImportTable(c)
	if err != nil {
		return nil, "", fmt.Errorf("请上传 Excel / CSV 名单、粘贴邮箱，或从客户页选择客户")
	}
	li, err := h.buildListImport(rows, importOptions(c))
	if err != nil {
		return nil, "", err
	}
	if len(li.Contacts) == 0 {
		return nil, "", fmt.Errorf("名单整理后没有可以发的地址（退订过、退过信或格式不对的都跳过了）")
	}
	return applyGroupEdits(li.Contacts, c.PostForm("groups")), "", nil
}

func (h *Handler) resolveCampaignSchedule(c *gin.Context) (store.CampaignScheduleOpts, error) {
	sendMode := c.PostForm("send_mode")
	switch sendMode {
	case "now":
		// 先按草稿建好、加完收件人，最后再排到现在，避免调度器在收件人没加完时就开始发。
		return store.CampaignScheduleOpts{Status: "draft", ScheduleMode: models.ScheduleModeUniform, SendNow: true}, nil
	case "sto":
		stoStart, err := services.ParseScheduledAt(c.PostForm("sto_start_at"))
		if err != nil {
			return store.CampaignScheduleOpts{}, err
		}
		if err := services.ValidateFutureSchedule(stoStart); err != nil {
			return store.CampaignScheduleOpts{}, err
		}
		return store.CampaignScheduleOpts{
			Status:       "scheduled",
			ScheduleMode: models.ScheduleModeSTO,
			StoStartAt:   stoStart,
			ScheduledAt:  stoStart,
		}, nil
	case "schedule":
		scheduledAt, err := services.ParseScheduledAt(c.PostForm("scheduled_at"))
		if err != nil {
			return store.CampaignScheduleOpts{}, err
		}
		if err := services.ValidateFutureSchedule(scheduledAt); err != nil {
			return store.CampaignScheduleOpts{}, err
		}
		return store.CampaignScheduleOpts{
			Status:       "scheduled",
			ScheduleMode: models.ScheduleModeUniform,
			ScheduledAt:  scheduledAt,
		}, nil
	default:
		return store.CampaignScheduleOpts{Status: "draft", ScheduleMode: models.ScheduleModeUniform}, nil
	}
}

func (h *Handler) CreateCampaign(c *gin.Context) {
	name := c.PostForm("name")
	subject := c.PostForm("subject")
	htmlBody := c.PostForm("html_body")
	contentMode := c.PostForm("content_mode")
	campaignBrief := strings.TrimSpace(c.PostForm("campaign_brief"))
	emailLength := normalizeEmailLength(c.PostForm("email_length"))
	emailStyle := normalizeEmailStyle(c.PostForm("email_style"))
	aiMode := contentMode == models.CampaignSourceAIPersonalized || contentMode == "ai_personalized"

	formErr := func(msg string, contacts []models.Customer, accountIDsRaw string) {
		mode := "manual"
		if aiMode {
			mode = models.CampaignSourceAIPersonalized
		}
		h.page(c, http.StatusBadRequest, "new_campaign.html", h.withWizardExtras(c, newCampaignFormDataFull(
			name, subject, htmlBody, accountIDsRaw, contacts, msg, mode, campaignBrief, emailLength, emailStyle,
		)))
	}

	if name == "" {
		formErr("请填写活动名称", nil, c.PostForm("account_ids"))
		return
	}

	var rs *store.RuntimeSettings
	if aiMode {
		if campaignBrief == "" {
			formErr("请填写活动卖点 / 活动说明", nil, c.PostForm("account_ids"))
			return
		}
		var err error
		rs, err = h.mySettings(c)
		if err != nil {
			formErr("系统设置未准备好", nil, c.PostForm("account_ids"))
			return
		}
		if err := h.validateAIPersonalizedSettings(rs); err != nil {
			formErr(err.Error(), nil, c.PostForm("account_ids"))
			return
		}
		subject = aiPersonalizedCampaignSubject
		htmlBody = services.WrapEmailHTML(aiPersonalizedPlaceholderHTML(campaignBrief))
	} else {
		if subject == "" || htmlBody == "" {
			formErr("请填写活动名称、邮件主题和邮件内容", nil, c.PostForm("account_ids"))
			return
		}
		htmlBody = services.WrapEmailHTML(htmlBody)
	}

	contacts, accountIDsRaw, err := h.loadCampaignContacts(c)
	if err != nil {
		formErr(err.Error(), contacts, accountIDsRaw)
		return
	}

	scheduleOpts, err := h.resolveCampaignSchedule(c)
	if err != nil {
		formErr(err.Error(), contacts, accountIDsRaw)
		return
	}

	// A/B 测试：只支持「写一封发给所有人」，不能和按对方习惯发一起用。
	abEnabled := c.PostForm("ab_enabled") == "on" && !aiMode
	subjectB := strings.TrimSpace(c.PostForm("subject_b"))
	htmlBodyB := strings.TrimSpace(c.PostForm("html_body_b"))
	abWait, _ := strconv.Atoi(c.PostForm("ab_wait_hours"))
	if abEnabled {
		if scheduleOpts.ScheduleMode == models.ScheduleModeSTO {
			formErr("A/B 测试不能和「按对方习惯」一起用，请换一种发送时间", contacts, accountIDsRaw)
			return
		}
		if subjectB == "" || htmlBodyB == "" || htmlBodyB == "<p><br></p>" {
			formErr("请填写 B 版的主题和正文", contacts, accountIDsRaw)
			return
		}
		if len(contacts) < store.ABTestMinRecipients {
			formErr(fmt.Sprintf("A/B 测试至少要 %d 位收件人，现在只有 %d 位", store.ABTestMinRecipients, len(contacts)), contacts, accountIDsRaw)
			return
		}
		htmlBodyB = services.WrapEmailHTML(htmlBodyB)
	}
	// 老客户单独一个版本：老客户收这一版，新店收上面那版。不能和 A/B 一起用。
	subjectDealer := strings.TrimSpace(c.PostForm("subject_dealer"))
	htmlDealer := strings.TrimSpace(c.PostForm("html_body_dealer"))
	dealerOn := !aiMode && htmlDealer != "" && htmlDealer != "<p><br></p>"
	if dealerOn && abEnabled {
		formErr("老客户版和 A/B 测试不能一起用，先关掉其中一个", contacts, accountIDsRaw)
		return
	}
	if dealerOn {
		htmlDealer = services.WrapEmailHTML(htmlDealer)
		if subjectDealer == "" {
			subjectDealer = subject
		}
	}
	// 马上发或排期的，先确认发得出去，免得建好了才报错。
	if scheduleOpts.SendNow || scheduleOpts.Status == "scheduled" {
		my, err := h.mySettings(c)
		if err == nil {
			err = checkSend(my, len(contacts))
		}
		if err != nil {
			formErr(err.Error(), contacts, c.PostForm("account_ids"))
			return
		}
	}
	// 发送时间晚于现在的定时活动，先按草稿建，收件人和 A/B 分组都弄好后再排期。
	finalSchedule := scheduleOpts
	if scheduleOpts.ScheduleMode == models.ScheduleModeUniform && scheduleOpts.Status == "scheduled" {
		scheduleOpts.Status = "draft"
	}

	files := attachmentIDs(c)
	if _, err := h.mine(c).CheckAttachments(files); err != nil {
		_, msg := attachErr(err)
		formErr(msg, contacts, c.PostForm("account_ids"))
		return
	}

	autoFollowup := c.PostForm("auto_followup") == "on"
	source := models.CampaignSourceManual
	if aiMode {
		source = models.CampaignSourceAIPersonalized
	}

	campaignID, err := h.mine(c).CreateCampaignScheduled(name, subject, htmlBody, autoFollowup, source, scheduleOpts)
	if err != nil {
		c.String(http.StatusInternalServerError, "创建活动失败: %v", err)
		return
	}
	// 收件人加进去之前先连上附件，不会有信少带附件就发出去。
	if err := h.mine(c).SetCampaignAttachments(campaignID, files); err != nil {
		_ = h.store.DeleteCampaign(campaignID)
		_, msg := attachErr(err)
		formErr(msg, contacts, c.PostForm("account_ids"))
		return
	}
	_ = h.store.SetCampaignPurpose(campaignID, strings.TrimSpace(c.PostForm("purpose")), strings.TrimSpace(c.PostForm("audience")))
	if autoFollowup && !aiMode {
		senderName := ""
		if rs2, err := h.mySettings(c); err == nil {
			senderName = rs2.SenderName
		}
		_ = h.store.SaveCampaignFollowups(campaignID, true, []models.CampaignFollowup{defaultFollowup(subject, senderName)})
	}

	for _, contact := range contacts {
		token := services.NewTrackingToken()
		if aiMode {
			if err := h.store.AddRecipientForAI(campaignID, contact.Email, contact.ManagerName, contact.Website, token); err != nil {
				c.String(http.StatusInternalServerError, "添加收件人失败: %v", err)
				return
			}
		} else {
			if err := h.store.AddRecipient(campaignID, contact.Email, contact.ManagerName, token); err != nil {
				c.String(http.StatusInternalServerError, "添加收件人失败: %v", err)
				return
			}
		}

		_ = h.mine(c).UpsertCustomer(&models.Customer{
			Email:       contact.Email,
			StoreName:   contact.StoreName,
			Website:     contact.Website,
			ManagerName: contact.ManagerName,
			Address:     contact.Address,
			State:       contact.State,
			ZipCode:     contact.ZipCode,
			Country:     contact.Country,
		})
		h.saveStoreRoles(contact)
	}

	if dealerOn {
		dealers, _ := h.store.DealerEmailSet()
		n := 0
		for _, contact := range contacts {
			if dealers[strings.ToLower(strings.TrimSpace(contact.Email))] {
				if err := h.store.SetRecipientVersion(campaignID, contact.Email, subjectDealer, htmlDealer); err == nil {
					n++
				}
			}
		}
		_ = h.store.AddSystemLog("info", "campaign", fmt.Sprintf("活动 #%d「%s」：%d 家老客户收老客户版", campaignID, name, n))
	}

	if scheduleOpts.ScheduleMode == models.ScheduleModeSTO && scheduleOpts.StoStartAt != nil {
		if err := h.store.AssignRecipientSTOSchedule(campaignID, *scheduleOpts.StoStartAt); err != nil {
			c.String(http.StatusInternalServerError, "分配智能发送时间失败: %v", err)
			return
		}
	}

	if !aiMode {
		offers := h.offerLibrary()
		offerA, offerB := services.DetectOffer(htmlBody, offers), ""
		if abEnabled {
			offerB = services.DetectOffer(htmlBodyB, offers)
			a, b, hold, err := h.store.SetupABTest(campaignID, subjectB, htmlBodyB, abWait)
			if err != nil {
				c.String(http.StatusInternalServerError, "设置 A/B 测试失败: %v", err)
				return
			}
			_ = h.store.AddSystemLog("info", "abtest", fmt.Sprintf("活动 #%d「%s」开启 A/B 测试：A 版 %d 人、B 版 %d 人先发，其余 %d 人等结果", campaignID, name, a, b, hold))
		}
		_ = h.store.SetRecipientOffers(campaignID, offerA, offerB)
	}
	if finalSchedule.SendNow && !aiMode {
		// 马上发：直接开始发送，不用等调度器下一次检查。
		if _, status, err := h.startCampaignSend(campaignID); err != nil {
			c.String(status, "开始发送失败: %v", err)
			return
		}
	} else if finalSchedule.SendNow {
		// AI 逐个写信要等信写完，交给调度器：写完后马上发。
		if err := h.store.SetCampaignSchedule(campaignID, time.Now().Add(-time.Minute)); err != nil {
			c.String(http.StatusInternalServerError, "安排发送失败: %v", err)
			return
		}
	} else if finalSchedule.ScheduleMode == models.ScheduleModeUniform && finalSchedule.Status == "scheduled" && finalSchedule.ScheduledAt != nil {
		if err := h.store.SetCampaignSchedule(campaignID, *finalSchedule.ScheduledAt); err != nil {
			c.String(http.StatusInternalServerError, "安排发送失败: %v", err)
			return
		}
	}

	if aiMode {
		h.startAIPersonalizedGeneration(aiPersonalizedJob{
			CampaignID:     campaignID,
			CampaignBrief:  campaignBrief,
			EmailLength:    emailLength,
			EmailStyle:     emailStyle,
			ProductContext: rs.ProductContext,
			BrandProfile:   rs.BrandProfile,
			SenderName:     rs.SenderName,
		})
	}

	c.Redirect(http.StatusSeeOther, fmt.Sprintf("/campaigns/%d", campaignID))
}

func (h *Handler) ShowCampaign(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.String(http.StatusBadRequest, "无效的活动 ID")
		return
	}

	campaign, err := h.store.GetCampaignWithStats(id)
	if err != nil {
		c.String(http.StatusNotFound, "活动不存在")
		return
	}

	recipients, err := h.store.ListRecipients(id)
	if err != nil {
		c.String(http.StatusInternalServerError, "加载收件人失败: %v", err)
		return
	}

	rs, err := h.mySettings(c)
	if err != nil {
		c.String(http.StatusInternalServerError, "加载设置失败: %v", err)
		return
	}

	data := gin.H{
		"Title":            campaign.Name,
		"Campaign":         campaign,
		"Recipients":       recipients,
		"ReadRate":         store.ReadRate(campaign.Stats),
		"BaseURL":          rs.BaseURL,
		"IsLocalBaseURL":   services.IsLocalBaseURL(rs.BaseURL),
		"IsAIPersonalized": campaign.Source == models.CampaignSourceAIPersonalized,
	}
	if campaign.Source == models.CampaignSourceAIPersonalized {
		pending, ready, failed, skipped, _ := h.store.CountRecipientGenStats(id)
		data["GenPending"] = pending
		data["GenReady"] = ready
		data["GenFailed"] = failed
		data["GenSkipped"] = skipped
	}

	if ab, err := h.store.GetABResult(id); err == nil && ab != nil {
		data["AB"] = abView(ab)
	}

	followups, err := h.store.ListCampaignFollowups(id)
	if err != nil {
		c.String(http.StatusInternalServerError, "加载跟进设置失败: %v", err)
		return
	}
	data["FollowupSteps"] = followupStepsForView(followups)
	h.addRoundDetail(c, campaign, recipients, data)
	h.addLimitInfo(id, campaign.Stats.Pending, data)
	data["FollowupSaved"] = c.Query("followups") == "saved"
	data["FollowupError"] = c.Query("followup_error")

	if data["Attachments"], err = h.store.ListCampaignAttachments(id); err != nil {
		c.String(http.StatusInternalServerError, "加载附件失败: %v", err)
		return
	}
	h.page(c, http.StatusOK, "campaign.html", data)
}

func (h *Handler) SendCampaign(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的活动 ID"})
		return
	}
	n, status, err := h.startCampaignSend(id)
	if err != nil {
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": h.sendStartedText(id, n)})
}

// startCampaignSend 开始发送一个活动的待发收件人（网页和 MCP 共用）。
// 返回开始发送的封数；出错时返回对应的 HTTP 状态码。
func (h *Handler) startCampaignSend(id int64) (int, int, error) {
	campaign, err := h.store.GetCampaign(id)
	if err != nil {
		return 0, http.StatusNotFound, fmt.Errorf("活动不存在")
	}
	if campaign.Status == "sending" {
		return 0, http.StatusConflict, fmt.Errorf("这个活动已经在发送了，不用再点一次")
	}
	if campaign.Status == "sent" {
		return 0, http.StatusBadRequest, fmt.Errorf("这个活动已经发完了")
	}

	recipients, err := h.store.GetPendingRecipients(id)
	if err != nil {
		return 0, http.StatusInternalServerError, err
	}
	if len(recipients) == 0 {
		return 0, http.StatusBadRequest, fmt.Errorf("没有待发送的收件人")
	}

	recipients, err = h.ensureAIPersonalizedReadyToSend(campaign, recipients)
	if err != nil {
		return 0, http.StatusBadRequest, err
	}

	if _, err := h.SendOptions(id); err != nil {
		return 0, sendStatus(err), err
	}
	q, err := h.campaignQuota(id)
	if err != nil {
		return 0, http.StatusInternalServerError, err
	}
	if hold, ok := h.holdOf(id); ok && q.Full() {
		return 0, http.StatusConflict, fmt.Errorf("%s。要今天发，先到「我的邮箱」调高上限", limitHoldText(hold, time.Now()))
	}

	// 原子地把活动改成发送中：双击发送按钮或两个页面同时点发送时，只有第一次会成功。
	claimed, err := h.store.ClaimCampaignForManualSend(id)
	if err != nil {
		return 0, http.StatusInternalServerError, err
	}
	if !claimed {
		return 0, http.StatusConflict, fmt.Errorf("这个活动已经在发送了，不用再点一次")
	}
	_ = h.store.ClearScheduleOnSend(id)
	// 今天已经发满了：不用开始，直接排到明天。
	if held, err := h.holdNewSend(id); err != nil {
		_ = h.store.SettleCampaignAfterBatch(id)
		return 0, http.StatusInternalServerError, err
	} else if held {
		return len(recipients), http.StatusOK, nil
	}
	// A/B 测试可能刚好在占住之前手动选了版本，名单和内容都变了，按占住之后的发。
	if campaign.Source != models.CampaignSourceAIPersonalized {
		if recipients, err = h.store.GetPendingRecipients(id); err != nil {
			_ = h.store.SettleCampaignAfterBatch(id)
			return 0, http.StatusInternalServerError, err
		}
	}

	go h.sendBatch(campaign.ID, campaign.Subject, campaign.HTMLBody, recipients)
	return len(recipients), http.StatusOK, nil
}

func (h *Handler) ScheduleCampaign(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的活动 ID"})
		return
	}

	var req struct {
		ScheduledAt  string `json:"scheduled_at"`
		ScheduleMode string `json:"schedule_mode"`
		StoStartAt   string `json:"sto_start_at"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的请求数据"})
		return
	}

	campaign, err := h.store.GetCampaign(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "活动不存在"})
		return
	}
	if campaign.Status == "sending" || campaign.Status == "sent" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "活动当前状态无法设定时发送"})
		return
	}

	recipients, err := h.store.GetPendingRecipients(id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if len(recipients) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "没有待发送的收件人"})
		return
	}
	if _, err := h.ensureAIPersonalizedReadyToSend(campaign, recipients); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if _, err := h.SendOptions(id); err != nil {
		c.JSON(sendStatus(err), gin.H{"error": err.Error()})
		return
	}

	cst := services.ScheduleLocation()
	if req.ScheduleMode == models.ScheduleModeSTO {
		stoStart, err := services.ParseScheduledAt(req.StoStartAt)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if err := services.ValidateFutureSchedule(stoStart); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if err := h.store.SetCampaignSTOSchedule(id, *stoStart); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"message":       "已设定智能发送时间 (STO)",
			"schedule_mode": models.ScheduleModeSTO,
			"sto_start_at":  stoStart.In(cst).Format("2006-01-02 15:04"),
		})
		return
	}

	scheduledAt, err := services.ParseScheduledAt(req.ScheduledAt)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := services.ValidateFutureSchedule(scheduledAt); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if err := h.store.SetCampaignSchedule(id, *scheduledAt); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "已设定时发送", "scheduled_at": scheduledAt.In(cst).Format("2006-01-02 15:04")})
}

func (h *Handler) STOPreview(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的活动 ID"})
		return
	}

	stoStart, err := services.ParseScheduledAt(c.Query("sto_start_at"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := services.ValidateFutureSchedule(stoStart); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	recipients, err := h.store.GetPendingRecipients(id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if len(recipients) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "没有待发送的收件人"})
		return
	}

	emails := make([]string, 0, len(recipients))
	for _, r := range recipients {
		emails = append(emails, r.Email)
	}
	rows, err := h.store.PreviewSTOSchedule(emails, *stoStart)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	cst := services.ScheduleLocation()
	type rowJSON struct {
		Email       string `json:"email"`
		STOHour     int    `json:"sto_hour"`
		SampleCount int    `json:"sample_count"`
		ScheduledAt string `json:"scheduled_at"`
		IsDefault   bool   `json:"is_default"`
		Basis       string `json:"basis"`
		LocalTime   string `json:"local_time,omitempty"`
	}
	out := make([]rowJSON, 0, len(rows))
	for _, row := range rows {
		out = append(out, rowJSON{
			Email:       row.Email,
			STOHour:     row.STOHour,
			SampleCount: row.SampleCount,
			ScheduledAt: row.ScheduledAt.In(cst).Format("2006-01-02 15:04"),
			IsDefault:   row.IsDefault,
			Basis:       row.Basis,
			LocalTime:   stoLocalTime(row),
		})
	}
	c.JSON(http.StatusOK, gin.H{"recipients": out, "sto_start_at": stoStart.In(cst).Format("2006-01-02 15:04")})
}

func (h *Handler) CancelCampaignSchedule(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的活动 ID"})
		return
	}

	if err := h.store.ClearCampaignSchedule(id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "活动未处于排期状态"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "已取消排期"})
}

func (h *Handler) sendBatch(campaignID int64, subject, htmlBody string, recipients []models.Recipient) {
	o, err := h.SendOptions(campaignID)
	if err != nil {
		// 读不到设置时一封都没发，活动回到草稿，用户修好设置后可以再发。
		_ = h.store.AddSystemLog("error", "campaign_send", fmt.Sprintf("活动 #%d 未能开始发送：%v", campaignID, err))
		_ = h.store.SettleCampaignAfterBatch(campaignID)
		return
	}
	services.SendCampaignBatch(h.store, o.Mailer, o.BaseURL, o.IntervalMs, campaignID, subject, htmlBody, recipients)
}

func (h *Handler) CampaignStatsAPI(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的活动 ID"})
		return
	}

	campaign, err := h.store.GetCampaignWithStats(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "活动不存在"})
		return
	}

	recipients, err := h.store.ListRecipients(id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	rs, err := h.mySettings(c)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	type recipientJSON struct {
		ID              int64  `json:"id"`
		Name            string `json:"name"`
		Email           string `json:"email"`
		Status          string `json:"status"`
		FirstReadAt     string `json:"first_read_at"`
		ReadCount       int    `json:"read_count"`
		TrackingToken   string `json:"tracking_token,omitempty"`
		TrackingURL     string `json:"tracking_url,omitempty"`
		TrackingSnippet string `json:"tracking_snippet,omitempty"`
		ScheduledAt     string `json:"scheduled_at,omitempty"`
		GenStatus       string `json:"gen_status,omitempty"`
		HasBody         bool   `json:"has_body"`
		Subject         string `json:"subject,omitempty"`
		HTMLBody        string `json:"html_body,omitempty"`
		LastError       string `json:"last_error,omitempty"`
	}

	var list []recipientJSON
	loc := services.ScheduleLocation()
	for _, r := range recipients {
		firstRead := "-"
		if r.FirstReadAt != nil && !r.FirstReadAt.IsZero() {
			firstRead = r.FirstReadAt.In(loc).Format("2006-01-02 15:04:05")
		}
		sched := ""
		if r.ScheduledAt != nil && !r.ScheduledAt.IsZero() {
			sched = r.ScheduledAt.In(loc).Format("2006-01-02 15:04")
		}
		item := recipientJSON{
			ID:          r.ID,
			Name:        r.Name,
			Email:       r.Email,
			Status:      r.Status,
			FirstReadAt: firstRead,
			ReadCount:   r.ReadCount,
			ScheduledAt: sched,
			GenStatus:   r.GenStatus,
			HasBody:     strings.TrimSpace(r.HTMLBody) != "" && strings.TrimSpace(r.Subject) != "",
			LastError:   r.LastError,
		}
		if campaign.Source == models.CampaignSourceAIPersonalized && item.HasBody {
			item.Subject = r.Subject
			item.HTMLBody = r.HTMLBody
		}
		if r.Status == "sent" || r.Status == "read" {
			item.TrackingToken = r.TrackingToken
			item.TrackingURL = services.TrackingPixelURL(rs.BaseURL, r.TrackingToken)
			item.TrackingSnippet = services.TrackingPixelHTML(rs.BaseURL, r.TrackingToken)
		}
		list = append(list, item)
	}

	pending, ready, failed, skipped := 0, 0, 0, 0
	if campaign.Source == models.CampaignSourceAIPersonalized {
		pending, ready, failed, skipped, _ = h.store.CountRecipientGenStats(id)
	}

	c.JSON(http.StatusOK, gin.H{
		"stats":             campaign.Stats,
		"read_rate":         store.ReadRate(campaign.Stats),
		"status":            campaign.Status,
		"scheduled_at":      campaign.ScheduledAt,
		"schedule_mode":     campaign.ScheduleMode,
		"sto_start_at":      campaign.StoStartAt,
		"source":            campaign.Source,
		"recipients":        list,
		"base_url":          rs.BaseURL,
		"is_local_base_url": services.IsLocalBaseURL(rs.BaseURL),
		"gen_pending":       pending,
		"gen_ready":         ready,
		"gen_failed":        failed,
		"gen_skipped":       skipped,
	})
}

func (h *Handler) DeleteCampaign(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的活动 ID"})
		return
	}

	if err := h.store.DeleteCampaign(id); err != nil {
		if errors.Is(err, store.ErrCampaignSending) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusNotFound, gin.H{"error": "活动不存在"})
		return
	}

	h.CleanAttachments()
	c.JSON(http.StatusOK, gin.H{"message": "活动已删除"})
}

// RetryFailedRecipients 把投递失败的收件人放回待发送，活动回到草稿，等用户再点一次发送。
func (h *Handler) RetryFailedRecipients(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的活动 ID"})
		return
	}
	n, err := h.store.RetryFailedRecipients(id)
	if err != nil {
		if errors.Is(err, store.ErrCampaignBusy) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, sql.ErrNoRows) {
			c.JSON(http.StatusNotFound, gin.H{"error": "活动不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if n == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "没有发送失败的收件人"})
		return
	}
	_ = h.store.AddSystemLog("info", "campaign_send", fmt.Sprintf("活动 #%d 的 %d 个失败收件人已放回待发送", id, n))
	c.JSON(http.StatusOK, gin.H{"message": fmt.Sprintf("已把 %d 个失败的收件人放回待发送，确认无误后再点「立即发送」", n), "count": n})
}

// followupStepView 是活动页上一封跟进信的表单数据；没设置过的步骤给出建议的默认值。
type followupStepView struct {
	Step      int
	Enabled   bool
	DelayDays int
	Condition string
	Subject   string
	HTMLBody  string
	SentCount int
	Unknown   int
}

func followupStepsForView(saved []models.CampaignFollowup) []followupStepView {
	defaults := []followupStepView{
		{Step: 1, DelayDays: 3, Condition: models.FollowupConditionUnreplied},
		{Step: 2, DelayDays: 7, Condition: models.FollowupConditionUnreplied},
	}
	for _, f := range saved {
		if f.Step < 1 || f.Step > len(defaults) {
			continue
		}
		defaults[f.Step-1] = followupStepView{
			Step: f.Step, Enabled: f.Status == "active", DelayDays: f.DelayDays,
			Condition: f.Condition, Subject: f.Subject, HTMLBody: f.HTMLBody, SentCount: f.SentCount, Unknown: f.UnknownCount,
		}
	}
	return defaults
}

// SaveCampaignFollowups 保存活动页上的「自动跟进」设置。
func (h *Handler) SaveCampaignFollowups(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.String(http.StatusBadRequest, "无效的活动 ID")
		return
	}
	back := func(q string) {
		c.Redirect(http.StatusSeeOther, fmt.Sprintf("/campaigns/%d?%s#followups", id, q))
	}

	enabled := c.PostForm("auto_followup") == "on"
	var steps []models.CampaignFollowup
	prevDelay := 0
	for step := 1; step <= store.MaxFollowupSteps; step++ {
		key := func(name string) string { return fmt.Sprintf("step%d_%s", step, name) }
		on := c.PostForm(key("enabled")) == "on"
		subject := strings.TrimSpace(c.PostForm(key("subject")))
		body := strings.TrimSpace(c.PostForm(key("body")))
		delay, _ := strconv.Atoi(c.PostForm(key("delay_days")))
		condition := c.PostForm(key("condition"))
		if condition != models.FollowupConditionUnread {
			condition = models.FollowupConditionUnreplied
		}
		if on {
			if subject == "" || body == "" {
				back("followup_error=" + url.QueryEscape(fmt.Sprintf("第 %d 封跟进信的主题和正文都要填写", step)))
				return
			}
			if delay < 1 || delay > 60 {
				back("followup_error=" + url.QueryEscape(fmt.Sprintf("第 %d 封跟进信的天数要在 1 到 60 之间", step)))
				return
			}
			if delay <= prevDelay {
				back("followup_error=" + url.QueryEscape("第 2 封跟进信的天数要比第 1 封多"))
				return
			}
			prevDelay = delay
		}
		if delay < 1 {
			delay = 1
		}
		status := "disabled"
		if on {
			status = "active"
		}
		// 纯文字正文按段落转成 HTML，方便不懂 HTML 的人直接写。
		if body != "" && !strings.Contains(body, "<") {
			body = plainTextToHTML(body)
		}
		steps = append(steps, models.CampaignFollowup{
			Step: step, DelayDays: delay, Condition: condition, Subject: subject, HTMLBody: body, Status: status,
		})
	}
	if enabled && prevDelay == 0 {
		back("followup_error=" + url.QueryEscape("打开自动跟进后，至少要启用一封跟进信"))
		return
	}

	if err := h.store.SaveCampaignFollowups(id, enabled, steps); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			c.String(http.StatusNotFound, "活动不存在")
			return
		}
		back("followup_error=" + url.QueryEscape("保存失败: "+err.Error()))
		return
	}
	back("followups=saved")
}

func plainTextToHTML(text string) string {
	var b strings.Builder
	for _, para := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n\n") {
		para = strings.TrimSpace(para)
		if para == "" {
			continue
		}
		b.WriteString("<p>")
		b.WriteString(strings.ReplaceAll(template.HTMLEscapeString(para), "\n", "<br>"))
		b.WriteString("</p>")
	}
	return b.String()
}

var simpleParagraphHTML = regexp.MustCompile(`(?i)^(<p>.*?</p>)+$`)
var otherTagRe = regexp.MustCompile(`(?i)<(/?)([a-z]+)[^>]*>`)

// followupBodyForEdit 把 plainTextToHTML 生成的简单 HTML 还原成文字，方便再次编辑；
// 含有其他标签的正文（比如粘贴进来的 HTML）原样显示。
func followupBodyForEdit(body string) string {
	b := strings.TrimSpace(body)
	if b == "" || !simpleParagraphHTML.MatchString(b) {
		return body
	}
	for _, m := range otherTagRe.FindAllStringSubmatch(b, -1) {
		tag := strings.ToLower(m[2])
		if tag != "p" && tag != "br" {
			return body
		}
	}
	b = strings.ReplaceAll(b, "</p><p>", "\n\n")
	b = strings.ReplaceAll(b, "<br>", "\n")
	b = strings.TrimPrefix(b, "<p>")
	b = strings.TrimSuffix(b, "</p>")
	return html.UnescapeString(b)
}

// stoLocalTime 把按当地时间发的信换算成对方当地时间，给预览看。
func stoLocalTime(row store.STOPreviewRow) string {
	if row.Timezone == "" {
		return ""
	}
	loc, err := time.LoadLocation(row.Timezone)
	if err != nil {
		return ""
	}
	return row.ScheduledAt.In(loc).Format("01-02 15:04")
}
