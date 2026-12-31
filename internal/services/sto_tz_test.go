package services

import (
	"testing"
	"time"
)

func TestGuessTimezone(t *testing.T) {
	cases := []struct{ country, state, addr, want string }{
		{"USA", "FL", "", "America/New_York"},
		{"US", "Miami", "", "America/New_York"},
		{"United States", "California", "", "America/Los_Angeles"},
		{"USA", "", "123 Main St, Austin, TX 78701", "America/Chicago"},
		{"USA", "", "", "America/Chicago"},
		{"", "WA", "", "America/Los_Angeles"},
		{"United Kingdom", "", "", "Europe/London"},
		{"Canada", "BC", "", "America/Vancouver"},
		{"Australia", "", "", "Australia/Sydney"},
		{"", "", "", ""},
		{"Atlantis", "", "", ""},
	}
	for _, c := range cases {
		loc := GuessTimezone(c.country, c.state, c.addr)
		got := ""
		if loc != nil {
			got = loc.String()
		}
		if got != c.want {
			t.Errorf("%q/%q/%q: got %q want %q", c.country, c.state, c.addr, got, c.want)
		}
	}
}

func TestSTOLocalWindow(t *testing.T) {
	ny, _ := time.LoadLocation("America/New_York")
	// 周三北京时间 10:00 = 纽约周二 21:00 → 纽约周三 9:00 开始，2 小时。
	start := time.Date(2026, 12, 16, 10, 0, 0, 0, ScheduleLocation())
	base, win := STOLocalWindow(start, ny)
	if want := time.Date(2026, 12, 16, 9, 0, 0, 0, ny); !base.Equal(want) || win != 2*time.Hour {
		t.Fatalf("got %v %v", base.In(ny), win)
	}
	// 纽约周五 12:00 开始 → 下周一 9:00。
	start = time.Date(2026, 12, 18, 12, 0, 0, 0, ny)
	base, _ = STOLocalWindow(start, ny)
	if want := time.Date(2026, 12, 21, 9, 0, 0, 0, ny); !base.Equal(want) {
		t.Fatalf("weekend: got %v", base.In(ny))
	}
	// 已经在窗口里：从开始时间起，到 11 点为止。
	start = time.Date(2026, 12, 16, 10, 30, 0, 0, ny)
	base, win = STOLocalWindow(start, ny)
	if !base.Equal(start) || win != 30*time.Minute {
		t.Fatalf("inside: got %v %v", base.In(ny), win)
	}
}

func TestSTOSpread(t *testing.T) {
	base := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	if got := STOSpread(base, 2*time.Hour, 0, 4); !got.Equal(base) {
		t.Fatal(got)
	}
	if got := STOSpread(base, 2*time.Hour, 3, 4); !got.Equal(base.Add(90 * time.Minute)) {
		t.Fatal(got)
	}
}

func TestComputeSTOHour_OneOpenIsNotHabit(t *testing.T) {
	one := []time.Time{time.Date(2026, 1, 10, 3, 0, 0, 0, ScheduleLocation())}
	if got := ComputeSTOHour(one); got != STODefaultHour() {
		t.Fatalf("got %d", got)
	}
}
