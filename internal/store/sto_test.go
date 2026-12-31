package store

import (
	"testing"
	"time"

	"clanreach/internal/models"
	"clanreach/internal/services"
)

func TestAssignRecipientSTOSchedule(t *testing.T) {
	st := newTestStore(t)

	future := time.Now().Add(2 * time.Hour).In(services.ScheduleLocation())
	id, err := st.CreateCampaignScheduled("STO", "Subj", "<p>body</p>", false, "manual", CampaignScheduleOpts{
		Status:       "scheduled",
		ScheduleMode: models.ScheduleModeSTO,
		StoStartAt:   &future,
		ScheduledAt:  &future,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddRecipient(id, "a@sto.test", "A", "tok-a"); err != nil {
		t.Fatal(err)
	}
	if err := st.AssignRecipientSTOSchedule(id, future); err != nil {
		t.Fatal(err)
	}

	recipients, err := st.ListRecipients(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(recipients) != 1 || recipients[0].ScheduledAt == nil {
		t.Fatalf("expected scheduled recipient, got %+v", recipients)
	}
}

func TestGetDueSTORecipients_EmptyUntilDue(t *testing.T) {
	st := newTestStore(t)
	due, err := st.GetDueSTORecipients(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 0 {
		t.Fatalf("expected none, got %d", len(due))
	}
}

func TestPreviewSTOSchedule_DefaultHour(t *testing.T) {
	st := newTestStore(t)
	start := time.Now().Add(time.Hour).In(services.ScheduleLocation())
	rows, err := st.PreviewSTOSchedule([]string{"new@sto.test"}, start)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || !rows[0].IsDefault || rows[0].STOHour != services.STODefaultHour() {
		t.Fatalf("unexpected preview: %+v", rows)
	}
}

func TestPreviewSTOSchedule_LocalTimeAndSpread(t *testing.T) {
	st := newTestStore(t)
	for i, e := range []string{"a@fl.test", "b@fl.test", "c@fl.test", "d@fl.test"} {
		aid, err := st.CreateAccount(&models.Account{DisplayName: e, Domain: "fl" + string(rune('a'+i)) + ".test", Country: "USA", State: "FL"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.CreateContact(&models.Contact{AccountID: aid, Email: e}); err != nil {
			t.Fatal(err)
		}
	}
	ny, _ := time.LoadLocation("America/New_York")
	// 北京时间周三 10:00 开始 → 纽约周三 9:00–11:00 之间错开。
	start := time.Date(2026, 12, 16, 10, 0, 0, 0, services.ScheduleLocation())
	rows, err := st.PreviewSTOSchedule([]string{"a@fl.test", "b@fl.test", "c@fl.test", "d@fl.test", "nowhere@x.test"}, start)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[time.Time]bool{}
	for _, r := range rows[:4] {
		if r.Basis != STOBasisLocal || r.Timezone != "America/New_York" {
			t.Fatalf("expected local basis: %+v", r)
		}
		l := r.ScheduledAt.In(ny)
		if l.Day() != 16 || l.Hour() < 9 || l.Hour() >= 11 {
			t.Fatalf("not in NY 9-11 window: %v", l)
		}
		if seen[r.ScheduledAt] {
			t.Fatalf("not spread: %v", r.ScheduledAt)
		}
		seen[r.ScheduledAt] = true
	}
	if rows[4].Basis != STOBasisDefault || rows[4].ScheduledAt.In(services.ScheduleLocation()).Hour() != services.STODefaultHour() {
		t.Fatalf("expected default 22:00: %+v", rows[4])
	}
}
