package handlers

import (
	"fmt"
	"sort"
	"strings"

	"clanreach/internal/models"
	"clanreach/internal/store"
)

// reviewRow 是复盘表里的一行：一个国家或一种店铺类型。
type reviewRow struct {
	Name    string
	Sent    int
	Read    int
	Replied int
	Rate    string
	Best    bool
}

type reviewTable struct {
	Rows []reviewRow
	Note string
}

// countryKey 把国家统一成中文名，空的记作「国家未知」。
func countryKey(c string) string { return countryCN(c) }

func buildReviewTable(stats []store.GroupStat, label func(string) string, unknown string) reviewTable {
	merged := map[string]*reviewRow{}
	for _, g := range stats {
		name := label(g.Key)
		if strings.TrimSpace(g.Key) == "" {
			name = unknown
		}
		r := merged[name]
		if r == nil {
			r = &reviewRow{Name: name}
			merged[name] = r
		}
		r.Sent += g.Sent
		r.Read += g.Read
		r.Replied += g.Replied
	}
	var rows []reviewRow
	for _, r := range merged {
		rows = append(rows, *r)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Sent != rows[j].Sent {
			return rows[i].Sent > rows[j].Sent
		}
		return rows[i].Name < rows[j].Name
	})
	if len(rows) > 7 {
		other := reviewRow{Name: "其他"}
		for _, r := range rows[6:] {
			other.Sent += r.Sent
			other.Read += r.Read
			other.Replied += r.Replied
		}
		rows = append(rows[:6], other)
	}
	best, bestRate := -1, -1.0
	for i := range rows {
		if rows[i].Sent > 0 {
			rate := float64(rows[i].Replied) / float64(rows[i].Sent)
			rows[i].Rate = fmt.Sprintf("%.1f%%", rate*100)
			// 发出至少 5 封、名字已知、有回复的里，回复率最高的标出来。
			if rows[i].Sent >= 5 && rows[i].Replied > 0 && rows[i].Name != unknown && rows[i].Name != "其他" && rate > bestRate {
				best, bestRate = i, rate
			}
		} else {
			rows[i].Rate = "—"
		}
	}
	t := reviewTable{Rows: rows}
	if best >= 0 {
		rows[best].Best = true
		t.Note = fmt.Sprintf("回得最多：%s（%s）", rows[best].Name, rows[best].Rate)
	}
	return t
}

func storeTypeLabel(t string) string { return t }

// reviewTables 返回按国家、按店铺类型的复盘表。ids 为空时统计全部轮次。
func (h *Handler) reviewTables(ids []int64) (reviewTable, reviewTable) {
	byC, byT, err := h.store.ReplyByCountryAndType(ids)
	if err != nil {
		return reviewTable{}, reviewTable{}
	}
	return buildReviewTable(byC, countryKey, "国家未知"), buildReviewTable(byT, storeTypeLabel, "类型未知")
}

func normCountryForScore(c string) string {
	if strings.TrimSpace(c) == "" {
		return ""
	}
	return countryCN(c)
}

// sortByLikelyReply 按以前的回复率把更可能回复的店排在前面。发出不到 30 封时样本太少，不排。
func (h *Handler) sortByLikelyReply(list []models.Customer) (bool, error) {
	p, err := h.store.NewReplyPredictor(normCountryForScore)
	if err != nil || p.Samples < 30 || len(list) < 2 {
		return false, err
	}
	score := make([]float64, len(list))
	for i, c := range list {
		score[i] = p.Score(c.Email, c.Country, normCountryForScore)
	}
	idx := make([]int, len(list))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return score[idx[a]] > score[idx[b]] })
	sorted := make([]models.Customer, len(list))
	for i, j := range idx {
		sorted[i] = list[j]
	}
	copy(list, sorted)
	return true, nil
}
