package services

import "time"

const (
	STOLookbackMonths = 6
	// STOMinOpens 是算「习惯」至少要有的真实打开次数，只开过一次不算习惯。
	STOMinOpens = 2
	// STOLocalStartHour / STOLocalEndHour 是没有习惯时按对方当地时间发的窗口（工作日上午 9–11 点）。
	STOLocalStartHour = 9
	STOLocalEndHour   = 11
)

// STODefaultHour 是既没有打开习惯、也不知道对方在哪时的发送钟点：
// 固定取世界时 14:00（美国东部上午、欧洲下午），换算成系统时区。北京时间就是 22 点。
func STODefaultHour() int {
	now := time.Now().UTC()
	return time.Date(now.Year(), now.Month(), now.Day(), 14, 0, 0, 0, time.UTC).In(ScheduleLocation()).Hour()
}

// ComputeSTOHour returns the most common open hour in the schedule timezone (0-23).
// Defaults to STODefaultHour when there are fewer than STOMinOpens opens.
func ComputeSTOHour(openedAt []time.Time) int {
	if len(openedAt) < STOMinOpens {
		return STODefaultHour()
	}
	var counts [24]int
	for _, t := range openedAt {
		if t.IsZero() {
			continue
		}
		counts[t.In(ScheduleLocation()).Hour()]++
	}
	bestHour := STODefaultHour()
	bestCount := -1
	for h := 0; h < 24; h++ {
		if counts[h] > bestCount {
			bestCount = counts[h]
			bestHour = h
		}
	}
	if bestCount <= 0 {
		return STODefaultHour()
	}
	return bestHour
}

// STOScheduledAt picks the first whole hour at preferredHour within [start, start+24h) in CST.
func STOScheduledAt(start time.Time, preferredHour int) time.Time {
	start = start.In(ScheduleLocation())
	deadline := start.Add(24 * time.Hour)
	if preferredHour < 0 || preferredHour > 23 {
		preferredHour = STODefaultHour()
	}
	for _, hour := range []int{preferredHour, STODefaultHour()} {
		for day := 0; day < 2; day++ {
			d := start.AddDate(0, 0, day)
			candidate := time.Date(d.Year(), d.Month(), d.Day(), hour, 0, 0, 0, ScheduleLocation())
			if !candidate.Before(start) && candidate.Before(deadline) {
				return candidate
			}
		}
	}
	return start
}

// STOLookbackSince returns the earliest opened_at timestamp to include for STO.
func STOLookbackSince(now time.Time) time.Time {
	return now.AddDate(0, -STOLookbackMonths, 0)
}

// STOLocalWindow 返回按对方当地时间发送的时间段：从 start 起最早的一个工作日上午 9–11 点（当地时间）。
// start 已经在窗口里时从 start 开始，窗口只剩到 11 点的部分。返回窗口开始时间和长度。
func STOLocalWindow(start time.Time, loc *time.Location) (time.Time, time.Duration) {
	if loc == nil {
		loc = ScheduleLocation()
	}
	local := start.In(loc)
	for day := 0; day < 8; day++ {
		d := local.AddDate(0, 0, day)
		if wd := d.Weekday(); wd == time.Saturday || wd == time.Sunday {
			continue
		}
		open := time.Date(d.Year(), d.Month(), d.Day(), STOLocalStartHour, 0, 0, 0, loc)
		end := time.Date(d.Year(), d.Month(), d.Day(), STOLocalEndHour, 0, 0, 0, loc)
		if !start.Before(end) {
			continue
		}
		if start.After(open) {
			open = start
		}
		return open, end.Sub(open)
	}
	return start, time.Hour
}

// STOSpread 把同一时间段里的第 i 封（共 n 封）均匀错开，避免同一分钟一起发出。
func STOSpread(base time.Time, window time.Duration, i, n int) time.Time {
	if n <= 1 || window <= 0 || i <= 0 {
		return base
	}
	step := window / time.Duration(n)
	t := base.Add(step * time.Duration(i)).Truncate(time.Minute)
	if t.Before(base) {
		return base
	}
	return t
}
