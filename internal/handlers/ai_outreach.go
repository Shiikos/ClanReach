package handlers

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"clanreach/internal/models"
	"clanreach/internal/services"
	"clanreach/internal/store"
	"github.com/gin-gonic/gin"
)

type AIOutreachRequest struct {
	CustomerIDs  []int64 `json:"customer_ids"`
	AccountIDs   []int64 `json:"account_ids"`
	ScheduledAt  string  `json:"scheduled_at"`
	ScheduleMode string  `json:"schedule_mode"`
	StoStartAt   string  `json:"sto_start_at"`
}

func (h *Handler) AIOutreach(c *gin.Context) {
	var req AIOutreachRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的请求数据"})
		return
	}

	var contactIDs []int64
	if len(req.AccountIDs) > 0 {
		ids, err := h.store.ListContactIDsByAccountIDs(req.AccountIDs)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		contactIDs = ids
	} else {
		contactIDs = req.CustomerIDs
	}

	if len(contactIDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "未选择客户"})
		return
	}

	rs, err := h.mySettings(c)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "系统设置未准备好"})
		return
	}

	if rs.ProductContext == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请先在“系统设置”中填写您的“产品介绍”以提供 AI 背景知识。"})
		return
	}

	if strings.TrimSpace(rs.SenderName) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请先在「系统设置」中填写发信人姓名，以便 AI 开发信落款。"})
		return
	}

	ds := h.deepseekFromSettings(rs)
	if ds.APIKey == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请先配置 AI 秘钥。"})
		return
	}

	scheduleOpts, err := parseOutreachSchedule(req.ScheduleMode, req.ScheduledAt, req.StoStartAt)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	go h.runAIOutreachForContacts(h.mine(c), contactIDs, rs, ds, scheduleOpts)

	msg := "已在后台启动自动开发任务，活动将保存为草稿"
	cst := services.ScheduleLocation()
	if scheduleOpts.Status == "scheduled" {
		if scheduleOpts.ScheduleMode == models.ScheduleModeSTO && scheduleOpts.StoStartAt != nil {
			msg = fmt.Sprintf("已在后台启动自动开发任务，按对方习惯时间发送，最早 %s 开始（有打开记录按习惯，没有就按对方当地工作日上午）",
				scheduleOpts.StoStartAt.In(cst).Format("2006-01-02 15:04"))
		} else if scheduleOpts.ScheduledAt != nil {
			msg = fmt.Sprintf("已在后台启动自动开发任务，将于 %s 定时发送", scheduleOpts.ScheduledAt.In(cst).Format("2006-01-02 15:04"))
		}
	}
	c.JSON(http.StatusOK, gin.H{"message": msg})
}

func parseOutreachSchedule(mode, scheduledAtRaw, stoStartRaw string) (store.CampaignScheduleOpts, error) {
	if mode == models.ScheduleModeSTO || strings.TrimSpace(stoStartRaw) != "" {
		stoStart, err := services.ParseScheduledAt(stoStartRaw)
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
	}
	if strings.TrimSpace(scheduledAtRaw) != "" {
		t, err := services.ParseScheduledAt(scheduledAtRaw)
		if err != nil {
			return store.CampaignScheduleOpts{}, err
		}
		if err := services.ValidateFutureSchedule(t); err != nil {
			return store.CampaignScheduleOpts{}, err
		}
		return store.CampaignScheduleOpts{
			Status:       "scheduled",
			ScheduleMode: models.ScheduleModeUniform,
			ScheduledAt:  t,
		}, nil
	}
	return store.CampaignScheduleOpts{Status: "draft", ScheduleMode: models.ScheduleModeUniform}, nil
}

func (h *Handler) processAIOutreach(st *store.Store, customerIDs []int64, rs *store.RuntimeSettings, ds *services.DeepSeekClient, scheduleOpts store.CampaignScheduleOpts) {
	h.store.AddSystemLog("info", "ai_outreach", fmt.Sprintf("开始执行批量 AI 定制开发信任务，共选定 %d 个客户", len(customerIDs)))

	for _, cid := range customerIDs {
		cust, err := h.store.GetCustomerByID(cid)
		if err != nil {
			continue
		}

		if cust.Website == "" {
			h.store.AddSystemLog("warning", "ai_outreach", fmt.Sprintf("客户 %s 没有网站信息，跳过", cust.Email))
			continue
		}

		h.store.AddSystemLog("info", "ai_outreach", fmt.Sprintf("开始爬取 %s 的官网: %s", cust.Email, cust.Website))
		websiteText, err := services.ScrapeWebsiteText(cust.Website)
		if err != nil {
			h.store.AddSystemLog("error", "ai_outreach", fmt.Sprintf("爬取 %s 官网失败: %v", cust.Website, err))
			continue
		}

		h.store.AddSystemLog("info", "ai_outreach", fmt.Sprintf("正在为 %s 生成定制信件...", cust.Email))
		emailContent, err := ds.GenerateColdEmail(websiteText, rs.ProductContext, rs.SenderName, cust.Country)
		if err != nil {
			h.store.AddSystemLog("error", "ai_outreach", fmt.Sprintf("生成失败: %v", err))
			continue
		}

		subject, body := services.ParseColdEmailSubjectBody(emailContent, "Introduction")
		body = strings.ReplaceAll(body, "[My Name]", rs.SenderName)

		campaignName := fmt.Sprintf("AI 开发 - %s (%s)", cust.StoreName, time.Now().Format("0102"))
		if cust.StoreName == "" {
			campaignName = fmt.Sprintf("AI 开发 - %s", cust.Email)
		}

		campaignID, err := st.CreateCampaignScheduled(campaignName, subject, body, false, "ai_outreach", scheduleOpts)
		if err != nil {
			h.store.AddSystemLog("error", "ai_outreach", fmt.Sprintf("创建活动失败: %v", err))
			continue
		}

		token := services.NewTrackingToken()
		if err := h.store.AddRecipient(campaignID, cust.Email, cust.ManagerName, token); err != nil {
			h.store.AddSystemLog("error", "ai_outreach", fmt.Sprintf("添加收件人失败: %v", err))
			continue
		}

		if scheduleOpts.ScheduleMode == models.ScheduleModeSTO && scheduleOpts.StoStartAt != nil {
			if err := h.store.AssignRecipientSTOSchedule(campaignID, *scheduleOpts.StoStartAt); err != nil {
				h.store.AddSystemLog("error", "ai_outreach", fmt.Sprintf("STO 排期失败: %v", err))
				continue
			}
			h.store.AddSystemLog("info", "ai_outreach", fmt.Sprintf("已为 %s 创建 STO 开发信 (主题: %s)", cust.Email, subject))
		} else if scheduleOpts.Status == "scheduled" {
			h.store.AddSystemLog("info", "ai_outreach", fmt.Sprintf("已为 %s 创建并排期开发信 (主题: %s)", cust.Email, subject))
		} else {
			h.store.AddSystemLog("info", "ai_outreach", fmt.Sprintf("已为 %s 创建开发信草稿 (主题: %s)，请在活动详情发送", cust.Email, subject))
		}

		time.Sleep(5 * time.Second)
	}

	h.store.AddSystemLog("info", "ai_outreach", "批量 AI 开发任务执行完毕")
}
