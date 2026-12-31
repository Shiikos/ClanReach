package services

import (
	"fmt"
	"time"
)

// SeasonTip 返回现在最该提醒的一个采购季：正在采购窗口里、或者 3 周内就要开始的。没有返回空。
func SeasonTip(now time.Time) string {
	now = now.In(ScheduleLocation())
	for _, add := range []int{0, 1} {
		for _, s := range CurrentIndustry().Seasons {
			peak := time.Date(now.Year()+add, s.Month, s.Day, 0, 0, 0, 0, now.Location())
			start := peak.AddDate(0, 0, -s.LeadDays)
			end := peak.AddDate(0, 0, -21) // 离高峰不到 3 周，门店多半已经订完货
			switch {
			case !now.Before(start) && now.Before(end):
				return fmt.Sprintf("现在是%s的采购窗口（高峰在 %d月%d日），门店正在定货，%s。建议这周内发出。", s.Name, int(s.Month), s.Day, s.Pitch)
			case now.Before(start) && start.Sub(now) <= 21*24*time.Hour:
				return fmt.Sprintf("%s的采购窗口 %d月%d日左右开始（高峰在 %d月%d日），%s。可以提前准备内容。", s.Name, int(start.Month()), start.Day(), int(s.Month), s.Day, s.Pitch)
			}
		}
	}
	return ""
}

// UpcomingSeasons 返回从现在起 12 个月内的采购季，按采购窗口开始时间排序，给首页日历用。
type SeasonItem struct {
	Name, Pitch string
	WindowStart time.Time
	Peak        time.Time
	Status      string // now 正在采购、soon 快开始、later 以后
}

func UpcomingSeasons(now time.Time, n int) []SeasonItem {
	now = now.In(ScheduleLocation())
	var items []SeasonItem
	for _, add := range []int{0, 1} {
		for _, s := range CurrentIndustry().Seasons {
			peak := time.Date(now.Year()+add, s.Month, s.Day, 0, 0, 0, 0, now.Location())
			start := peak.AddDate(0, 0, -s.LeadDays)
			end := peak.AddDate(0, 0, -21)
			if !now.Before(end) {
				continue
			}
			st := "later"
			if !now.Before(start) {
				st = "now"
			} else if start.Sub(now) <= 30*24*time.Hour {
				st = "soon"
			}
			items = append(items, SeasonItem{Name: s.Name, Pitch: s.Pitch, WindowStart: start, Peak: peak, Status: st})
		}
	}
	// 按窗口开始排序（数量很少，插入排序即可）
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && items[j].WindowStart.Before(items[j-1].WindowStart); j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
	if len(items) > n {
		items = items[:n]
	}
	return items
}
