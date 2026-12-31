package handlers

import (
	"strconv"
	"strings"

	"clanreach/internal/models"
	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

func parseAccountIDsParam(raw string) []int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	var ids []int64
	seen := make(map[int64]bool)
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		id, err := strconv.ParseInt(p, 10, 64)
		if err != nil || id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	return ids
}

// storesWithoutEmail 是选中的店里一个邮箱都没有的，返回店名；已经删掉的店不算。
func (h *Handler) storesWithoutEmail(accountIDs []int64, customers []models.Customer) []string {
	has := make(map[int64]bool)
	for _, c := range customers {
		if strings.TrimSpace(c.Email) != "" {
			has[c.AccountID] = true
		}
	}
	var out []string
	for _, id := range accountIDs {
		if has[id] {
			continue
		}
		a, err := h.store.GetAccountByID(id)
		if err != nil {
			continue
		}
		name := a.DisplayName
		if name == "" || name == "未命名店铺" {
			name = firstNonBlank(a.Domain, "未命名店铺")
		}
		out = append(out, name)
	}
	return out
}

func dedupeCustomersByEmail(customers []models.Customer) []models.Customer {
	seen := make(map[string]bool)
	var out []models.Customer
	for _, c := range customers {
		email := strings.TrimSpace(strings.ToLower(c.Email))
		if email == "" || seen[email] {
			continue
		}
		seen[email] = true
		out = append(out, c)
	}
	return out
}

func newCampaignFormData(name, subject, htmlBody, accountIDsRaw string, recipients []models.Customer, errMsg string) gin.H {
	return newCampaignFormDataFull(name, subject, htmlBody, accountIDsRaw, recipients, errMsg, "manual", "", "concise", "professional")
}

func newCampaignFormDataFull(name, subject, htmlBody, accountIDsRaw string, recipients []models.Customer, errMsg, contentMode, campaignBrief, emailLength, emailStyle string) gin.H {
	if contentMode == "" {
		contentMode = "manual"
	}
	if emailLength == "" {
		emailLength = models.EmailLengthConcise
	}
	if emailStyle == "" {
		emailStyle = models.EmailStyleProfessional
	}
	data := gin.H{
		"Title":         "创建邮件活动",
		"HTMLBody":      htmlBody,
		"Name":          name,
		"Subject":       subject,
		"AccountIDs":    accountIDsRaw,
		"Recipients":    recipients,
		"FromCustomers": len(recipients) > 0,
		"ContentMode":   contentMode,
		"CampaignBrief": campaignBrief,
		"EmailLength":   emailLength,
		"EmailStyle":    emailStyle,
	}
	if errMsg != "" {
		data["Error"] = errMsg
	}
	return data
}

func accountIDsToString(ids []int64) string {
	if len(ids) == 0 {
		return ""
	}
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.FormatInt(id, 10)
	}
	return strings.Join(parts, ",")
}

func pickNonEmpty(primary, fallback string) string {
	if strings.TrimSpace(primary) != "" {
		return strings.TrimSpace(primary)
	}
	return strings.TrimSpace(fallback)
}

func enrichRecipientFromCRM(st *store.Store, row services.ContactRow) (models.Customer, bool) {
	managerName := strings.TrimSpace(row.ManagerName)
	if managerName == "" {
		managerName = strings.TrimSpace(row.Name)
	}

	customer := models.Customer{
		Email:       strings.TrimSpace(strings.ToLower(row.Email)),
		StoreName:   strings.TrimSpace(row.StoreName),
		Website:     strings.TrimSpace(row.Website),
		ManagerName: managerName,
		Address:     strings.TrimSpace(row.Address),
		State:       strings.TrimSpace(row.State),
		ZipCode:     strings.TrimSpace(row.ZipCode),
		Country:     strings.TrimSpace(row.Country),
	}
	if customer.Email == "" {
		return customer, false
	}

	crm, err := st.GetCustomerByEmailNormalized(row.Email)
	if err != nil {
		return customer, false
	}

	customer.ID = crm.ID
	customer.AccountID = crm.AccountID
	customer.Email = crm.Email
	customer.ManagerName = pickNonEmpty(managerName, crm.ManagerName)
	customer.StoreName = pickNonEmpty(customer.StoreName, crm.StoreName)
	customer.Website = pickNonEmpty(customer.Website, crm.Website)
	customer.Phone = pickNonEmpty(customer.Phone, crm.Phone)
	customer.Address = pickNonEmpty(customer.Address, crm.Address)
	customer.State = pickNonEmpty(customer.State, crm.State)
	customer.ZipCode = pickNonEmpty(customer.ZipCode, crm.ZipCode)
	customer.Country = pickNonEmpty(customer.Country, crm.Country)
	customer.Score = crm.Score
	customer.MatchStatus = crm.MatchStatus
	return customer, true
}

func (h *Handler) customersFromExcelPath(path string) ([]models.Customer, error) {
	parsed, err := services.ParseExcel(path)
	if err != nil {
		return nil, err
	}
	var contacts []models.Customer
	for _, row := range parsed {
		customer, _ := enrichRecipientFromCRM(h.store, row)
		contacts = append(contacts, customer)
	}
	return dedupeCustomersByEmail(contacts), nil
}
