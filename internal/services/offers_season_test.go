package services

import (
	"strings"
	"testing"
	"time"
)

func TestParseAndDetectOffers(t *testing.T) {
	offers := ParseOffers(DefaultOfferLibrary + "\n坏行没有冒号\n样品：重复的会被忽略")
	if len(offers) != 3 {
		t.Fatalf("应解析出 3 条，实际 %d", len(offers))
	}
	body := "<p>Hi there,</p><p>Our minimum order is low, so you can start with a&nbsp;small test order.</p>"
	if got := DetectOffer(body, offers); got != "低起订量" {
		t.Fatalf("应识别出低起订量，实际 %q", got)
	}
	if got := DetectOffer("<p>nothing</p>", offers); got != "" {
		t.Fatalf("没用诱饵应返回空，实际 %q", got)
	}
}

func TestSeasonTip(t *testing.T) {
	loc := ScheduleLocation()
	// 12 月中旬：情人节采购窗口（2/14 往前 70 天）已开始。
	tip := SeasonTip(time.Date(2026, 12, 15, 10, 0, 0, 0, loc))
	if !strings.Contains(tip, "情人节") {
		t.Fatalf("12 月中旬应提醒情人节，实际 %q", tip)
	}
	items := UpcomingSeasons(time.Date(2026, 12, 15, 10, 0, 0, 0, loc), 4)
	if len(items) != 4 || items[0].Status != "now" {
		t.Fatalf("日历第一项应是正在采购: %+v", items)
	}
	for i := 1; i < len(items); i++ {
		if items[i].WindowStart.Before(items[i-1].WindowStart) {
			t.Fatal("日历应按窗口开始排序")
		}
	}
}
