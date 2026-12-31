package handlers

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// AIRewrite 是写信页和跟进信的「让 AI 帮忙」：起草、更地道、缩短、翻译、写跟进。用写信模型。
func (h *Handler) AIRewrite(c *gin.Context) {
	var req struct {
		Action  string `json:"action"`
		Purpose string `json:"purpose"`
		Subject string `json:"subject"`
		HTML    string `json:"html"`
		Note    string `json:"note"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式不对"})
		return
	}
	if strings.TrimSpace(req.HTML) == "" && req.Action != "draft" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "先写点内容，AI 才能帮你改"})
		return
	}
	rs, err := h.mySettings(c)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	brand := rs.BrandProfile
	if brand == "" {
		brand = rs.ProductContext
	}
	subj, body, err := h.deepseekFromSettings(rs).RewriteEmail(req.Action, req.Purpose, req.Subject, req.HTML, brand, rs.SenderName, req.Note)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"subject": subj, "html": body})
}
