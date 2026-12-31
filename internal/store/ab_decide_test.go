package store

import (
	"errors"
	"math"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestFisherP(t *testing.T) {
	for _, c := range []struct {
		a, na, b, nb int
		want         float64
	}{
		{3, 4, 1, 4, 0.485714}, // 教科书上的例子
		{1, 10, 11, 14, 0.002759},
		{0, 30, 6, 30, 0.023737},
		{0, 0, 0, 0, 1}, {5, 30, 5, 30, 1}, {0, 30, 0, 30, 1}, {30, 30, 30, 30, 1},
		{9, 5, 0, 5, 1}, // 数字对不上时不下结论
	} {
		if got := fisherP(c.a, c.na, c.b, c.nb); math.Abs(got-c.want) > 1e-4 {
			t.Errorf("%+v 得 %f", c, got)
		}
		if x, y := fisherP(c.a, c.na, c.b, c.nb), fisherP(c.b, c.nb, c.a, c.na); math.Abs(x-y) > 1e-9 {
			t.Errorf("%+v 换个顺序结果不同：%f %f", c, x, y)
		}
	}
}

func TestDecideABWinnerThresholds(t *testing.T) {
	now := time.Now()
	sent := now.Add(-49 * time.Hour)
	for _, c := range []struct {
		name            string
		sa, ra, sb, rb  int
		winner, outcome string
		why             string
	}{
		{"B 明显好", 100, 2, 100, 14, "B", ABWon, "胜出"},
		{"A 明显好", 100, 14, 100, 2, "A", ABWon, "胜出"},
		{"刚好够", 30, 0, 30, 6, "B", ABWon, "胜出"},
		{"以前 2 封就算赢", 40, 0, 40, 2, "A", ABNoDiff, "至少要有 6 封回复"},
		{"差一封回复", 100, 0, 100, 5, "A", ABNoDiff, "至少要有 6 封回复"},
		{"差一封发出", 29, 0, 60, 20, "A", ABNoDiff, "至少要发出 30 封"},
		{"差距可能是碰巧", 100, 5, 100, 9, "A", ABNoDiff, "可能只是碰巧"},
		{"一样", 50, 5, 50, 5, "A", ABNoDiff, "可能只是碰巧"},
		{"一版没发出去", 0, 0, 50, 10, "A", ABNoDiff, "至少要发出 30 封"},
	} {
		// B 版打开率高得多，也不影响结果。
		r := ABResult{WaitHours: 48, LastTestSentAt: &sent, SentA: c.sa, SentB: c.sb, ReplyA: c.ra, ReplyB: c.rb, OpenB: c.sb}
		w, o, note, ready := DecideABWinner(r, now)
		if !ready || w != c.winner || o != c.outcome || !strings.Contains(note, c.why) {
			t.Errorf("%s：%s %s %s", c.name, w, o, note)
		}
		if o == ABNoDiff && (strings.Contains(note, "胜出") || !strings.Contains(note, "没比出明显差别，按原版")) {
			t.Errorf("%s：没比出来却写成 %s", c.name, note)
		}
	}
	if _, _, _, ready := DecideABWinner(ABResult{WaitHours: 50, LastTestSentAt: &sent}, now); ready {
		t.Error("没到时间就定了")
	}
	if _, _, _, ready := DecideABWinner(ABResult{WaitHours: 1}, now); ready {
		t.Error("一封都没发出就定了")
	}
}

// abRound 建一个 20 人的 A/B 轮次：A、B 各 5 人先发，10 人等结果。done 表示测试组已经发完。
func abRound(t *testing.T, st *Store, done bool) int64 {
	t.Helper()
	id := newCampaignWithRecipients(t, st, emails("a", 20)...)
	if _, _, _, err := st.SetupABTest(id, "主题 B", "<p>b</p>", 24); err != nil {
		t.Fatal(err)
	}
	if err := st.SetRecipientOffers(id, "offer-a", "offer-b"); err != nil {
		t.Fatal(err)
	}
	if done {
		if _, err := st.db.Exec(`UPDATE recipients SET status = 'sent', sent_at = datetime('now', '-1 hour') WHERE campaign_id = ? AND status = 'pending'`, id); err != nil {
			t.Fatal(err)
		}
		if _, err := st.db.Exec(`UPDATE campaigns SET status = 'ab_testing' WHERE id = ?`, id); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func abResult(t *testing.T, st *Store, id int64) *ABResult {
	t.Helper()
	r, err := st.GetABResult(id)
	if err != nil || r == nil {
		t.Fatal(r, err)
	}
	return r
}

// 没比出来：按 A 版发给剩下的人，记录里不说胜出。
func TestABNoDifferenceSendsOriginal(t *testing.T) {
	st := newTestStore(t)
	id := abRound(t, st, true)
	logs, err := st.ProcessABTests(time.Now().Add(48 * time.Hour))
	if err != nil || len(logs) != 1 || strings.Contains(logs[0], "胜出") || !strings.Contains(logs[0], "没比出明显差别，按原版") {
		t.Fatalf("%v %v", logs, err)
	}
	if r := abResult(t, st, id); r.Winner != "A" || r.Outcome != ABNoDiff || r.Hold != 0 || r.Status != "scheduled" {
		t.Fatalf("%+v", r)
	}
	ps, _ := st.GetPendingRecipients(id)
	if len(ps) != 10 {
		t.Fatal(len(ps))
	}
	for _, p := range ps {
		if p.Subject != "" || p.HTMLBody != "" {
			t.Fatalf("应用轮次上的 A 版：%q", p.Subject)
		}
	}
}

func TestChooseBSendsRestExactlyOnce(t *testing.T) {
	st, smtp := newTestStore(t), newFakeSMTP(t)
	m := limitedMailer(smtp, addSender(t, st, 1, "me@send.test", 0, false), "me@send.test")
	id := newCampaignWithRecipients(t, st, emails("a", 20)...)
	if _, _, _, err := st.SetupABTest(id, "主题 B", "<p>b</p>", 24); err != nil {
		t.Fatal(err)
	}
	sendNow(t, st, m, id)
	if moved, was, err := st.ChooseABVersion(id, "B"); err != nil || moved != 10 || was != "ab_testing" {
		t.Fatal(moved, was, err)
	}
	for _, v := range []string{"A", "B"} {
		if _, _, err := st.ChooseABVersion(id, v); !errors.Is(err, ErrABDecided) {
			t.Fatalf("选了还能再选：%v", err)
		}
	}
	if _, err := st.ExtendABWait(id, 24, time.Now()); !errors.Is(err, ErrABDecided) {
		t.Fatal(err)
	}
	if logs, err := st.ProcessABTests(time.Now().Add(1000 * time.Hour)); err != nil || len(logs) != 0 {
		t.Fatal(logs, err)
	}
	if _, err := st.RecoverInterruptedSends(); err != nil { // 选完还没开始发就重启
		t.Fatal(err)
	}
	runScheduler(st, m)
	if s, got := campaignStatus(t, st, id), countStatus(t, st, id); s != "sent" || got["sent"] != 20 {
		t.Fatalf("%s %v", s, got)
	}
	noDuplicates(t, smtp.delivered())
	var n int
	_ = st.db.QueryRow(`SELECT COUNT(*) FROM recipients WHERE campaign_id = ? AND variant = 'W' AND subject = '主题 B'`, id).Scan(&n)
	if n != 10 {
		t.Fatalf("用 B 版的有 %d 位", n)
	}
	if r := abResult(t, st, id); r.Outcome != ABManual || r.SentA != 5 || r.SentB != 5 {
		t.Fatalf("补发的人算进了测试组：%+v", r)
	}
}

// 测试组还没发完：没发的和剩下的都换成选的版本，原来的安排不变；正在发时不让选。
func TestChooseWhileTestGroupUnfinished(t *testing.T) {
	for _, v := range []string{"A", "B"} {
		st := newTestStore(t)
		id := abRound(t, st, false)
		if _, err := st.db.Exec(`UPDATE recipients SET status = 'sent', sent_at = datetime('now') WHERE id IN (SELECT id FROM recipients WHERE variant = 'A' LIMIT 2)`); err != nil {
			t.Fatal(err)
		}
		_, _ = st.db.Exec(`UPDATE campaigns SET status = 'sending' WHERE id = ?`, id)
		if _, _, err := st.ChooseABVersion(id, v); !errors.Is(err, ErrABSending) {
			t.Fatal(err)
		}
		at := formatDateTimeUTC(time.Now().Add(20 * time.Hour))
		_, _ = st.db.Exec(`UPDATE campaigns SET status = 'scheduled', scheduled_at = ? WHERE id = ?`, at, id)
		moved, was, err := st.ChooseABVersion(id, v)
		if err != nil || moved != 18 || was != "scheduled" {
			t.Fatal(moved, was, err)
		}
		var gotAt string
		_ = st.db.QueryRow(`SELECT strftime('%Y-%m-%d %H:%M:%S', scheduled_at) FROM campaigns WHERE id = ?`, id).Scan(&gotAt)
		if s := campaignStatus(t, st, id); s != "scheduled" || gotAt != at {
			t.Fatalf("排期变了：%s %s，应为 %s", s, gotAt, at)
		}
		want := map[string]string{"A": "", "B": "主题 B"}[v]
		ps, _ := st.GetPendingRecipients(id)
		for _, p := range ps {
			if p.Subject != want {
				t.Fatalf("选 %s 后还有人是 %q", v, p.Subject)
			}
		}
		var n int
		_ = st.db.QueryRow(`SELECT COUNT(*) FROM recipients WHERE status = 'pending' AND offer_key = ?`, "offer-"+strings.ToLower(v)).Scan(&n)
		if len(ps) != 18 || n != 18 {
			t.Fatal(len(ps), n)
		}
	}
}

func TestExtendABWait(t *testing.T) {
	st := newTestStore(t)
	id := abRound(t, st, true)
	now := time.Now()
	if _, err := st.ExtendABWait(id, 24, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ExtendABWait(id, 24, now); !errors.Is(err, ErrABChanged) {
		t.Fatalf("点两次加了两次：%v", err)
	}
	if r := abResult(t, st, id); r.WaitHours != 48 {
		t.Fatal(r.WaitHours)
	}
	if logs, _ := st.ProcessABTests(now.Add(30 * time.Hour)); len(logs) != 0 {
		t.Fatalf("没等够就定了：%v", logs)
	}
	// 时间早过了（比如程序停了几天）：从现在起再等 24 小时。
	late := now.Add(100 * time.Hour)
	at, err := st.ExtendABWait(id, 48, late)
	if err != nil || at.Before(late.Add(24*time.Hour)) || at.After(late.Add(25*time.Hour+time.Minute)) {
		t.Fatal(at, err)
	}
	if _, err := st.ExtendABWait(id, abResult(t, st, id).WaitHours, now.Add(400*time.Hour)); !errors.Is(err, ErrABWaitMax) {
		t.Fatalf("能一直加下去：%v", err)
	}
	unsent := abRound(t, st, false)
	if _, err := st.ExtendABWait(unsent, 24, now); err == nil {
		t.Fatal("测试组没发也能加")
	}
}

// 自动判定读完数据后，用户加了等待时间：自动的那次不能算数。
func TestAutoDecideLosesToExtend(t *testing.T) {
	st := newTestStore(t)
	id := abRound(t, st, true)
	r := abResult(t, st, id)
	if _, err := st.ExtendABWait(id, 24, time.Now()); err != nil {
		t.Fatal(err)
	}
	if moved, applied, err := st.settleAB(r, "A", ABNoDiff, "x"); err != nil || applied || moved != 0 {
		t.Fatal(moved, applied, err)
	}
	if r := abResult(t, st, id); r.Winner != "" || r.Outcome != "" || r.Hold != 10 {
		t.Fatalf("%+v", r)
	}
}

// 自动判定、两边手动选同时发生，只有一个生效，版本和内容一致。
func TestABDecisionsRace(t *testing.T) {
	st := newTestStore(t)
	for range 15 {
		id := abRound(t, st, true)
		var wg sync.WaitGroup
		var mu sync.Mutex
		wins := 0
		won := func(ok bool) {
			mu.Lock()
			defer mu.Unlock()
			if ok {
				wins++
			}
		}
		start := make(chan struct{})
		for _, f := range []func(){
			func() { _, _, err := st.ChooseABVersion(id, "A"); won(err == nil) },
			func() { _, _, err := st.ChooseABVersion(id, "B"); won(err == nil) },
			func() {
				logs, err := st.ProcessABTests(time.Now().Add(48 * time.Hour))
				if err != nil {
					t.Error(err)
				}
				won(len(logs) == 1)
			},
		} {
			wg.Add(1)
			go func() { defer wg.Done(); <-start; f() }()
		}
		close(start)
		wg.Wait()
		r := abResult(t, st, id)
		if wins != 1 || r.Winner == "" || r.Outcome == "" {
			t.Fatalf("%d 个生效 %+v", wins, r)
		}
		want := map[string]string{"A": "", "B": "主题 B"}[r.Winner]
		ps, _ := st.GetPendingRecipients(id)
		if len(ps) != 10 {
			t.Fatal(len(ps))
		}
		for _, p := range ps {
			if p.Subject != want {
				t.Fatalf("定的是 %s 版，内容却是 %q", r.Winner, p.Subject)
			}
		}
	}
}

// 中途出错时整个不算，下次还能定。
func TestABDecisionRollsBack(t *testing.T) {
	st := newTestStore(t)
	id := abRound(t, st, true)
	if _, err := st.db.Exec(`CREATE TRIGGER boom BEFORE UPDATE OF variant ON recipients BEGIN SELECT RAISE(ABORT, 'disk'); END`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.ChooseABVersion(id, "B"); err == nil {
		t.Fatal("出错却说成功")
	}
	if logs, err := st.ProcessABTests(time.Now().Add(48 * time.Hour)); err == nil || len(logs) != 0 {
		t.Fatal(logs, err)
	}
	if r := abResult(t, st, id); r.Winner != "" || r.Outcome != "" || r.Hold != 10 || r.Status != "ab_testing" {
		t.Fatalf("%+v", r)
	}
	_, _ = st.db.Exec(`DROP TRIGGER boom`)
	if logs, err := st.ProcessABTests(time.Now().Add(48 * time.Hour)); err != nil || len(logs) != 1 {
		t.Fatal(logs, err)
	}
}

// 选完版本，补发的人碰上每天上限：分几天发完，不重复。
func TestABRestWithDailyLimit(t *testing.T) {
	st, smtp := newTestStore(t), newFakeSMTP(t)
	m := limitedMailer(smtp, addSender(t, st, 1, "me@send.test", 14, false), "me@send.test")
	id := newCampaignWithRecipients(t, st, emails("a", 20)...)
	if _, _, _, err := st.SetupABTest(id, "主题 B", "<p>b</p>", 24); err != nil {
		t.Fatal(err)
	}
	sendNow(t, st, m, id)
	if _, _, err := st.ChooseABVersion(id, "B"); err != nil {
		t.Fatal(err)
	}
	runScheduler(st, m)
	if s, got := campaignStatus(t, st, id), countStatus(t, st, id); s != "scheduled" || got["sent"] != 14 || got["pending"] != 6 {
		t.Fatalf("%s %v", s, got)
	}
	nextDay(t, st)
	runScheduler(st, m)
	if s, got := campaignStatus(t, st, id), countStatus(t, st, id); s != "sent" || got["sent"] != 20 {
		t.Fatalf("%s %v", s, got)
	}
	noDuplicates(t, smtp.delivered())
}

// 等结果时退订的人，选完以后也不发。
func TestABRestSkipsUnsubscribed(t *testing.T) {
	st, smtp := newTestStore(t), newFakeSMTP(t)
	m := smtp.mailer()
	id := abRound(t, st, true)
	var email string
	if err := st.db.QueryRow(`SELECT email FROM recipients WHERE status = 'ab_hold' LIMIT 1`).Scan(&email); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`INSERT INTO do_not_contact (email) VALUES (?)`, email); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.ChooseABVersion(id, "A"); err != nil {
		t.Fatal(err)
	}
	runScheduler(st, m)
	for _, to := range smtp.delivered() {
		if strings.Contains(to, email) {
			t.Fatal("发给了已退订的人")
		}
	}
	if got := countStatus(t, st, id); got["sent"] != 19 || got["failed"] != 1 {
		t.Fatal(got)
	}
}
