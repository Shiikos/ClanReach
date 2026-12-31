package store

import (
	"fmt"
	"testing"
	"time"
)

func TestABTestFlow(t *testing.T) {
	s := newTestStore(t)
	cid, err := s.CreateCampaign("ab", "Subject A", "<p>body A</p>", false, "manual")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 220; i++ {
		if err := s.AddRecipient(cid, fmt.Sprintf("r%d@shop.com", i), "", fmt.Sprintf("tok%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	a, b, hold, err := s.SetupABTest(cid, "Subject B", "<p>body B</p>", 24)
	if err != nil {
		t.Fatal(err)
	}
	if a != 33 || b != 33 || hold != 154 {
		t.Fatalf("分组不对: A=%d B=%d hold=%d", a, b, hold)
	}
	pending, _ := s.GetPendingRecipients(cid)
	if len(pending) != 66 {
		t.Fatalf("只应发测试组 66 人，实际 %d", len(pending))
	}
	// 模拟发送：测试组全部发出，B 组有 8 人回复。
	if _, err := s.db.Exec(`UPDATE campaigns SET status = 'sending' WHERE id = ?`, cid); err != nil {
		t.Fatal(err)
	}
	replied := 0
	for _, r := range pending {
		_ = s.MarkRecipientSent(r.ID)
		if r.Subject == "Subject B" && replied < 8 {
			_, _ = s.db.Exec(`UPDATE recipients SET status = 'replied' WHERE id = ?`, r.ID)
			replied++
		}
	}
	if err := s.SettleCampaignAfterBatch(cid); err != nil {
		t.Fatal(err)
	}
	c, _ := s.GetCampaign(cid)
	if c.Status != "ab_testing" {
		t.Fatalf("测试组发完后应是 ab_testing，实际 %s", c.Status)
	}

	// 还没到等待时间，不定胜负。
	logs, err := s.ProcessABTests(time.Now())
	if err != nil || len(logs) != 0 {
		t.Fatalf("不应提前定胜负: %v %v", logs, err)
	}
	logs, err = s.ProcessABTests(time.Now().Add(25 * time.Hour))
	if err != nil || len(logs) != 1 {
		t.Fatalf("应定出胜负: %v %v", logs, err)
	}
	c, _ = s.GetCampaign(cid)
	if c.Status != "scheduled" {
		t.Fatalf("定胜负后应排期补发，实际 %s", c.Status)
	}
	r, _ := s.GetABResult(cid)
	if r.Winner != "B" || r.Outcome != ABWon {
		t.Fatalf("B 回复多，应胜出，实际 %q（%s）", r.Winner, r.Note)
	}
	pending, _ = s.GetPendingRecipients(cid)
	if len(pending) != 154 {
		t.Fatalf("剩下 154 人应放回待发送，实际 %d", len(pending))
	}
	for _, p := range pending {
		if p.Subject != "Subject B" {
			t.Fatalf("补发应用胜出的 B 版，实际主题 %q", p.Subject)
		}
	}
	// 再跑一次不应重复处理。
	if logs, _ := s.ProcessABTests(time.Now().Add(50 * time.Hour)); len(logs) != 0 {
		t.Fatalf("不应重复处理: %v", logs)
	}
}

func TestABTestNeedsEnoughRecipients(t *testing.T) {
	s := newTestStore(t)
	cid, _ := s.CreateCampaign("ab", "A", "<p>a</p>", false, "manual")
	for i := 0; i < 5; i++ {
		_ = s.AddRecipient(cid, fmt.Sprintf("r%d@shop.com", i), "", fmt.Sprintf("t%d", i))
	}
	if _, _, _, err := s.SetupABTest(cid, "B", "<p>b</p>", 48); err == nil {
		t.Fatal("人数太少应报错")
	}
}
