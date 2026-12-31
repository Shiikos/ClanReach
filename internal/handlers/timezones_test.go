package handlers

import (
	"testing"
	"time"
)

func TestZoneOptionsKeepCurrent(t *testing.T) {
	pick := func(cur string) (sel []string, n int) {
		for _, z := range zoneOptions(cur, time.Now()) {
			n++
			if z.Selected {
				sel = append(sel, z.Name)
			}
		}
		return
	}
	for cur, want := range map[string]string{"": "Asia/Shanghai", "America/New_York": "America/New_York", "Africa/Cairo": "Africa/Cairo"} {
		if sel, _ := pick(cur); len(sel) != 1 || sel[0] != want {
			t.Errorf("时区 %q 选中了 %v，应为 %s", cur, sel, want)
		}
	}
}
