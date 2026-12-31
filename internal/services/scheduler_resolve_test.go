package services

import (
	"errors"
	"testing"

	"clanreach/internal/models"
)

type noFollowups struct{ StoreInterface }

func (noFollowups) GetEligibleRecipientsForFollowup(models.CampaignFollowup) ([]models.Recipient, error) {
	return []models.Recipient{{ID: 1}}, nil
}
func (noFollowups) AddSystemLog(string, string, string) error { return nil }

func (noFollowups) GetActiveFollowups() ([]models.CampaignFollowup, error) {
	return []models.CampaignFollowup{{CampaignID: 1}}, nil
}

// 在设置页换了发信邮箱，下一轮跟进就要用新的，不用重启。
func TestFollowupsUseCurrentMailbox(t *testing.T) {
	host := "old.example.com"
	s := NewScheduler(noFollowups{}, &Mailer{Host: "startup.example.com"}, nil, "http://startup")
	s.Resolve = func(int64) (SendOptions, error) {
		return SendOptions{Mailer: &Mailer{Host: host}, BaseURL: "https://" + host, IntervalMs: 3000}, nil
	}
	// 只看设置有没有换，不真的发信。
	Hooks.MaySend = func(int64) error { return errors.New("测试不发信") }
	defer func() { Hooks.MaySend = nil }()
	for _, h := range []string{"old.example.com", "new.example.com"} {
		host = h
		s.processFollowups()
		if s.Mailer.Host != h || s.BaseURL != "https://"+h || s.SendIntervalMs != 3000 {
			t.Fatalf("还在用旧设置：%q %q %d", s.Mailer.Host, s.BaseURL, s.SendIntervalMs)
		}
	}
}
