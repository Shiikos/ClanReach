package store

import (
	"testing"
	"time"

	"clanreach/internal/models"
)

func TestMailPlanPromotionAndReplyMatching(t *testing.T) {
	s := newTestStore(t)
	for _, e := range []string{"anna@goldshop.com", "bob@hotmail.com", "carl@goldshop.com"} {
		if err := s.UpsertCustomer(&models.Customer{Email: e, StoreName: "Gold Shop"}); err != nil {
			t.Fatal(err)
		}
	}
	anna, _ := s.GetCustomerByEmailNormalized("anna@goldshop.com")
	for _, e := range []string{"bob@hotmail.com", "carl@goldshop.com"} {
		c, _ := s.GetCustomerByEmailNormalized(e)
		if c.AccountID != anna.AccountID {
			if err := s.MoveContactToAccount(c.ID, anna.AccountID); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := s.SetAccountMailRoles(anna.AccountID, "anna@goldshop.com", []string{"bob@hotmail.com", "carl@goldshop.com"}); err != nil {
		t.Fatal(err)
	}
	to, cc, err := s.MailPlan("anna@goldshop.com")
	if err != nil || to != "anna@goldshop.com" || len(cc) != 2 {
		t.Fatalf("plan: %q %v %v", to, cc, err)
	}
	// 关掉 carl 的抄送。
	carl, _ := s.GetCustomerByEmailNormalized("carl@goldshop.com")
	_ = s.SetContactCC(carl.ID, false)
	if _, cc, _ = s.MailPlan("anna@goldshop.com"); len(cc) != 1 || cc[0] != "bob@hotmail.com" {
		t.Fatalf("cc off not applied: %v", cc)
	}
	// TO 退订：bob 补上当 TO。
	if err := s.AddDoNotContact("anna@goldshop.com", "test"); err != nil {
		t.Fatal(err)
	}
	if to, _, _ = s.MailPlan("anna@goldshop.com"); to != "bob@hotmail.com" {
		t.Fatalf("promotion failed: %q", to)
	}

	// 抄送人回信，算这家店回复。
	cid, _ := s.CreateCampaign("C", "S", "<p>b</p>", false, "manual")
	if err := s.AddRecipient(cid, "anna@goldshop.com", "Anna", "tok-cc-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE recipients SET status = 'sent', sent_at = ? WHERE campaign_id = ?`, formatDateTimeUTC(time.Now().Add(-time.Hour)), cid); err != nil {
		t.Fatal(err)
	}
	rid, gotCID, ok, err := s.FindRecipientForReply("carl@goldshop.com", time.Now())
	if err != nil || !ok || gotCID != cid || rid == 0 {
		t.Fatalf("cc reply not matched: %v %v %v", ok, gotCID, err)
	}
	if n, _ := s.MarkRecipientReplied("carl@goldshop.com", time.Now()); n != 1 {
		t.Fatalf("store reply should stop followups, got %d", n)
	}
}
