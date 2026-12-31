package store

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	"clanreach/internal/db"
	"clanreach/internal/models"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	conn, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { conn.Close() })
	return New(conn)
}

func TestUpdateCampaign(t *testing.T) {
	st := newTestStore(t)

	id, err := st.CreateCampaign("原始名称", "原始主题", "<p>原始正文</p>", false, "manual")
	if err != nil {
		t.Fatalf("CreateCampaign: %v", err)
	}
	if err := st.AddRecipient(id, "a@example.com", "Alice", "token-a"); err != nil {
		t.Fatalf("AddRecipient: %v", err)
	}

	if err := st.UpdateCampaign(id, "新名称", "新主题", "<p>新正文</p>", true); err != nil {
		t.Fatalf("UpdateCampaign: %v", err)
	}

	c, err := st.GetCampaign(id)
	if err != nil {
		t.Fatalf("GetCampaign: %v", err)
	}
	if c.Name != "新名称" || c.Subject != "新主题" || c.HTMLBody != "<p>新正文</p>" || !c.AutoFollowup {
		t.Fatalf("unexpected campaign: %+v", c)
	}

	if err := st.UpdateCampaign(9999, "x", "y", "z", false); err != sql.ErrNoRows {
		t.Fatalf("expected ErrNoRows, got %v", err)
	}
}

func TestDeleteCampaign(t *testing.T) {
	st := newTestStore(t)

	id, err := st.CreateCampaign("待删除", "主题", "<p>正文</p>", false, "manual")
	if err != nil {
		t.Fatalf("CreateCampaign: %v", err)
	}
	if err := st.AddRecipient(id, "b@example.com", "Bob", "token-b"); err != nil {
		t.Fatalf("AddRecipient: %v", err)
	}

	recipients, _ := st.ListRecipients(id)
	if len(recipients) != 1 {
		t.Fatalf("expected 1 recipient")
	}
	_, _ = st.RecordRead(recipients[0].ID, "127.0.0.1", "test")

	if err := st.DeleteCampaign(id); err != nil {
		t.Fatalf("DeleteCampaign: %v", err)
	}

	if _, err := st.GetCampaign(id); err == nil {
		t.Fatal("campaign should be deleted")
	}
	recipients, _ = st.ListRecipients(id)
	if len(recipients) != 0 {
		t.Fatalf("recipients should be deleted, got %d", len(recipients))
	}
}

func TestDeleteCampaignSendingBlocked(t *testing.T) {
	st := newTestStore(t)

	id, err := st.CreateCampaign("发送中", "主题", "<p>正文</p>", false, "manual")
	if err != nil {
		t.Fatalf("CreateCampaign: %v", err)
	}
	if err := st.UpdateCampaignStatus(id, "sending"); err != nil {
		t.Fatalf("UpdateCampaignStatus: %v", err)
	}

	err = st.DeleteCampaign(id)
	if !errors.Is(err, ErrCampaignSending) {
		t.Fatalf("expected ErrCampaignSending, got %v", err)
	}
}

func TestParseDateTime(t *testing.T) {
	tests := []struct {
		input string
		ok    bool
	}{
		{"2026-05-30 01:14:17", true},
		{"2026-05-30T01:14:17Z", true},
		{"2026-05-30T01:14:17+08:00", true},
		{"", false},
		{"invalid", false},
	}
	for _, tt := range tests {
		_, ok := parseDateTime(tt.input)
		if ok != tt.ok {
			t.Errorf("parseDateTime(%q) ok=%v, want %v", tt.input, ok, tt.ok)
		}
	}
}

func TestParseDateTimeRFC3339Value(t *testing.T) {
	tm, ok := parseDateTime("2026-05-30T01:14:17Z")
	if !ok {
		t.Fatal("expected ok")
	}
	if tm.UTC().Format("2006-01-02 15:04:05") != "2026-05-30 01:14:17" {
		t.Fatalf("unexpected time: %v", tm)
	}
}

func TestFormatDateTimeUTC(t *testing.T) {
	tm := time.Date(2026, 5, 30, 9, 14, 17, 0, time.FixedZone("CST", 8*3600))
	got := formatDateTimeUTC(tm)
	if got != "2026-05-30 01:14:17" {
		t.Fatalf("formatDateTimeUTC = %q", got)
	}
}

