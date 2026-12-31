package handlers

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

type statBar struct {
	ID    int64
	Name  string
	N     int // 回复家数
	Read  int // 已读人数
	Sent  int
	Width int // 按已读人数画
	Rate  string
}

type statCount struct {
	Name string
	N    int
}

type ispRow struct {
	Name    string
	Sent    int
	Bounced int
	Replied int
	Health  string
	Cls     string
}

// ShowAnalytics 是统计页：上面一块可以直接存成图片发给别人，下面是自己看的明细。
func (h *Handler) ShowAnalytics(c *gin.Context) {
	rounds, err := h.buildRounds()
	if err != nil {
		c.String(http.StatusInternalServerError, "加载统计失败: %v", err)
		return
	}
	var sentRounds []roundRow
	for _, r := range rounds {
		if r.Sent > 0 || r.Bounced > 0 {
			sentRounds = append(sentRounds, r)
		}
	}
	rng := c.DefaultQuery("range", "year")
	now := time.Now().In(zone())
	yearStart := time.Date(now.Year(), 1, 1, 0, 0, 0, 0, zone())

	var picked []roundRow
	var title string
	var since time.Time
	var cur *roundRow
	if rng == "round" {
		id, _ := strconv.ParseInt(c.Query("id"), 10, 64)
		for i := range sentRounds {
			if (id == 0 && cur == nil) || sentRounds[i].ID == id {
				cur = &sentRounds[i]
			}
		}
		if cur != nil {
			picked = []roundRow{*cur}
			title = cur.Name
		} else {
			title = "还没有发出过的轮次"
		}
	} else {
		rng = "year"
		since = yearStart
		for _, r := range sentRounds {
			if !r.SentAt.IsZero() && !r.SentAt.Before(yearStart) {
				picked = append(picked, r)
			}
		}
		title = fmt.Sprintf("%d 年，共 %d 轮", now.Year(), len(picked))
	}
	ids := make([]int64, 0, len(picked))
	sent, read := 0, 0
	for _, r := range picked {
		ids = append(ids, r.ID)
		sent += r.Sent
		read += r.Read
	}
	var stores []struct {
		Name, Meta string
	}
	countries := map[string]int{}
	replied := 0
	if len(ids) > 0 {
		list, _ := h.store.RepliedStores(ids, time.Time{})
		replied = len(list)
		for _, s := range list {
			cn := countryCN(s.Country)
			countries[cn]++
			if len(stores) < 11 {
				meta := cn
				if rng == "year" && s.Campaign != "" {
					meta += " · " + s.Campaign
				}
				stores = append(stores, struct{ Name, Meta string }{s.Name, meta})
			}
		}
	}
	more := replied - len(stores)
	sales, err := h.store.ForwardedStoreCount(ids)
	if err != nil {
		c.String(http.StatusInternalServerError, "加载统计失败: %v", err)
		return
	}

	// 每一轮回复了几家（最多 6 轮，时间从早到晚）。
	var bars []statBar
	maxN := 1
	src := picked
	if rng == "round" {
		src = picked
	}
	for i := len(src) - 1; i >= 0 && len(bars) < 6; i-- {
		r := src[i]
		bars = append(bars, statBar{ID: r.ID, Name: r.Name, N: r.Replied, Read: r.Read, Sent: r.Sent, Rate: r.ReadRate})
		if r.Read > maxN {
			maxN = r.Read
		}
	}
	for i := range bars {
		bars[i].Width = bars[i].Read * 100 / maxN
		if bars[i].Read > 0 && bars[i].Width < 3 {
			bars[i].Width = 3
		}
	}
	var cs []statCount
	for k, v := range countries {
		cs = append(cs, statCount{k, v})
	}
	sort.Slice(cs, func(i, j int) bool {
		if cs[i].N != cs[j].N {
			return cs[i].N > cs[j].N
		}
		return cs[i].Name < cs[j].Name
	})
	if len(cs) > 5 {
		other := 0
		for _, x := range cs[4:] {
			other += x.N
		}
		cs = append(cs[:4], statCount{"其他", other})
	}

	var isps []ispRow
	if len(ids) > 0 {
		hs, _ := h.store.ProviderHealthStats(ids, time.Time{})
		for _, p := range hs {
			row := ispRow{Name: providerCN(p.Provider), Sent: p.Sent, Bounced: p.Bounced, Replied: p.Replied, Health: "正常", Cls: "tag-ok"}
			if p.Sent >= 5 {
				rate := float64(p.Bounced) / float64(p.Sent)
				switch {
				case rate >= 0.15:
					row.Health, row.Cls = "有问题", "tag-bad"
				case rate >= 0.06:
					row.Health, row.Cls = "注意", "tag-warn"
				}
			}
			isps = append(isps, row)
		}
	}

	byCountry, byType := h.reviewTables(ids)
	rate, readRate := "—", "—"
	if sent > 0 {
		rate = fmt.Sprintf("%.1f%%", float64(replied)*100/float64(sent))
		readRate = fmt.Sprintf("%.1f%%", float64(read)*100/float64(sent))
	}
	rs, _ := h.mySettings(c)
	brand := ""
	if rs != nil {
		brand = firstNonBlank(rs.SenderName)
	}
	h.page(c, http.StatusOK, "analytics.html", gin.H{
		"Title":     "统计",
		"Range":     rng,
		"Cur":       cur,
		"Rounds":    sentRounds,
		"Head":      title,
		"Replied":   replied,
		"Sales":     sales,
		"Sent":      sent,
		"Rate":      rate,
		"Read":      read,
		"ReadRate":  readRate,
		"Bars":      bars,
		"Countries": cs,
		"Stores":    stores,
		"More":      more,
		"ISPs":      isps,
		"ByCountry": byCountry,
		"ByType":    byType,
		"Compare":   sentRounds,
		"Brand":     brand,
		"Today":     now.Format("2006-01-02"),
		"Since":     since,
	})
}

