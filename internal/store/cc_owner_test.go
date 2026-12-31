package store

import (
	"testing"
	"time"

	"clanreach/internal/models"
)

// 一轮里同一家店的 TO 和抄送人都被选进来时，只由一行发这家店的信。
func TestSameStoreOwnerOneMailPerStore(t *testing.T) {
	s := newTestStore(t)
	for _, c := range []models.Customer{
		{Email: "doug@ringco.test", ManagerName: "Doug", StoreName: "Ring Co"},
		{Email: "lena@ringco.test", ManagerName: "Lena", StoreName: "Ring Co"},
	} {
		c := c
		if err := s.UpsertCustomer(&c); err != nil {
			t.Fatal(err)
		}
	}
	doug, _ := s.GetCustomerByEmailNormalized("doug@ringco.test")
	les, _ := s.GetCustomerByEmailNormalized("lena@ringco.test")
	if les.AccountID != doug.AccountID {
		if err := s.MoveContactToAccount(les.ID, doug.AccountID); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetAccountMailRoles(doug.AccountID, "doug@ringco.test", []string{"lena@ringco.test"}); err != nil {
		t.Fatal(err)
	}
	if n := s.ContactNameForEmail("DOUG@ringco.test"); n != "Doug" {
		t.Fatalf("name: %q", n)
	}

	cid, _ := s.CreateCampaign("C", "S", "<p>Hi {名字},</p>", false, "manual")
	_ = s.AddRecipient(cid, "lena@ringco.test", "Lena", "tok-l")
	_ = s.AddRecipient(cid, "doug@ringco.test", "Doug", "tok-d")
	var lesID, dougID int64
	_ = s.db.QueryRow(`SELECT id FROM recipients WHERE email = 'lena@ringco.test'`).Scan(&lesID)
	_ = s.db.QueryRow(`SELECT id FROM recipients WHERE email = 'doug@ringco.test'`).Scan(&dougID)

	// 抄送人那一行先轮到：Doug 那一行还在等着发，所以抄送人这行不发。
	if o, _ := s.SameStoreFirstMailOwner(cid, lesID, "lena@ringco.test", "doug@ringco.test"); o != dougID {
		t.Fatalf("lesile row should defer to doug row, got %d", o)
	}
	// Doug 那一行自己发。
	if o, _ := s.SameStoreFirstMailOwner(cid, dougID, "doug@ringco.test", "doug@ringco.test"); o != 0 {
		t.Fatalf("doug row should send, got owner %d", o)
	}
	_ = s.MarkRecipientSkipped(lesID, "same store")

	// Doug 那一行已经发了；再有一行改投给 Doug 的也不发。
	now := formatDateTimeUTC(time.Now().Add(-8 * 24 * time.Hour))
	if _, err := s.db.Exec(`UPDATE recipients SET status = 'sent', sent_at = ?, to_addr = 'doug@ringco.test', cc = 'lena@ringco.test' WHERE id = ?`, now, dougID); err != nil {
		t.Fatal(err)
	}
	if o, _ := s.SameStoreFirstMailOwner(cid, lesID, "lena@ringco.test", "doug@ringco.test"); o != dougID {
		t.Fatalf("already sent to store, got %d", o)
	}

	// 以前两行都发出去了（修复前的老数据）：跟进只由 Doug 那一行发。
	if _, err := s.db.Exec(`UPDATE recipients SET status = 'sent', sent_at = ?, to_addr = 'doug@ringco.test', cc = 'lena@ringco.test' WHERE id = ?`, now, lesID); err != nil {
		t.Fatal(err)
	}
	if o := s.SameStoreFollowupOwner(cid, lesID, "doug@ringco.test"); o != dougID {
		t.Fatalf("followup owner for lesile row: %d", o)
	}
	if o := s.SameStoreFollowupOwner(cid, dougID, "doug@ringco.test"); o != dougID {
		t.Fatalf("followup owner for doug row: %d", o)
	}
}
