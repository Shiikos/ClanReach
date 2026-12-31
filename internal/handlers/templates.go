package handlers

import (
	"net/http"
	"strconv"
	"strings"

	"clanreach/internal/services"

	"github.com/gin-gonic/gin"
)

// ListEmailTemplates 返回存下来的信。
func (h *Handler) ListEmailTemplates(c *gin.Context) {
	list, err := h.store.ListTemplates()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"templates": list})
}

// SaveEmailTemplate 把现在写的信存成模板。
func (h *Handler) SaveEmailTemplate(c *gin.Context) {
	var req struct {
		Name    string `json:"name"`
		Subject string `json:"subject"`
		HTML    string `json:"html"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Name) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "给模板起个名字"})
		return
	}
	if strings.TrimSpace(services.ExtractBodyHTML(req.HTML)) == "" || req.HTML == "<p><br></p>" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "正文是空的，没法存"})
		return
	}
	id, err := h.mine(c).SaveTemplate(req.Name, strings.TrimSpace(req.Subject), req.HTML)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": id, "message": "已存成模板「" + strings.TrimSpace(req.Name) + "」"})
}

// DeleteEmailTemplate 删掉一个模板。
func (h *Handler) DeleteEmailTemplate(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if err := h.store.DeleteTemplate(id); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
