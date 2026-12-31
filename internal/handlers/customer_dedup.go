package handlers

import (
	"net/http"

	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

func (h *Handler) ShowDuplicateCustomers(c *gin.Context) {
	h.page(c, http.StatusOK, "settings_duplicates.html", gin.H{
		"Title": "相似客户合并",
	})
}

func (h *Handler) ListDuplicateGroups(c *gin.Context) {
	rows, err := h.store.ListAccountsWithContactsForDuplicateScan()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	groups := services.FindDuplicateGroups(rows)
	c.JSON(http.StatusOK, gin.H{
		"groups":          groups,
		"total_accounts":  len(rows),
		"duplicate_count": len(groups),
	})
}

type mergeAccountsRequest struct {
	IntoID           int64            `json:"into_id"`
	FromIDs          []int64          `json:"from_ids"`
	Fields           map[string]int64 `json:"fields"`
	ImportContactIDs []int64          `json:"import_contact_ids"`
}

func (h *Handler) MergeDuplicateAccounts(c *gin.Context) {
	var req mergeAccountsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}
	if req.IntoID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请选择保留的目标店铺"})
		return
	}
	if len(req.FromIDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请选择待合并的店铺"})
		return
	}

	allIDs := append([]int64{req.IntoID}, req.FromIDs...)
	rows, err := h.store.ListAccountsWithContactsForDuplicateScan()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	groups := services.FindDuplicateGroups(rows)
	if !services.GroupContainsAccounts(groups, allIDs) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "所选店铺不属于同一相似分组，无法合并"})
		return
	}

	if err := h.store.MergeAccountsWithOptions(store.MergeAccountsOptions{
		IntoID:           req.IntoID,
		FromIDs:          req.FromIDs,
		FieldSources:     req.Fields,
		ImportContactIDs: req.ImportContactIDs,
	}); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"message": "合并完成",
		"into_id": req.IntoID,
	})
}
