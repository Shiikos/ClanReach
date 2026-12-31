package handlers

import (
	"net/http"
	"strconv"
	"strings"

	"clanreach/internal/models"
	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

// linkPerson 给轮次里的一个人找客户库里的店：先看收件邮箱，再看实际发给的地址和抄送。
func linkPerson(r models.Recipient, byEmail map[string]store.RoundCustomer) (store.RoundCustomer, bool) {
	cands := []string{r.Email, r.ToAddr}
	cands = append(cands, r.CCList()...)
	for _, e := range cands {
		if rc, ok := byEmail[strings.ToLower(strings.TrimSpace(e))]; ok && rc.AccountID > 0 {
			return rc, true
		}
	}
	return store.RoundCustomer{}, false
}

// AddRecipientToCustomers 把轮次里客户库没有的人加进客户库，返回这家店的 ID。
func (h *Handler) AddRecipientToCustomers(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	r, err := h.store.GetRecipientByID(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "找不到这位收件人"})
		return
	}
	byEmail, err := h.store.CustomersByEmail()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读客户库失败: " + err.Error()})
		return
	}
	if rc, ok := linkPerson(*r, byEmail); ok {
		c.JSON(http.StatusOK, gin.H{"account_id": rc.AccountID, "message": "客户库里已经有这家店了"})
		return
	}
	email := strings.TrimSpace(r.Email)
	if email == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "这条记录没有邮箱"})
		return
	}
	website := strings.TrimSpace(r.Website)
	if website == "" {
		website = services.GuessWebsiteFromEmail(email)
	}
	storeName := services.StoreDomain(website)
	if storeName == "" {
		storeName = strings.TrimSpace(r.Name)
	}
	row := store.ImportRowInput{RowNum: 1, Email: email, StoreName: storeName, Website: website, ManagerName: strings.TrimSpace(r.Name)}
	if _, _, err := h.mine(c).ImportContacts([]store.ImportRowInput{row}); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "加入客户库失败: " + err.Error()})
		return
	}
	ct, err := h.store.GetContactByEmail(strings.ToLower(email))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "加入后没找到这家店"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"account_id": ct.AccountID, "message": "已加入客户库"})
}

// oldNameIfChanged 发信时写的名字和客户库现在的店名、联系人都对不上时，返回旧名字。
func oldNameIfChanged(sent string, rc store.RoundCustomer) string {
	sent = strings.TrimSpace(sent)
	if sent == "" {
		return ""
	}
	low := strings.ToLower(sent)
	for _, cur := range []string{rc.ContactName, rc.StoreName} {
		c := strings.ToLower(strings.TrimSpace(cur))
		if c != "" && (strings.Contains(c, low) || strings.Contains(low, c)) {
			return ""
		}
	}
	return sent
}
