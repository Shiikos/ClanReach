package handlers

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"clanreach/internal/models"
	"clanreach/internal/store"
)

// groupByStore 把从客户页选来的联系人按店合并：分过 TO / 抄送的店只发一封，TO 是主联系人，其他人抄送；
// 没分过的店（老数据）还是每个联系人一封，和以前一样。
func (h *Handler) groupByStore(customers []models.Customer) []models.Customer {
	customers = dedupeCustomersByEmail(customers)
	byAccount := map[int64][]int{}
	for i, c := range customers {
		if c.AccountID > 0 {
			byAccount[c.AccountID] = append(byAccount[c.AccountID], i)
		}
	}
	drop := map[int]bool{}
	for aid, idx := range byAccount {
		g, err := h.store.AccountMailGroup(aid)
		if err != nil {
			continue
		}
		to := ""
		for _, m := range g {
			if m.Role == store.RolePrimary && !m.Removed {
				to = strings.ToLower(m.Email)
			}
		}
		if to == "" {
			continue
		}
		var cc []models.CCPerson
		for _, m := range g {
			if m.Role == store.RoleCC && !m.Removed && !m.CCOff {
				cc = append(cc, models.CCPerson{Email: m.Email, Name: m.Name})
			}
		}
		keep := -1
		for _, i := range idx {
			if strings.ToLower(customers[i].Email) == to {
				keep = i
			}
		}
		if keep < 0 {
			continue
		}
		customers[keep].CC = cc
		for _, i := range idx {
			if i == keep {
				continue
			}
			e := strings.ToLower(customers[i].Email)
			for _, m := range g {
				if strings.ToLower(m.Email) == e && (m.Role == store.RoleCC || m.Role == store.RolePrimary) {
					drop[i] = true
				}
			}
		}
	}
	out := customers[:0:0]
	for i, c := range customers {
		if !drop[i] {
			out = append(out, c)
		}
	}
	return out
}

// saveStoreRoles 把名单里分好的 TO / 抄送记到客户库：抄送人放进 TO 那家店，TO 是主联系人，抄送人标成抄送。
func (h *Handler) saveStoreRoles(to models.Customer) {
	if len(to.CC) == 0 {
		return
	}
	crm, err := h.store.GetCustomerByEmailNormalized(to.Email)
	if err != nil || crm.AccountID == 0 {
		return
	}
	var ccEmails []string
	for _, p := range to.CC {
		email := strings.ToLower(strings.TrimSpace(p.Email))
		if email == "" {
			continue
		}
		cc, err := h.store.GetCustomerByEmailNormalized(email)
		if err != nil {
			// 客户库里没有这个人：直接加进 TO 那家店。
			if _, _, err := h.store.UpsertContactFields(email, crm.AccountID, p.Name, ""); err != nil {
				continue
			}
		} else if cc.AccountID != crm.AccountID {
			// 名单里明确写了抄送他，跟着 TO 走；他原来那家店有资料的话保留，不删。
			if h.store.MoveContactToAccount(cc.ID, crm.AccountID) != nil {
				continue
			}
			_ = h.store.DropPlaceholderInto(cc.AccountID, crm.AccountID, email)
		}
		ccEmails = append(ccEmails, p.Email)
	}
	_ = h.store.SetAccountMailRoles(crm.AccountID, to.Email, ccEmails)
}

// storeGroupEdit 是第 2 步里改过的一家店：原来的 TO 邮箱 -> 改后的 TO 和抄送。
type storeGroupEdit struct {
	To models.CCPerson   `json:"to"`
	CC []models.CCPerson `json:"cc"`
}

// applyGroupEdits 把第 2 步里「设为 TO」「去掉抄送」的改动用到名单上。
func applyGroupEdits(list []models.Customer, raw string) []models.Customer {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return list
	}
	var edits map[string]storeGroupEdit
	if json.Unmarshal([]byte(raw), &edits) != nil || len(edits) == 0 {
		return list
	}
	for i := range list {
		e, ok := edits[strings.ToLower(list[i].Email)]
		if !ok || !strings.Contains(e.To.Email, "@") {
			continue
		}
		list[i].Email = strings.ToLower(strings.TrimSpace(e.To.Email))
		list[i].ManagerName = strings.TrimSpace(e.To.Name)
		list[i].ID = 0
		var cc []models.CCPerson
		for _, p := range e.CC {
			if strings.Contains(p.Email, "@") && !strings.EqualFold(p.Email, list[i].Email) {
				cc = append(cc, models.CCPerson{Email: strings.ToLower(strings.TrimSpace(p.Email)), Name: strings.TrimSpace(p.Name)})
			}
		}
		list[i].CC = cc
	}
	return list
}

// SetContactTO 把这个联系人设为这家店的 TO，原来的 TO 改成抄送。
func (h *Handler) SetContactTO(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "联系人不对"})
		return
	}
	if err := h.store.SetContactAsTO(id); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "设置失败：" + err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetContactCCHandler 打开或关掉某个抄送人。
func (h *Handler) SetContactCCHandler(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "联系人不对"})
		return
	}
	var req struct {
		On bool `json:"on"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "参数不对"})
		return
	}
	if err := h.store.SetContactCC(id, req.On); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "保存失败：" + err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
