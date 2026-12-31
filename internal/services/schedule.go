package services

import (
	"fmt"
	"strings"
	"sync/atomic"
	"time"
)

// DefaultTimezone 是没设置时用的时区。
const DefaultTimezone = "Asia/Shanghai"

var scheduleZone atomic.Pointer[time.Location]

// SetScheduleTimezone 换系统时区（IANA 名字，例如 America/New_York），排期、日历和页面上的时间都按它。
func SetScheduleTimezone(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		name = DefaultTimezone
	}
	loc, err := time.LoadLocation(name)
	if err != nil || name == "Local" {
		return fmt.Errorf("不认识的时区 %q，要写成 Asia/Shanghai 这样的名字", name)
	}
	scheduleZone.Store(loc)
	return nil
}

// ScheduleLocation 返回系统时区。
func ScheduleLocation() *time.Location {
	if loc := scheduleZone.Load(); loc != nil {
		return loc
	}
	loc, err := time.LoadLocation(DefaultTimezone)
	if err != nil {
		return time.FixedZone("CST", 8*3600)
	}
	return loc
}

// ScheduleZoneLabel 是页面上写的时区名。
func ScheduleZoneLabel() string {
	if name := ScheduleLocation().String(); name != DefaultTimezone && name != "CST" {
		return name + " 时间"
	}
	return "北京时间"
}

func ParseScheduledAt(s string) (*time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	layouts := []string{
		"2006-01-02T15:04",
		"2006-01-02 15:04:05",
		time.RFC3339,
	}
	for _, layout := range layouts {
		if t, err := time.ParseInLocation(layout, s, ScheduleLocation()); err == nil && !t.IsZero() {
			return &t, nil
		}
	}
	return nil, fmt.Errorf("无效的发送时间格式")
}

func ValidateFutureSchedule(t *time.Time) error {
	if t == nil || t.IsZero() {
		return fmt.Errorf("请填写发送时间")
	}
	if !t.After(time.Now()) {
		return fmt.Errorf("发送时间必须晚于当前时间")
	}
	return nil
}
