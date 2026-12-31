package services

import (
	"testing"
	"time"
)

func TestComputeSTOHour_Default(t *testing.T) {
	if got := ComputeSTOHour(nil); got != STODefaultHour() {
		t.Fatalf("got %d", got)
	}
}

func TestComputeSTOHour_Mode(t *testing.T) {
	loc := ScheduleLocation()
	var opens []time.Time
	for i := 0; i < 5; i++ {
		opens = append(opens, time.Date(2026, 1, 10, 14, i, 0, 0, loc))
	}
	opens = append(opens, time.Date(2026, 1, 11, 9, 0, 0, 0, loc))
	if got := ComputeSTOHour(opens); got != 14 {
		t.Fatalf("expected 14, got %d", got)
	}
}

func TestSTOScheduledAt_SameDay(t *testing.T) {
	loc := ScheduleLocation()
	start := time.Date(2026, 7, 5, 10, 30, 0, 0, loc)
	got := STOScheduledAt(start, 14)
	want := time.Date(2026, 7, 5, 14, 0, 0, 0, loc)
	if !got.Equal(want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestSTOScheduledAt_NextDay(t *testing.T) {
	loc := ScheduleLocation()
	start := time.Date(2026, 7, 5, 23, 0, 0, 0, loc)
	got := STOScheduledAt(start, 9)
	want := time.Date(2026, 7, 6, 9, 0, 0, 0, loc)
	if !got.Equal(want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestSTOScheduledAt_DefaultHourFallback(t *testing.T) {
	loc := ScheduleLocation()
	start := time.Date(2026, 7, 5, 21, 0, 0, 0, loc)
	got := STOScheduledAt(start, 8)
	want := time.Date(2026, 7, 6, 8, 0, 0, 0, loc)
	if !got.Equal(want) {
		t.Fatalf("got %v want %v", got, want)
	}
}
