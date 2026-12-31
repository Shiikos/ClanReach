package handlers

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

// findStoreInfoFunc 方便测试替换。
var findStoreInfoFunc = services.FindStore

// canSearch 看有没有设置能用的搜索。
func (h *Handler) canSearch() bool {
	rs, err := h.resolveSettings()
	return err == nil && h.researchOptions(rs).CanSearch()
}

// FillStoreInfo 补全一家店：先看官网或邮箱域名的网站，没有就用店名、地址搜，核对得上才补店名、国家城市、店铺类型、Instagram；
// TO 是 info@ 这类公共邮箱、官网上又找到了个人邮箱时，把个人邮箱加进来当 TO，公共邮箱改成抄送。
func (h *Handler) FillStoreInfo(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "店铺不对"})
		return
	}
	h.health.RetryNow()
	filled, info, newTO, err := h.fillStoreInfo(id, true, false)
	if errors.Is(err, sql.ErrNoRows) {
		c.JSON(http.StatusNotFound, gin.H{"error": "找不到这家店"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if ce := info.TryLater; ce != nil {
		text := "官网暂时打不开"
		if ce.Service != "" {
			text = ce.Text()
		}
		c.JSON(http.StatusBadGateway, gin.H{"error": text + "，过一会儿再试"})
		return
	}
	resp := gin.H{"filled": filled, "info": info}
	if newTO != "" {
		resp["new_to"] = newTO
	}
	msg := "没找到新的信息"
	if len(filled) > 0 {
		msg = "补上了：" + strings.Join(filled, "、")
	} else if info.Note != "" {
		msg = info.Note + "，没补上"
	}
	resp["message"] = msg
	c.JSON(http.StatusOK, resp)
}

// fillStoreInfo 查一家店，把空着的信息补上；返回补了哪些，以及换上的 TO（没换为空）。
// 官网只是暂时打不开、搜索没成功时（info.TryLater、Unsettled）什么都不记，以后还会再查；
// giveUp 为真时，官网打不开照样记成查过了。searchNow 见 services.FindStore。
func (h *Handler) fillStoreInfo(id int64, searchNow, giveUp bool) (filled []string, info services.StoreInfo, newTO string, err error) {
	account, err := h.store.GetAccountByID(id)
	if err != nil {
		return nil, info, "", err
	}
	group, _ := h.store.AccountMailGroup(id)
	email := ""
	for _, m := range group {
		if m.Role == store.RolePrimary && !m.Removed {
			email = m.Email
		}
	}
	if email == "" {
		for _, m := range group {
			if !m.Removed {
				email = m.Email
				break
			}
		}
	}
	var opts services.CustomerResearchOptions
	if rs, err := h.resolveSettings(); err == nil {
		opts = h.researchOptions(rs)
		opts.Memo = &h.memo
	}
	info = findStoreInfoFunc(services.StoreClues{
		Name: account.DisplayName, Address: account.Address, State: account.State, Zip: account.ZipCode, Country: account.Country,
		Phone: account.Phone, Email: email, Website: account.Website,
	}, opts, searchNow)
	siteDown := info.TryLater != nil && info.TryLater.Kind == services.CallLater
	if info.Unsettled || (info.TryLater != nil && !(giveUp && siteDown)) {
		return nil, info, "", nil
	}
	filled, err = h.store.ApplyStoreInfo(id, store.StoreInfoPatch{
		Website: info.Website, StoreName: info.StoreName, Country: info.Country, City: info.City,
		StoreType: info.StoreType, Instagram: info.Instagram, Searched: !info.NoSearch,
	})
	if err != nil {
		return nil, info, "", err
	}
	// 公共邮箱换成个人邮箱。
	if email != "" && services.IsRoleAddress(email) && len(info.PersonalEmails) > 0 {
		pe := info.PersonalEmails[0]
		if _, err := h.store.GetContactByEmail(pe); err != nil {
			if ct, _, err := h.store.UpsertContactFields(pe, id, "", ""); err == nil {
				if h.store.SetContactAsTO(ct.ID) == nil {
					newTO = pe
					filled = append(filled, "个人邮箱 "+pe+"（设为 TO，"+email+" 改成抄送）")
				}
			}
		}
	}
	return filled, info, newTO, nil
}
