package handlers

import (
	"database/sql"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"clanreach/internal/models"
	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

type customerScoreOutcome struct {
	ContactScore int
	Result       models.ProspectScoreResult
	Applied      []string
}

// researchOptions 是查店、评级、找新客户共用的设置：选了哪家搜索，全系统都用哪家。
func (h *Handler) researchOptions(rs *store.RuntimeSettings) services.CustomerResearchOptions {
	return services.CustomerResearchOptions{
		SearchProvider:     rs.SearchProvider,
		SerperAPIKey:       rs.SerperAPIKey,
		TavilyAPIKey:       rs.TavilyAPIKey,
		DeepSeekSearchKey:  rs.SearchKeyForDeepSeek(),
		Health:             h.health,
		ExaAPIKey:          rs.ExaAPIKey,
		StoreLeadsAPIKey:   rs.StoreLeadsAPIKey,
		HunterAPIKey:       rs.HunterAPIKey,
		GooglePlacesAPIKey: rs.GooglePlacesAPIKey,
		BrandURL:           rs.BrandReferenceURL,
		BrandProfile:       rs.BrandProfile,
		ProductContext:     rs.ProductContext,
	}
}

func (h *Handler) scoreContactByID(contactID int64, rs *store.RuntimeSettings) (customerScoreOutcome, error) {
	var empty customerScoreOutcome
	ds := h.deepseekFromSettings(rs)
	if ds.APIKey == "" {
		return empty, fmt.Errorf("请先在系统设置中配置 AI 秘钥")
	}

	customer, err := h.store.GetCustomerByID(contactID)
	if err != nil {
		return empty, err
	}

	score, research, err := services.ScoreCustomer(customer, h.researchOptions(rs), ds)
	if err != nil {
		return empty, err
	}

	patch := services.BuildEnrichmentPatch(customer, research)
	applied, enrichErr := h.store.ApplyCustomerEnrichment(contactID, patch)
	if enrichErr != nil {
		return empty, enrichErr
	}

	contactScore := models.ProspectScoresToContactScore(score.FitScore, score.WorthScore)
	if err := h.store.SetContactAIScores(contactID, contactScore, score.FitScore, score.WorthScore, score.SummaryMarkdown); err != nil {
		return empty, err
	}

	h.store.AddSystemLog("info", "customers", fmt.Sprintf(
		"联系人 #%d (%s) AI 评分：匹配 %d / 价值 %d → 意向分 %d",
		contactID, customer.Email, score.FitScore, score.WorthScore, contactScore,
	))

	return customerScoreOutcome{
		ContactScore: contactScore,
		Result:       score,
		Applied:      applied,
	}, nil
}

func (h *Handler) runCustomerScoringJobs(contactIDs []int64) {
	if len(contactIDs) == 0 {
		return
	}
	rs, err := h.resolveSettings()
	if err != nil {
		h.store.AddSystemLog("error", "customers", fmt.Sprintf("自动评分无法加载设置: %v", err))
		return
	}
	ds := h.deepseekFromSettings(rs)
	if ds.APIKey == "" {
		h.store.AddSystemLog("warning", "customers", "自动评分跳过：未配置 AI 秘钥")
		return
	}

	h.store.AddSystemLog("info", "customers", fmt.Sprintf("开始自动评分，共 %d 位联系人", len(contactIDs)))
	for i, id := range contactIDs {
		if _, err := h.scoreContactByID(id, rs); err != nil {
			h.store.AddSystemLog("error", "customers", fmt.Sprintf("自动评分失败联系人 #%d: %v", id, err))
			time.Sleep(2 * time.Second)
			continue
		}
		if i < len(contactIDs)-1 {
			time.Sleep(3 * time.Second)
		}
	}
	h.store.AddSystemLog("info", "customers", fmt.Sprintf("自动评分任务结束（%d 位）", len(contactIDs)))
}

func (h *Handler) queueCustomerScoring(contactIDs []int64) int {
	if len(contactIDs) == 0 {
		return 0
	}
	rs, err := h.resolveSettings()
	if err != nil {
		h.store.AddSystemLog("warning", "customers", fmt.Sprintf("导入后跳过自动评分：加载设置失败: %v", err))
		return 0
	}
	if h.deepseekFromSettings(rs).APIKey == "" {
		h.store.AddSystemLog("warning", "customers", "导入后跳过自动评分：未配置 AI 秘钥")
		return 0
	}
	ids := append([]int64(nil), contactIDs...)
	go h.runCustomerScoringJobs(ids)
	return len(ids)
}

// RescoreCustomer re-runs prospect-style AI scoring for the store's primary contact.
// :id is account ID (same as UpdateCustomer).
func (h *Handler) RescoreCustomer(c *gin.Context) {
	accountID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的店铺 ID"})
		return
	}

	if _, err := h.store.GetAccountByID(accountID); err != nil {
		if err == sql.ErrNoRows {
			c.JSON(http.StatusNotFound, gin.H{"error": "店铺不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	customer, err := h.store.GetCustomerByAccountID(accountID)
	if err != nil {
		if err == sql.ErrNoRows {
			c.JSON(http.StatusBadRequest, gin.H{"error": "该店铺暂无联系人，无法评分"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	rs, err := h.resolveSettings()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if h.deepseekFromSettings(rs).APIKey == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请先在系统设置中配置 AI 秘钥"})
		return
	}

	out, err := h.scoreContactByID(customer.ID, rs)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	resp := gin.H{
		"message":          "评分完成",
		"contact_id":       customer.ID,
		"score":            out.ContactScore,
		"fit_score":        out.Result.FitScore,
		"worth_score":      out.Result.WorthScore,
		"recommendation":   out.Result.Recommendation,
		"summary_markdown": out.Result.SummaryMarkdown,
		"detected_channel": out.Result.DetectedChannel,
		"applied":          out.Applied,
	}
	if len(out.Applied) > 0 {
		resp["applied_note"] = fmt.Sprintf("已自动补全 %d 个空字段", len(out.Applied))
	}
	c.JSON(http.StatusOK, resp)
}
