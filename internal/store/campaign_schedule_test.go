package store

import (
	"testing"
	"time"
)

func TestCreateCampaignWithSchedule(t *testing.T) {
	st := newTestStore(t)

	future := time.Now().Add(2 * time.Hour)
	id, err := st.CreateCampaignWithSchedule("排期活动", "主题", "<p>正文</p>", false, "manual", "scheduled", &future)
	if err != nil {
		t.Fatalf("CreateCampaignWithSchedule: %v", err)
	}

	c, err := st.GetCampaign(id)
	if err != nil {
		t.Fatalf("GetCampaign: %v", err)
	}
	if c.Status != "scheduled" {
		t.Fatalf("expected scheduled, got %s", c.Status)
	}
	if c.ScheduledAt == nil {
		t.Fatal("expected scheduled_at to be set")
	}
}

func TestGetDueScheduledCampaigns(t *testing.T) {
	st := newTestStore(t)

	past := time.Now().Add(-1 * time.Hour)
	id, err := st.CreateCampaignWithSchedule("到期活动", "主题", "<p>正文</p>", false, "manual", "scheduled", &past)
	if err != nil {
		t.Fatalf("CreateCampaignWithSchedule: %v", err)
	}

	due, err := st.GetDueScheduledCampaigns()
	if err != nil {
		t.Fatalf("GetDueScheduledCampaigns: %v", err)
	}
	if len(due) != 1 || due[0].ID != id {
		t.Fatalf("expected one due campaign id %d, got %+v", id, due)
	}
}

func TestClaimScheduledCampaign(t *testing.T) {
	st := newTestStore(t)

	past := time.Now().Add(-30 * time.Minute)
	id, err := st.CreateCampaignWithSchedule("待认领", "主题", "<p>正文</p>", false, "manual", "scheduled", &past)
	if err != nil {
		t.Fatalf("CreateCampaignWithSchedule: %v", err)
	}

	claimed, err := st.ClaimScheduledCampaign(id)
	if err != nil {
		t.Fatalf("ClaimScheduledCampaign: %v", err)
	}
	if !claimed {
		t.Fatal("expected campaign to be claimed")
	}

	c, err := st.GetCampaign(id)
	if err != nil {
		t.Fatalf("GetCampaign: %v", err)
	}
	if c.Status != "sending" {
		t.Fatalf("expected sending after claim, got %s", c.Status)
	}
	if c.ScheduledAt != nil {
		t.Fatal("scheduled_at should be cleared after claim")
	}

	claimedAgain, err := st.ClaimScheduledCampaign(id)
	if err != nil {
		t.Fatalf("ClaimScheduledCampaign again: %v", err)
	}
	if claimedAgain {
		t.Fatal("should not claim again")
	}
}

func TestSetAndClearCampaignSchedule(t *testing.T) {
	st := newTestStore(t)

	id, err := st.CreateCampaign("草稿", "主题", "<p>正文</p>", false, "manual")
	if err != nil {
		t.Fatalf("CreateCampaign: %v", err)
	}

	future := time.Now().Add(3 * time.Hour)
	if err := st.SetCampaignSchedule(id, future); err != nil {
		t.Fatalf("SetCampaignSchedule: %v", err)
	}

	c, err := st.GetCampaign(id)
	if err != nil {
		t.Fatalf("GetCampaign: %v", err)
	}
	if c.Status != "scheduled" || c.ScheduledAt == nil {
		t.Fatalf("unexpected campaign after schedule: %+v", c)
	}

	if err := st.ClearCampaignSchedule(id); err != nil {
		t.Fatalf("ClearCampaignSchedule: %v", err)
	}

	c, err = st.GetCampaign(id)
	if err != nil {
		t.Fatalf("GetCampaign: %v", err)
	}
	if c.Status != "draft" || c.ScheduledAt != nil {
		t.Fatalf("unexpected campaign after clear: %+v", c)
	}
}
