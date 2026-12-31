package services

import (
	"testing"
	"time"
)

func TestParseScheduledAt(t *testing.T) {
	tm, err := ParseScheduledAt("2026-12-01T10:30")
	if err != nil {
		t.Fatalf("ParseScheduledAt: %v", err)
	}
	if tm == nil || tm.IsZero() {
		t.Fatal("expected parsed time")
	}
	if tm.Hour() != 10 || tm.Minute() != 30 {
		t.Fatalf("unexpected time: %v", tm)
	}
}

func TestValidateFutureSchedule(t *testing.T) {
	past := time.Now().Add(-time.Hour)
	if err := ValidateFutureSchedule(&past); err == nil {
		t.Fatal("expected error for past time")
	}

	future := time.Now().Add(time.Hour)
	if err := ValidateFutureSchedule(&future); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}
