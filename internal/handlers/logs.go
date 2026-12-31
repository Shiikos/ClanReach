package handlers

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

func (h *Handler) ShowLogs(c *gin.Context) {
	logs, err := h.store.GetSystemLogs(500)
	if err != nil {
		c.String(http.StatusInternalServerError, "加载日志失败: %v", err)
		return
	}

	h.page(c, http.StatusOK, "logs.html", gin.H{
		"Title": "系统日志",
		"Logs":  logs,
	})
}
