package store

import (
	"testing"
	"time"

	"clanreach/internal/models"
)

func TestDoNotContactBlocksSendAndFollowup(t *testing.T) {
	s := newTestStore(t)
	cid, err := s.CreateCampaign("c", "s", "<p>x</p>", true, "manual")
	if err != nil {
		t.Fatal(err)
	}
	_ = s.AddRecipient(cid, "Stop@Shop.com", "", "tok1")
	_ = s.AddRecipient(cid, "ok@shop.com", "", "tok2")
	if err := s.AddDoNotContact(" stop@shop.com ", "test"); err != nil {
		t.Fatal(err)
	}
	pending, _ := s.GetPendingRecipients(cid)
	claimed := 0
	for _, r := range pending {
		ok, err := s.ClaimRecipientForSend(r.ID)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			claimed++
			if r.Email != "ok@shop.com" {
				t.Errorf("退订的邮箱不应被认领: %s", r.Email)
			}
			_ = s.MarkRecipientSent(r.ID)
		}
	}
	if claimed != 1 {
		t.Fatalf("应只认领 1 个，实际 %d", claimed)
	}

	// 外出：推迟后跟进暂时不发。
	_, _ = s.db.Exec(`UPDATE recipients SET sent_at = datetime('now', '-10 days')`)
	f := models.CampaignFollowup{ID: 1, CampaignID: cid, DelayDays: 3, Condition: "no_reply", Step: 1}
	_, _ = s.db.Exec(`INSERT INTO campaign_followups (id, campaign_id, delay_days, condition, subject, html_body) VALUES (1, ?, 3, 'no_reply', 's', 'b')`, cid)
	got, err := s.GetEligibleRecipientsForFollowup(f)
	if err != nil || len(got) != 1 {
		t.Fatalf("推迟前应有 1 人可跟进: %v %d", err, len(got))
	}
	if n, _ := s.PostponeFollowups("OK@shop.com", time.Now().Add(72*time.Hour)); n != 1 {
		t.Fatalf("应推迟 1 人，实际 %d", n)
	}
	if got, _ := s.GetEligibleRecipientsForFollowup(f); len(got) != 0 {
		t.Fatal("推迟期间不应跟进")
	}
	_, _ = s.db.Exec(`UPDATE recipients SET followup_not_before = datetime('now', '-1 hours')`)
	if got, _ := s.GetEligibleRecipientsForFollowup(f); len(got) != 1 {
		t.Fatal("过了推迟时间应恢复跟进")
	}
}
