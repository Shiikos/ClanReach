package store

import (
	"strings"
	"testing"
	"time"

	"clanreach/internal/models"
)

func oldEmailShop(t *testing.T, s *Store, email string) models.Contact {
	t.Helper()
	if err := s.UpsertCustomer(&models.Customer{Email: email, StoreName: "Shop " + email}); err != nil {
		t.Fatal(err)
	}
	c, err := s.GetContactByEmail(email)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func oldEmailSend(t *testing.T, s *Store, email, status string) (campaignID, recipientID int64) {
	t.Helper()
	cid, err := s.CreateCampaign("圣诞", "S", "<p>b</p>", false, "manual")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddRecipient(cid, email, "", "tok-"+email+status); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE recipients SET status = ?, sent_at = ? WHERE campaign_id = ?`, status, formatDateTimeUTC(time.Now().Add(-time.Hour)), cid); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT id FROM recipients WHERE campaign_id = ?`, cid).Scan(&recipientID); err != nil {
		t.Fatal(err)
	}
	return cid, recipientID
}

func changeEmail(t *testing.T, s *Store, c models.Contact, email string) {
	t.Helper()
	c.Email = email
	if err := s.UpdateContact(c.ID, c); err != nil {
		t.Fatal(err)
	}
}

func eventText(t *testing.T, s *Store, accountID int64) string {
	t.Helper()
	ev, err := s.AccountEvents(accountID, 30)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ev {
		out = append(out, e.What)
	}
	return strings.Join(out, "|")
}

func TestHistoryFollowsContactAfterEmailChange(t *testing.T) {
	s := newTestStore(t)
	c := oldEmailShop(t, s, "old@gmail.com")
	cid, rid := oldEmailSend(t, s, "old@gmail.com", "replied")
	if _, err := s.SaveInboundReply(InboundReply{SourceID: 1, RecipientID: rid, CampaignID: cid, ContactEmail: "old@gmail.com", ReceivedAt: time.Now(), Category: "other"}); err != nil {
		t.Fatal(err)
	}
	before := eventText(t, s, c.AccountID)
	if strings.Count(before, "发出：圣诞") != 1 || strings.Count(before, "收到了回信") != 1 {
		t.Fatalf("改之前就不对：%s", before)
	}
	changeEmail(t, s, c, "mid@shop.com")
	changeEmail(t, s, c, "new@shop.com") // 连改两次也要跟得上
	if got := eventText(t, s, c.AccountID); got != before {
		t.Fatalf("改邮箱后往来变了：%q，应为 %q", got, before)
	}
	acts, err := s.AccountActivities()
	if err != nil {
		t.Fatal(err)
	}
	if a := acts[c.AccountID]; a.Status != AccountStatusReplied || a.LastAt.IsZero() {
		t.Fatalf("客户列表状态不对：%+v", a)
	}
	if h := s.AccountHistoryFor(c.AccountID); !h.Replied || h.LastSent.IsZero() {
		t.Fatalf("名单核对不对：%+v", h)
	}
	by, err := s.CustomersByEmail()
	if err != nil || by["old@gmail.com"].AccountID != c.AccountID || by["new@shop.com"].AccountID != c.AccountID {
		t.Fatalf("轮次页对不上店：%v %v", by, err)
	}
	if p, err := s.EditPeople(cid); err != nil || len(p) != 1 || p[0].Store == "" {
		t.Fatalf("编辑页对不上店：%+v %v", p, err)
	}
	if l, err := s.ListInboundReplies(10); err != nil || len(l) != 1 || l[0].AccountID != c.AccountID {
		t.Fatalf("回信页对不上店：%+v %v", l, err)
	}
	if st, err := s.RepliedStores(nil, time.Time{}); err != nil || len(st) != 1 || !strings.HasPrefix(st[0].Name, "Shop ") {
		t.Fatalf("统计页对不上店：%+v %v", st, err)
	}
	// 不往旧邮箱发。
	if to, cc, err := s.MailPlan("new@shop.com"); err != nil || to != "new@shop.com" || len(cc) != 0 {
		t.Fatalf("发信对象变了：%q %v %v", to, cc, err)
	}
	// 改回旧邮箱，不重复。
	changeEmail(t, s, c, "old@gmail.com")
	if got := eventText(t, s, c.AccountID); got != before {
		t.Fatalf("改回来后往来变了：%q", got)
	}
}

