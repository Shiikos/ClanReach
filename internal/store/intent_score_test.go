package store

import (
	"testing"
	"time"

	"clanreach/internal/models"
)

func contactScore(t *testing.T, st *Store, email string) int {
	t.Helper()
	c, err := st.GetCustomerByEmail(email)
	if err != nil {
		t.Fatalf("GetCustomerByEmail: %v", err)
	}
	return c.Score
}

// #7：同一封邮件被打开多次，意向分只加一次。
func TestIntentScoreAddedOnceOnFirstRead(t *testing.T) {
	st := newTestStore(t)
	if err := st.UpsertCustomer(&models.Customer{Email: "a@example.com", StoreName: "A 店"}); err != nil {
		t.Fatal(err)
	}
	before := contactScore(t, st, "a@example.com")

	id := newCampaignWithRecipients(t, st, "a@example.com")
	list, _ := st.ListRecipients(id)
	rid := list[0].ID
	if ok, err := st.RecordRead(rid, "1.1.1.1", "ua"); err != nil || !ok {
		t.Fatalf("第一次打开应记录: %v %v", ok, err)
	}
	// 模拟超过去重窗口后的再次打开。
	if _, err := st.db.Exec(`UPDATE read_events SET opened_at = datetime('now', '-2 hours')`); err != nil {
		t.Fatal(err)
	}
	if ok, err := st.RecordRead(rid, "1.1.1.1", "ua"); err != nil || !ok {
		t.Fatalf("第二次打开应记录: %v %v", ok, err)
	}

	if got := contactScore(t, st, "a@example.com"); got != before+firstReadScoreBonus {
		t.Fatalf("意向分应只加 %d 一次: before=%d after=%d", firstReadScoreBonus, before, got)
	}
}

func TestIntentScoreClampedTo0And100(t *testing.T) {
	st := newTestStore(t)
	if err := st.UpsertCustomer(&models.Customer{Email: "b@example.com", StoreName: "B 店"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 40; i++ {
		_ = st.UpdateCustomerScore("b@example.com", 5)
	}
	if got := contactScore(t, st, "b@example.com"); got != 100 {
		t.Fatalf("意向分上限应为 100，实际 %d", got)
	}
	for i := 0; i < 300; i++ {
		_ = st.UpdateCustomerScore("b@example.com", -1)
	}
	if got := contactScore(t, st, "b@example.com"); got != 0 {
		t.Fatalf("意向分下限应为 0，实际 %d", got)
	}
}

// 意向分按行为加权：可能打开 +2，点击 +10（之前没打开过再算打开 +5），回信 +20，每种只加一次。
func TestIntentScoreWeights(t *testing.T) {
	st := newTestStore(t)
	for _, e := range []string{"p@example.com", "c@example.com", "r@example.com"} {
		if err := st.UpsertCustomer(&models.Customer{Email: e, StoreName: e}); err != nil {
			t.Fatal(err)
		}
	}
	base := contactScore(t, st, "p@example.com")
	id := newCampaignWithRecipients(t, st, "p@example.com", "c@example.com", "r@example.com")
	markSentHourAgo(t, st, id)
	list, _ := st.ListRecipients(id)
	byEmail := map[string]int64{}
	for _, r := range list {
		byEmail[r.Email] = r.ID
	}

	if res, _ := st.RecordOpen(byEmail["p@example.com"], "104.28.1.1", "Mozilla/5.0"); !res.FirstPossible {
		t.Fatalf("第一次预加载应算可能打开: %+v", res)
	}
	if _, err := st.db.Exec(`UPDATE read_events SET opened_at = datetime('now', '-2 hours')`); err != nil {
		t.Fatal(err)
	}
	if res, _ := st.RecordOpen(byEmail["p@example.com"], "104.28.1.2", "Mozilla/5.0"); res.FirstPossible {
		t.Fatal("可能打开只加一次分")
	}
	if got := contactScore(t, st, "p@example.com"); got != base+PossibleOpenScore {
		t.Fatalf("可能打开应 +%d，实际 %d", PossibleOpenScore, got-base)
	}

	for i := 0; i < 2; i++ {
		if _, err := st.RecordClick(byEmail["c@example.com"], "https://shop.example.com", "1.2.3.4", chromeUA); err != nil {
			t.Fatal(err)
		}
	}
	if got := contactScore(t, st, "c@example.com"); got != base+FirstClickScore+firstReadScoreBonus {
		t.Fatalf("点击应 +%d（含打开 +%d），实际 %d", FirstClickScore, firstReadScoreBonus, got-base)
	}

	if _, err := st.MarkRecipientReplied("r@example.com", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.MarkRecipientReplied("r@example.com", time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := contactScore(t, st, "r@example.com"); got != base+ReplyScore {
		t.Fatalf("回信应 +%d，实际 %d", ReplyScore, got-base)
	}
}
