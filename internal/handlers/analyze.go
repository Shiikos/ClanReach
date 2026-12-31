package handlers

import (
	"net/http"

	"clanreach/internal/services"

	"github.com/gin-gonic/gin"
)

type analyzeRequest struct {
	Subject  string `json:"subject"`
	HTMLBody string `json:"html_body"`
}

func (h *Handler) AnalyzeEmail(c *gin.Context) {
	var req analyzeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}
	if req.Subject == "" || req.HTMLBody == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请填写邮件主题和邮件内容"})
		return
	}

	check := services.CheckReplyReadiness(req.Subject, req.HTMLBody)
	rs, err := h.mySettings(c)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// 先按规则检查，再让 AI 按「容易拿到回复」的写法改一版；AI 不可用时只返回检查结果。
	resp := gin.H{"check": check}
	subject, body, err := h.deepseekFromSettings(rs).RewriteForReplies(req.Subject, req.HTMLBody, rs.ProductContext, rs.SenderName)
	if err != nil {
		resp["ai_error"] = err.Error()
	} else {
		resp["subject"] = subject
		resp["html_body"] = body
		resp["new_check"] = services.CheckReplyReadiness(subject, body)
	}
	c.JSON(http.StatusOK, resp)
}