func TestReplyFromNewEmailMatchesMailSentToOld(t *testing.T) {
	s := newTestStore(t)
	c := oldEmailShop(t, s, "old@gmail.com")
	other := oldEmailShop(t, s, "other@else.com")
	cid, rid := oldEmailSend(t, s, "old@gmail.com", "sent")
	_, otherRID := oldEmailSend(t, s, "other@else.com", "sent")
	changeEmail(t, s, c, "new@shop.com")
	got, gotCID, ok, err := s.FindRecipientForReply("new@shop.com", time.Now())
	if err != nil || !ok || got != rid || gotCID != cid {
		t.Fatalf("新邮箱的回信没对上：%v %v %v %v", got, gotCID, ok, err)
	}
	if n, err := s.MarkRecipientReplied("new@shop.com", time.Now()); err != nil || n != 1 {
		t.Fatalf("应只标 1 行：%d %v", n, err)
	}
	var st string
	_ = s.db.QueryRow(`SELECT status FROM recipients WHERE id = ?`, otherRID).Scan(&st)
	if st != "sent" {
		t.Fatalf("别的店 %d 被改成 %s", other.AccountID, st)
	}
}

func TestOldEmailBounceOrUnsubDoesNotBlockStore(t *testing.T) {
	s := newTestStore(t)
	a := oldEmailShop(t, s, "bad@gmail.com")
	oldEmailSend(t, s, "bad@gmail.com", "bounced")
	b := oldEmailShop(t, s, "unsub@gmail.com")
	if err := s.AddDoNotContact("unsub@gmail.com", "test"); err != nil {
		t.Fatal(err)
	}
	changeEmail(t, s, a, "good-a@shop.com")
	changeEmail(t, s, b, "good-b@shop.com")
	acts, _ := s.AccountActivities()
	for _, id := range []int64{a.AccountID, b.AccountID} {
		if acts[id].Status != AccountStatusNew {
			t.Fatalf("店 %d 状态 %q", id, acts[id].Status)
		}
	}
	// 反过来：新邮箱退订了，旧邮箱以前正常，仍算退订。
	if err := s.AddDoNotContact("good-a@shop.com", "test"); err != nil {
		t.Fatal(err)
	}
	if acts, _ = s.AccountActivities(); acts[a.AccountID].Status != AccountStatusUnsub {
		t.Fatalf("新邮箱退订没生效：%q", acts[a.AccountID].Status)
	}
}

func TestOldEmailNowUsedBySomeoneElse(t *testing.T) {
	s := newTestStore(t)
	a := oldEmailShop(t, s, "shared@gmail.com")
	oldEmailSend(t, s, "shared@gmail.com", "sent")
	changeEmail(t, s, a, "a@shop.com")
	b := oldEmailShop(t, s, "shared@gmail.com")
	if a.AccountID == b.AccountID {
		t.Fatal("应是两家店")
	}
	if got := eventText(t, s, b.AccountID); got != "发出：圣诞" {
		t.Fatalf("现在用这个邮箱的店：%q", got)
	}
	if got := eventText(t, s, a.AccountID); got != "" {
		t.Fatalf("不该算两次：%q", got)
	}
	// 删掉联系人，旧邮箱记录跟着删。
	if _, _, err := s.DeleteContact(a.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM contact_old_emails`).Scan(&n)
	if n != 0 {
		t.Fatalf("还剩 %d 条", n)
	}
}
