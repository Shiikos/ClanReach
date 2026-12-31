package handlers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"clanreach/internal/models"
	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

type contactSTORow struct {
	models.Contact
	STOHour     int
	SampleCount int
	IsDefault   bool
}

func accountDisplayTitle(a models.Account) string {
	if strings.TrimSpace(a.DisplayName) != "" && a.DisplayName != "未命名店铺" {
		return a.DisplayName + " - 店铺详情"
	}
	if a.Domain != "" {
		return a.Domain + " - 店铺详情"
	}
	return "店铺详情"
}

type updateAccountRequest struct {
	StoreName     string `json:"store_name"`
	Website       string `json:"website"`
	PhoneDialCode string `json:"phone_dial_code"`
	PhoneLocal    string `json:"phone_local"`
	Address       string `json:"address"`
	State         string `json:"state"`
	ZipCode       string `json:"zip_code"`
	Country       string `json:"country"`
}

func (h *Handler) UpdateCustomer(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的店铺 ID"})
		return
	}

	if _, err := h.store.GetAccountByID(id); err != nil {
		if err == sql.ErrNoRows {
			c.JSON(http.StatusNotFound, gin.H{"error": "店铺不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	var req updateAccountRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}

	country := strings.TrimSpace(req.Country)
	state := strings.TrimSpace(req.State)
	if services.IsUSCountry(country) && state != "" {
		state = strings.ToUpper(state)
	}

	patch := models.Account{
		DisplayName: strings.TrimSpace(req.StoreName),
		Website:     strings.TrimSpace(req.Website),
		Phone:       services.CombinePhone(req.PhoneDialCode, req.PhoneLocal),
		Address:     strings.TrimSpace(req.Address),
		State:       state,
		ZipCode:     strings.TrimSpace(req.ZipCode),
		Country:     country,
	}
	if err := h.store.EnrichAccount(id, patch); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	contacts, _ := h.store.ListContactsByAccountID(id)
	if len(contacts) > 0 {
		primary := contacts[0]
		_, err = h.store.ImportContactRow(store.ImportRowInput{
			Email:     primary.Email,
			StoreName: patch.DisplayName,
			Website:   patch.Website,
			Phone:     patch.Phone,
			Address:   patch.Address,
			State:     patch.State,
			ZipCode:   patch.ZipCode,
			Country:   patch.Country,
		}, nil)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
	}

	c.JSON(http.StatusOK, gin.H{"message": "已保存"})
}

func (h *Handler) SplitContact(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的联系人 ID"})
		return
	}
	newAccountID, err := h.store.SplitContactToNewAccount(id)
	if err != nil {
		if err == sql.ErrNoRows {
			c.JSON(http.StatusNotFound, gin.H{"error": "联系人不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"message":        "已拆分到新店铺",
		"new_account_id": newAccountID,
		"redirect":       fmt.Sprintf("/customers/%d", newAccountID),
	})
}

type updateContactRequest struct {
	Email       string `json:"email"`
	ManagerName string `json:"manager_name"`
	Phone       string `json:"phone"`
	// WhatsApp 不传就不改；传空字符串 = 清空（改用他的电话）。
	WhatsApp *string `json:"whatsapp"`
	// 表单里选的国家区号，不带 +；不传就按原来的写法存。
	PhoneCode    string `json:"phone_code"`
	WhatsAppCode string `json:"whatsapp_code"`
}

func (h *Handler) UpdateContact(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的联系人 ID"})
		return
	}
	contact, err := h.store.GetContactByID(id)
	if err != nil {
		if err == sql.ErrNoRows {
			c.JSON(http.StatusNotFound, gin.H{"error": "联系人不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	var req updateContactRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}
	country := ""
	if a, err := h.store.GetAccountByID(contact.AccountID); err == nil {
		country = a.Country
	}
	phone, err := contactNumber(req.Phone, req.PhoneCode, country)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "电话" + err.Error()})
		return
	}
	if req.WhatsApp != nil {
		wa, err := contactNumber(*req.WhatsApp, req.WhatsAppCode, country)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "WhatsApp " + err.Error()})
			return
		}
		req.WhatsApp = &wa
	}
	patch := models.Contact{
		Email:       req.Email,
		ManagerName: req.ManagerName,
		Phone:       phone,
	}
	if err := h.store.UpdateContact(id, patch); err != nil {
		if errors.Is(err, store.ErrContactEmailTaken) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	h.forgetDialCode(req.Phone, req.PhoneCode)
	if req.WhatsApp != nil {
		if err := h.store.SetContactWhatsApp(id, *req.WhatsApp); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"message": "已保存"})
}

func (h *Handler) DeleteContact(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的联系人 ID"})
		return
	}
	_, accountDeleted, err := h.store.DeleteContact(id)
	if err != nil {
		if err == sql.ErrNoRows {
			c.JSON(http.StatusNotFound, gin.H{"error": "联系人不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if accountDeleted {
		c.JSON(http.StatusOK, gin.H{"message": "已删除", "redirect": "/customers"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "已删除"})
}

type deleteCustomersRequest struct {
	AccountIDs []int64 `json:"account_ids"`
}

func (h *Handler) DeleteCustomers(c *gin.Context) {
	var req deleteCustomersRequest
	if err := c.ShouldBindJSON(&req); err != nil || len(req.AccountIDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请选择至少一个店铺"})
		return
	}

	deleted, err := h.store.DeleteAccounts(req.AccountIDs)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	h.store.AddSystemLog("info", "customers", fmt.Sprintf("批量删除店铺 %d 家（请求 %d 个 ID）", deleted, len(req.AccountIDs)))
	c.JSON(http.StatusOK, gin.H{
		"message": fmt.Sprintf("已删除 %d 家店铺", deleted),
		"deleted": deleted,
	})
}

func (h *Handler) ImportCustomers(c *gin.Context) {
	file, err := c.FormFile("excel")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请上传 Excel 文件 (.xlsx)"})
		return
	}

	tmpPath, cleanup, err := services.SaveFormFile(file, "customers-import")
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	defer cleanup()

	rows, err := services.ParseCustomerExcel(tmpPath)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	var inputs []store.ImportRowInput
	for _, row := range rows {
		inputs = append(inputs, store.ImportRowInput{
			RowNum:      row.RowNum,
			Email:       row.Customer.Email,
			StoreName:   row.Customer.StoreName,
			Website:     row.Customer.Website,
			Phone:       row.Customer.Phone,
			ManagerName: row.Customer.ManagerName,
			Address:     row.Customer.Address,
			State:       row.Customer.State,
			ZipCode:     row.Customer.ZipCode,
			Country:     row.Customer.Country,
			AccountKey:  row.AccountKey,
			ScoreSet:    row.ScoreSet,
			ScoreValue:  row.ScoreValue,
		})
	}

	report, scoreQueue, err := h.mine(c).ImportContacts(inputs)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	queued := h.queueCustomerScoring(scoreQueue)

	msg := fmt.Sprintf("导入完成：新增 %d，更新 %d，合并店铺 %d，挂到已有店铺 %d",
		report.Imported, report.Updated, report.MergedAccounts, report.NewContactsOnExistingAccount)
	if queued > 0 {
		msg += fmt.Sprintf("，已排队自动评分 %d 家", queued)
	}
	c.JSON(http.StatusOK, gin.H{
		"message":                          msg,
		"imported":                         report.Imported,
		"updated":                          report.Updated,
		"merged_accounts":                  report.MergedAccounts,
		"new_contacts_on_existing_account": report.NewContactsOnExistingAccount,
		"orphan_accounts":                  report.OrphanAccounts,
		"warnings":                         report.Warnings,
		"total":                            report.Total,
		"score_queued":                     queued,
	})
}

func (h *Handler) ExportCustomers(c *gin.Context) {
	var customers []models.Customer
	var err error

	idsParam := strings.TrimSpace(c.Query("ids"))
	if idsParam != "" {
		var ids []int64
		for _, part := range strings.Split(idsParam, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			id, parseErr := strconv.ParseInt(part, 10, 64)
			if parseErr != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "无效的店铺 ID"})
				return
			}
			ids = append(ids, id)
		}
		if len(ids) == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "未选择客户"})
			return
		}
		customers, err = h.store.ListCustomersByAccountIDs(ids)
	} else if flt := customerFilterFrom(c); flt.active() {
		var list customerList
		if list, err = h.listFilteredCustomers(flt); err == nil {
			customers, err = h.store.ListCustomersByAccountIDs(list.ids())
		}
	} else {
		customers, err = h.store.ListCustomers()
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	data, err := services.ExportCustomersExcel(customers)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	filename := fmt.Sprintf("customers_%s.xlsx", time.Now().Format("20060102"))
	c.Header("Content-Disposition", "attachment; filename="+filename)
	c.Data(http.StatusOK, "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", data)
}

