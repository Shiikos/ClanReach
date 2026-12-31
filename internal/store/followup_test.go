package store

import (
	"testing"

	"clanreach/internal/models"
)

func sentDaysAgo(t *testing.T, st *Store, campaignID int64, days int) {
	t.Helper()
	if _, err := st.db.Exec(`UPDATE recipients SET status = 'sent', sent_at = datetime('now', ?) WHERE campaign_id = ?`, "-"+itoa(days)+" days", campaignID); err != nil {
		t.Fatal(err)
	}
}

func itoa(n int) string {
	return string(rune('0'+n/10)) + string(rune('0'+n%10))
}

func saveTwoSteps(t *testing.T, st *Store, id int64) []models.CampaignFollowup {
	t.Helper()
	err := st.SaveCampaignFollowups(id, true, []models.CampaignFollowup{
		{Step: 1, DelayDays: 3, Condition: models.FollowupConditionUnreplied, Subject: "f1", HTMLBody: "<p>1</p>", Status: "active"},
		{Step: 2, DelayDays: 7, Condition: models.FollowupConditionUnread, Subject: "f2", HTMLBody: "<p>2</p>", Status: "active"},
	})
	if err != nil {
		t.Fatalf("SaveCampaignFollowups: %v", err)
	}
	fs, err := st.GetActiveFollowups()
	if err != nil || len(fs) != 2 {
		t.Fatalf("应有 2 个启用的跟进: %v %v", fs, err)
	}
	return fs
}

// #10：跟进信按天数和条件发出，已回复、退信、还没发出的人不跟进，每人每步只发一次。
func TestFollowupEligibility(t *testing.T) {
	st := newTestStore(t)
	id := newCampaignWithRecipients(t, st, "a@example.com", "b@example.com", "c@example.com", "d@example.com")
	sentDaysAgo(t, st, id, 4)
	list, _ := st.ListRecipients(id)
	byEmail := map[string]int64{}
	for _, r := range list {
		byEmail[r.Email] = r.ID
	}
	_, _ = st.db.Exec(`UPDATE recipients SET status = 'replied' WHERE id = ?`, byEmail["b@example.com"])
	_ = st.MarkRecipientBounced(byEmail["c@example.com"], "550")
	_, _ = st.db.Exec(`UPDATE recipients SET status = 'pending', sent_at = NULL WHERE id = ?`, byEmail["d@example.com"])

	fs := saveTwoSteps(t, st, id)
	step1, step2 := fs[0], fs[1]

	got, err := st.GetEligibleRecipientsForFollowup(step1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Email != "a@example.com" {
		t.Fatalf("第 1 封只应发给 a: %+v", got)
	}

	// 第 2 封：天数还没到，而且 a 还没收到第 1 封。
	if got, _ := st.GetEligibleRecipientsForFollowup(step2); len(got) != 0 {
		t.Fatalf("第 2 封现在不应发: %+v", got)
	}

	if err := st.RecordFollowup(byEmail["a@example.com"], step1.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetEligibleRecipientsForFollowup(step1); len(got) != 0 {
		t.Fatalf("同一封跟进不应发两次: %+v", got)
	}

	sentDaysAgo(t, st, id, 8)
	_, _ = st.db.Exec(`UPDATE recipients SET status = 'replied' WHERE id = ?`, byEmail["b@example.com"])
	_ = st.MarkRecipientBounced(byEmail["c@example.com"], "550")
	_, _ = st.db.Exec(`UPDATE recipients SET status = 'pending', sent_at = NULL WHERE id = ?`, byEmail["d@example.com"])
	got, _ = st.GetEligibleRecipientsForFollowup(step2)
	if len(got) != 1 || got[0].Email != "a@example.com" {
		t.Fatalf("第 2 封应发给收到过第 1 封、还没打开的 a: %+v", got)
	}
}

func TestFollowupStopsAfterThreeFailures(t *testing.T) {
	st := newTestStore(t)
	id := newCampaignWithRecipients(t, st, "a@example.com")
	sentDaysAgo(t, st, id, 4)
	fs := saveTwoSteps(t, st, id)
	list, _ := st.ListRecipients(id)
	for i := 0; i < 3; i++ {
		_ = st.RecordFollowupFailure(list[0].ID, fs[0].ID, "timeout")
	}
	if got, _ := st.GetEligibleRecipientsForFollowup(fs[0]); len(got) != 0 {
		t.Fatalf("失败 3 次后不应再试: %+v", got)
	}
}

func TestFollowupsOffWhenCampaignDisabled(t *testing.T) {
	st := newTestStore(t)
	id := newCampaignWithRecipients(t, st, "a@example.com")
	saveTwoSteps(t, st, id)
	if err := st.SaveCampaignFollowups(id, false, []models.CampaignFollowup{
		{Step: 1, DelayDays: 3, Condition: "unreplied", Subject: "f1", HTMLBody: "x", Status: "active"},
	}); err != nil {
		t.Fatal(err)
	}
	fs, _ := st.GetActiveFollowups()
	if len(fs) != 0 {
		t.Fatalf("活动关闭自动跟进后不应有启用的跟进: %+v", fs)
	}
	all, _ := st.ListCampaignFollowups(id)
	if len(all) != 2 || all[1].Status != "disabled" {
		t.Fatalf("没给出的第 2 封应被停用: %+v", all)
	}
}