var countryNames = map[string]string{
	"usa": "美国", "us": "美国", "united states": "美国", "united states of america": "美国", "america": "美国",
	"uk": "英国", "gb": "英国", "united kingdom": "英国", "england": "英国", "great britain": "英国",
	"italy": "意大利", "it": "意大利", "germany": "德国", "de": "德国", "france": "法国", "fr": "法国",
	"spain": "西班牙", "es": "西班牙", "canada": "加拿大", "ca": "加拿大", "australia": "澳大利亚", "au": "澳大利亚",
	"netherlands": "荷兰", "nl": "荷兰", "switzerland": "瑞士", "ch": "瑞士", "japan": "日本", "jp": "日本",
	"ireland": "爱尔兰", "belgium": "比利时", "austria": "奥地利", "sweden": "瑞典", "denmark": "丹麦", "norway": "挪威",
	"new zealand": "新西兰", "singapore": "新加坡", "uae": "阿联酋", "united arab emirates": "阿联酋", "mexico": "墨西哥",
	"portugal": "葡萄牙", "poland": "波兰", "greece": "希腊", "israel": "以色列", "south africa": "南非",
}

func countryCN(c string) string {
	c = strings.TrimSpace(c)
	if c == "" {
		return "国家未知"
	}
	if v, ok := countryNames[strings.ToLower(c)]; ok {
		return v
	}
	return c
}

func providerCN(p string) string {
	switch strings.ToLower(p) {
	case "gmail", "google", "google workspace":
		return "Gmail / Google Workspace"
	case "outlook", "microsoft", "microsoft 365", "office365", "hotmail":
		return "Outlook / Microsoft 365"
	case "yahoo", "aol":
		return "Yahoo / AOL"
	case "", "other", "unknown":
		return "其他"
	case "self-hosted", "custom", "selfhosted":
		return "自建 / 主机商邮箱"
	}
	return p
}
