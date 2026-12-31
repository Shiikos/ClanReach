package handlers

import (
	"fmt"
	"strings"
	"time"

	"clanreach/internal/services"
)

// commonZones 是设置页时区列表里排在前面的常用时区。
var commonZones = [][2]string{
	{"Asia/Shanghai", "北京时间"}, {"Asia/Hong_Kong", "香港"}, {"Asia/Taipei", "台北"}, {"Asia/Singapore", "新加坡"},
	{"Asia/Tokyo", "东京"}, {"Asia/Seoul", "首尔"}, {"Asia/Bangkok", "曼谷"}, {"Asia/Kolkata", "印度"}, {"Asia/Dubai", "迪拜"},
	{"Europe/London", "伦敦"}, {"Europe/Paris", "巴黎"}, {"Europe/Berlin", "柏林"}, {"Europe/Moscow", "莫斯科"},
	{"America/New_York", "纽约（美东）"}, {"America/Chicago", "芝加哥（美中）"}, {"America/Denver", "丹佛（美山地）"},
	{"America/Los_Angeles", "洛杉矶（美西）"}, {"America/Toronto", "多伦多"}, {"America/Sao_Paulo", "圣保罗"},
	{"Australia/Sydney", "悉尼"}, {"Pacific/Auckland", "奥克兰"}, {"UTC", "协调世界时"},
}

type zoneOption struct {
	Name, Label string
	Selected    bool
}

// zoneOptions 列出常用时区；当前用的不在里面就补上，保存别的设置时不会把它改掉。
func zoneOptions(current string, now time.Time) []zoneOption {
	if current = strings.TrimSpace(current); current == "" {
		current = services.DefaultTimezone
	}
	var out []zoneOption
	found := false
	add := func(name, zh string) {
		label := name
		if zh != "" {
			label = fmt.Sprintf("%s（%s）", zh, name)
		}
		if loc, err := time.LoadLocation(name); err == nil {
			label += " UTC" + now.In(loc).Format("-07:00")
		}
		out = append(out, zoneOption{name, label, name == current})
		found = found || name == current
	}
	for _, z := range commonZones {
		add(z[0], z[1])
	}
	if !found {
		add(current, "")
	}
	return out
}
