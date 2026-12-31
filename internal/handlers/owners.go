package handlers

import (
	"fmt"
	"log"
	"net/http"
	"strconv"

	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

// owners 是给一批客户显示负责人要用的数据。只有一个用户时 On 为假，页面上都不显示。
type owners struct {
	On     bool
	People []store.Person
	of     map[int64]int64
	name   map[int64]string
}

func (h *Handler) loadOwners() (owners, error) {
	var o owners
	var err error
	if o.People, err = h.store.People(); err != nil {
		return o, err
	}
	o.On = len(o.People) > 1
	if o.of, err = h.store.AccountOwners(); err != nil {
		return o, err
	}
	o.name = map[int64]string{}
	for _, p := range o.People {
		o.name[p.ID] = p.Name
		if !p.Active {
			o.name[p.ID] += "（已停用）"
		}
	}
	return o, nil
}

// key 是筛选用的值：负责人的编号，没有负责人的是 -。
func (o owners) key(accountID int64) string {
	if id := o.of[accountID]; id != 0 {
		return strconv.FormatInt(id, 10)
	}
	return services.RegionBlank
}

// Active 是能分配给的人。
func (o owners) Active() []store.Person {
	var out []store.Person
	for _, p := range o.People {
		if p.Active {
			out = append(out, p)
		}
	}
	return out
}

// options 是筛选里能选的：启用的人，和停用了但还有客户的人，最后是没有负责人。
func (o owners) options(counts map[string]int, picked string) [][2]string {
	var out [][2]string
	for _, p := range o.People {
		k := strconv.FormatInt(p.ID, 10)
		if p.Active || counts[k] > 0 || k == picked {
			out = append(out, [2]string{k, o.name[p.ID]})
		}
	}
	return append(out, [2]string{services.RegionBlank, "没有负责人"})
}

// mineFirst 把筛选里自己那一项写成「我的客户」，放到最前。
func (l *customerList) mineFirst(userID int64) {
	key := fmt.Sprintf("%d:%d", dimOwner, userID)
	for _, g := range l.Groups {
		for i, o := range g.Options {
			if o.Key == key {
				copy(g.Options[1:i+1], g.Options[:i])
				o.Label = "我的客户"
				g.Options[0] = o
				return
			}
		}
	}
}

// ownerPanel 是客户详情里负责人那一项；只有一个用户时为空。
func (h *Handler) ownerPanel(accountID int64) gin.H {
	o, err := h.loadOwners()
	if err != nil {
		log.Printf("[Web] 读取负责人失败: %v", err)
	}
	if err != nil || !o.On {
		return nil
	}
	id := o.of[accountID]
	return gin.H{"ID": id, "Name": o.name[id], "People": o.Active()}
}

// SetCustomersOwner 改负责人（单家或批量）。user_id 为 0 是改成没有负责人。
func (h *Handler) SetCustomersOwner(c *gin.Context) {
	var req struct {
		AccountIDs []int64 `json:"account_ids"`
		UserID     *int64  `json:"user_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.AccountIDs) == 0 || req.UserID == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "先选店铺和负责人"})
		return
	}
	msg := "改成了没有负责人"
	if *req.UserID != 0 {
		u, err := h.auth.UserByID(c.Request.Context(), *req.UserID)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "选一个启用中的人"})
			return
		}
		msg = "分给了 " + u.Name
	}
	n, err := h.store.SetAccountsOwner(req.AccountIDs, *req.UserID)
	if err != nil {
		serverError(c, "改负责人", err)
		return
	}
	msg = fmt.Sprintf("%d 家%s", n, msg)
	_ = h.store.AddSystemLog("info", "customers", currentUser(c).Name+" 改负责人："+msg)
	c.JSON(http.StatusOK, gin.H{"message": msg, "updated": n})
}

// TransferUserCustomers 把一个人负责的客户都转给另一个启用中的人。
func (h *Handler) TransferUserCustomers(c *gin.Context) {
	var req struct {
		To int64 `json:"to"`
	}
	_ = c.ShouldBindJSON(&req)
	from := userParam(c)
	to, err := h.auth.UserByID(c.Request.Context(), req.To)
	if err != nil || req.To == from {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请选一个启用中的人来接手"})
		return
	}
	n, err := h.store.TransferAccounts(from, to.ID)
	if err != nil {
		serverError(c, "转交客户", err)
		return
	}
	h.auth.Audit(c.Request.Context(), "customers.transferred", currentUser(c).ID, from, clientOf(c), strconv.FormatInt(n, 10)+" 家转给 "+to.Name)
	c.JSON(http.StatusOK, gin.H{"message": strconv.FormatInt(n, 10) + " 家客户已转给 " + to.Name})
}
