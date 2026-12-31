package handlers

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

var roundFilters = [][2]string{
	{"", "全部"}, {"draft", "草稿"}, {"scheduled", "已排期"}, {"sending", "发送中"}, {"sent", "已发送"}, {"archived", "已归档"},
}

// ShowRounds 是「轮次」页：所有轮次一张表，可以搜索、按状态筛、复制、编辑、归档、删除。
func (h *Handler) ShowRounds(c *gin.Context) {
	rounds, err := h.buildRounds()
	if err != nil {
		c.String(http.StatusInternalServerError, "加载轮次失败: %v", err)
		return
	}
	f := c.Query("f")
	q := strings.TrimSpace(c.Query("q"))
	counts := map[string]int{}
	var shown []roundRow
	for _, r := range rounds {
		key := r.Status
		if key == "ab_testing" {
			key = "sending"
		}
		if r.Archived {
			counts["archived"]++
		} else {
			counts[""]++
			counts[key]++
		}
		switch {
		case f == "archived" && !r.Archived:
			continue
		case f != "archived" && r.Archived:
			continue
		case f != "" && f != "archived" && key != f:
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(r.Name+" "+r.Subject), strings.ToLower(q)) {
			continue
		}
		shown = append(shown, r)
	}
	type chip struct {
		Key, Label, Href string
		N                int
	}
	var chips []chip
	for _, x := range roundFilters {
		chips = append(chips, chip{x[0], x[1], roundsHref(x[0], q), counts[x[0]]})
	}
	total := fmt.Sprintf("共 %d 轮", len(shown))
	if f != "" || q != "" {
		total = fmt.Sprintf("筛出 %d 轮", len(shown))
	}
	h.page(c, http.StatusOK, "rounds.html", gin.H{
		"Title":  "轮次",
		"Rounds": shown,
		"Chips":  chips,
		"F":      f,
		"Q":      q,

		"TotalText":   total,
		"NoQueryHref": roundsHref(f, ""),
	})
}

// roundsHref 拼「轮次」页的地址，状态和搜索词互相保留。
func roundsHref(f, q string) string {
	v := url.Values{}
	if f != "" {
		v.Set("f", f)
	}
	if q != "" {
		v.Set("q", q)
	}
	if len(v) == 0 {
		return "/campaigns"
	}
	return "/campaigns?" + v.Encode()
}

// ArchiveRound：POST /api/campaigns/:id/archive {archived: true|false}
func (h *Handler) ArchiveRound(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "轮次编号不对"})
		return
	}
	var req struct {
		Archived bool `json:"archived"`
	}
	_ = c.ShouldBindJSON(&req)
	if err := h.store.SetCampaignArchived(id, req.Archived); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "找不到这一轮"})
		return
	}
	msg := "已归档，在「轮次 › 已归档」里能找到"
	if !req.Archived {
		msg = "已取消归档"
	}
	c.JSON(http.StatusOK, gin.H{"message": msg})
}