func (h *Handler) UpdateCustomerScore(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的客户 ID"})
		return
	}

	type ScoreReq struct {
		Score int `json:"score"`
	}
	var req ScoreReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数无效"})
		return
	}

	if err := h.store.SetCustomerScore(id, req.Score); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "更新分数失败"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "分数已更新"})
}

func (h *Handler) AnalyzeCustomer(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的客户 ID"})
		return
	}

	rs, err := h.resolveSettings()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	ds := h.deepseekFromSettings(rs)
	if ds.APIKey == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请先在系统设置中配置 AI 秘钥"})
		return
	}

	customer, err := h.store.GetCustomerByID(id)
	if err != nil {
		if err == sql.ErrNoRows {
			c.JSON(http.StatusNotFound, gin.H{"error": "联系人不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	research, err := services.GatherCustomerResearch(customer, h.researchOptions(rs))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	patch := services.BuildEnrichmentPatch(customer, research)
	applied, enrichErr := h.store.ApplyCustomerEnrichment(id, patch)
	if enrichErr != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": enrichErr.Error()})
		return
	}
	if len(applied) > 0 {
		if refreshed, err := h.store.GetCustomerByID(id); err == nil {
			customer = refreshed
		}
	}

	payload, _ := json.Marshal(research)
	result, err := ds.AnalyzeCustomerProfile(string(payload))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// 存下来：以后给这家写信时，AI 会带上这份调研的结论。
	if customer.AccountID > 0 {
		if err := h.store.SaveResearchReport(customer.AccountID, result); err != nil {
			log.Printf("[research] 保存调研报告失败 account=%d: %v", customer.AccountID, err)
		}
	}

	sources := gin.H{
		"scraped_urls":           research.ScrapedURLs,
		"search_used":            research.SearchUsed,
		"search_provider":        research.SearchProvider,
		"store_leads_used":       research.StoreLeadsUsed,
		"hunter_used":            research.HunterUsed,
		"places_used":            research.PlacesUsed,
		"has_website":            customer.Website != "",
		"serper_configured":      rs.SerperAPIKey != "",
		"store_leads_configured": rs.StoreLeadsAPIKey != "",
		"hunter_configured":      rs.HunterAPIKey != "",
		"places_configured":      rs.GooglePlacesAPIKey != "",
	}
	if !research.SearchUsed && services.NewWebSearchProvider(h.researchOptions(rs)) == nil {
		sources["search_note"] = "未配置联网搜索（到设置里选一家并填秘钥），仅使用官网爬取与可选垂直数据源"
	}
	if research.StoreLeads != nil && research.StoreLeads.Error != "" {
		sources["store_leads_note"] = research.StoreLeads.Error
	}

	resp := gin.H{
		"result":  result,
		"sources": sources,
		"applied": applied,
	}
	if len(applied) > 0 {
		resp["applied_note"] = fmt.Sprintf("已自动补全 %d 个空字段", len(applied))
	}

	c.JSON(http.StatusOK, resp)
}
