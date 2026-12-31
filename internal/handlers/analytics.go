package handlers

import (
	"encoding/json"
	"net/http"
	"strconv"

	"clanreach/internal/services"

	"github.com/gin-gonic/gin"
)

func (h *Handler) AnalyticsOverview(c *gin.Context) {
	// Sync domain providers in the background or synchronously
	_ = h.store.SyncDomainProviders(services.ResolveProvider)

	overview, err := h.store.GetGlobalAnalytics()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	providers, err := h.store.GetProviderAnalytics()
	if err != nil {
		providers = nil
	}

	c.JSON(http.StatusOK, gin.H{
		"overview":       overview,
		"provider_stats": providers,
	})
}

func (h *Handler) AnalyticsCampaigns(c *gin.Context) {
	list, err := h.store.ListCampaignAnalytics()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"campaigns": list})
}

func (h *Handler) AnalyticsCampaignDetail(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的活动 ID"})
		return
	}
	detail, err := h.store.GetCampaignAnalytics(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, detail)
}

func (h *Handler) AnalyticsCampaignTimeline(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的活动 ID"})
		return
	}
	timeline, err := h.store.GetReadTimeline(id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"timeline": timeline})
}

func (h *Handler) AnalyticsInsights(c *gin.Context) {
	rs, err := h.resolveSettings()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	overview, err := h.store.GetGlobalAnalytics()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	campaigns, err := h.store.ListCampaignAnalytics()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	providers, _ := h.store.GetProviderAnalytics()

	summary, _ := json.Marshal(gin.H{
		"overview":       overview,
		"campaigns":      campaigns,
		"provider_stats": providers,
	})

	result, err := h.deepseekFromSettings(rs).AnalyzeHistory(string(summary))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"result": result})
}

func (h *Handler) AnalyticsCampaignInsights(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的活动 ID"})
		return
	}

	rs, err := h.resolveSettings()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	detail, err := h.store.GetCampaignAnalytics(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}

	stats, err := h.store.GetCampaignStats(id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	summary, _ := json.Marshal(gin.H{
		"campaign": detail,
		"stats": gin.H{
			"pending": stats.Pending,
			"sent":    stats.Sent,
			"read":    stats.Read,
			"total":   stats.Total,
		},
	})

	result, err := h.deepseekFromSettings(rs).AnalyzeCampaign(string(summary))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"result": result})
}