func TestListAIOutreachCampaigns(t *testing.T) {
	st := newTestStore(t)

	if err := st.UpsertCustomer(&models.Customer{
		Email:     "ai@example.com",
		StoreName: "AI Store",
	}); err != nil {
		t.Fatal(err)
	}
	cust, err := st.GetCustomerByEmail("ai@example.com")
	if err != nil {
		t.Fatal(err)
	}

	manualID, err := st.CreateCampaign("Manual Campaign", "Subj", "<p>body</p>", false, "manual")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddRecipient(manualID, "other@example.com", "Other", "token-manual-1"); err != nil {
		t.Fatalf("AddRecipient manual: %v", err)
	}

	aiID, err := st.CreateCampaign("AI 开发 - AI Store (0604)", "Hello", "<p>hi</p>", false, "ai_outreach")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddRecipient(aiID, cust.Email, cust.StoreName, "token-ai-1"); err != nil {
		t.Fatalf("AddRecipient ai: %v", err)
	}

	recipients, err := st.ListRecipients(aiID)
	if err != nil {
		t.Fatalf("ListRecipients: %v", err)
	}
	if len(recipients) != 1 {
		t.Fatalf("expected 1 recipient from ListRecipients, got %d", len(recipients))
	}
	if _, err := st.GetCampaignStats(aiID); err != nil {
		t.Fatalf("GetCampaignStats: %v", err)
	}

	rows, err := st.ListAIOutreachCampaigns(10)
	if err != nil {
		t.Fatalf("ListAIOutreachCampaigns: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("expected 1 ai outreach row, got %d", len(rows))
	}
	if rows[0].CampaignID != aiID {
		t.Fatalf("expected campaign id %d, got %d", aiID, rows[0].CampaignID)
	}
	if rows[0].Email != cust.Email || rows[0].StoreName != cust.StoreName {
		t.Fatalf("unexpected customer fields: %+v", rows[0])
	}
	if rows[0].CustomerID != cust.ID {
		t.Fatalf("expected customer id %d, got %d", cust.ID, rows[0].CustomerID)
	}
}

func TestRecipientPersonalizedBody(t *testing.T) {
	st := newTestStore(t)

	id, err := st.CreateCampaign("AI 活动", "Fixed Subject", "<p>placeholder</p>", false, models.CampaignSourceAIPersonalized)
	if err != nil {
		t.Fatalf("CreateCampaign: %v", err)
	}
	if err := st.AddRecipientForAI(id, "shop@example.com", "Sam", "https://shop.example.com", "tok-ai"); err != nil {
		t.Fatalf("AddRecipientForAI: %v", err)
	}

	recipients, err := st.ListRecipients(id)
	if err != nil {
		t.Fatalf("ListRecipients: %v", err)
	}
	if len(recipients) != 1 {
		t.Fatalf("expected 1 recipient")
	}
	r := recipients[0]
	if r.GenStatus != models.GenStatusPending {
		t.Fatalf("expected pending gen_status, got %q", r.GenStatus)
	}
	if r.Website != "https://shop.example.com" {
		t.Fatalf("website = %q", r.Website)
	}

	if err := st.UpdateRecipientGeneratedContent(r.ID, "Hello Sam", "<p>Hello Sam</p>", models.GenStatusReady); err != nil {
		t.Fatalf("UpdateRecipientGeneratedContent: %v", err)
	}

	recipients, err = st.ListRecipients(id)
	if err != nil {
		t.Fatalf("ListRecipients after update: %v", err)
	}
	if recipients[0].Subject != "Hello Sam" || recipients[0].HTMLBody != "<p>Hello Sam</p>" || recipients[0].GenStatus != models.GenStatusReady {
		t.Fatalf("unexpected recipient after update: %+v", recipients[0])
	}

	pending, ready, failed, skipped, err := st.CountRecipientGenStats(id)
	if err != nil {
		t.Fatalf("CountRecipientGenStats: %v", err)
	}
	if pending != 0 || ready != 1 || failed != 0 || skipped != 0 {
		t.Fatalf("stats pending=%d ready=%d failed=%d skipped=%d", pending, ready, failed, skipped)
	}
}
