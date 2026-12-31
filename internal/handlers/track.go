package handlers

import (
	"fmt"
	"log"
	"net/http"
	"strings"

	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

func (h *Handler) TrackPixel(c *gin.Context) {
	raw := strings.TrimPrefix(c.Param("token"), "/")
	token := strings.TrimSuffix(raw, ".png")
	if token == "" {
		c.Status(http.StatusNotFound)
		return
	}

	recipient, err := h.store.GetRecipientByToken(token)
	if err != nil {
		log.Printf("[track] 未知 token=%s ip=%s", token, c.ClientIP())
		c.Data(http.StatusOK, "image/gif", services.Transparent1x1GIF)
		return
	}

	ip := c.ClientIP()
	ua := c.GetHeader("User-Agent")
	res, err := h.store.RecordOpen(recipient.ID, ip, ua)
	if err != nil {
		log.Printf("[track] 记录失败 recipient=%d token=%s: %v", recipient.ID, token, err)
	} else if res.Recorded {
		log.Printf("[track] 加载 kind=%s recipient=%d email=%s ip=%s ua=%q", res.Kind, recipient.ID, recipient.Email, ip, ua)
		// 意向分只在这封邮件第一次被真人打开时加一次（RecordOpen 里已经加了）。
		switch {
		case res.FirstConfirmed:
			h.store.AddSystemLog("info", "crm", fmt.Sprintf("客户 %s 打开了邮件，意向分 +%d", recipient.Email, store.FirstReadScore))
		case res.FirstPossible:
			h.store.AddSystemLog("info", "crm", fmt.Sprintf("客户 %s 可能打开了邮件（苹果邮箱后台预加载，不确定是否真的看了），意向分 +%d", recipient.Email, store.PossibleOpenScore))
		case res.Kind == store.OpenKindScanner && recipient.ReadCount == 0:
			log.Printf("[track] 忽略安全扫描或机器加载 recipient=%d", recipient.ID)
		}
	} else {
		log.Printf("[track] 去重跳过 recipient=%d token=%s ip=%s", recipient.ID, token, ip)
	}

	c.Header("Cache-Control", "no-cache, no-store, must-revalidate")
	c.Header("Pragma", "no-cache")
	c.Header("Expires", "0")
	c.Data(http.StatusOK, "image/gif", services.Transparent1x1GIF)
}

// TrackClick 记录点击后跳到原链接。只有本系统签过名的地址才跳，防止被拿去做任意跳转。
func (h *Handler) TrackClick(c *gin.Context) {
	token := c.Param("token")
	target := c.Query("u")
	if !services.VerifyClickSignature(token, target, c.Query("s")) ||
		!(strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://")) {
		c.String(http.StatusBadRequest, "链接无效")
		return
	}
	if recipient, err := h.store.GetRecipientByToken(token); err == nil {
		res, err := h.store.RecordClick(recipient.ID, target, c.ClientIP(), c.GetHeader("User-Agent"))
		if err != nil {
			log.Printf("[click] 记录失败 recipient=%d: %v", recipient.ID, err)
		} else if res.FirstClick {
			msg := fmt.Sprintf("客户 %s 点击了邮件里的链接，意向分 +%d", recipient.Email, store.FirstClickScore)
			if res.CountedAsOpen {
				msg += fmt.Sprintf("（之前没记到打开，同时算作打开 +%d）", store.FirstReadScore)
			}
			h.store.AddSystemLog("info", "crm", msg)
		} else if res.Kind == store.OpenKindScanner {
			log.Printf("[click] 忽略安全扫描点击 recipient=%d", recipient.ID)
		}
	}
	c.Header("Cache-Control", "no-store")
	c.Redirect(http.StatusFound, target)
}
