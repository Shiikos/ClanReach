package store

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"clanreach/internal/db"
	"clanreach/internal/models"
	"clanreach/internal/services"
)

// addSender 加一个用户和他的邮箱，返回以他的身份工作的 Store。
func addSender(t *testing.T, st *Store, id int64, from string, limit int, warmup bool) *Store {
	t.Helper()
	if _, err := st.db.Exec(`INSERT INTO users (id, email, name, role, webauthn_handle, created_at) VALUES (?, ?, 'x', 'member', ?, 0)`,
		id, fmt.Sprintf("u%d@login.test", id), []byte{byte(id)}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveMailbox(&Mailbox{UserID: id, From: from, SMTPHost: "127.0.0.1", SMTPPort: 25, SMTPPass: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSendLimit(id, SendLimit{Limit: limit, Warmup: warmup}); err != nil {
		t.Fatal(err)
	}
	return st.As(id)
}

func limitedMailer(smtp *fakeSMTP, c services.SendCounter, from string) *services.Mailer {
	m := smtp.mailer()
	m.From, m.Counter = from, c
	return m
}

func emails(prefix string, n int) []string {
	var out []string
	for i := range n {
		out = append(out, fmt.Sprintf("%s%d@shop%s%d.test", prefix, i, prefix, i))
	}
	return out
}

func countStatus(t *testing.T, st *Store, id int64) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, r := range statusByEmail(t, st, id) {
		out[r.Status]++
	}
	return out
}

func noDuplicates(t *testing.T, got []string) {
	t.Helper()
	seen := map[string]bool{}
	for _, a := range got {
		if seen[a] {
			t.Fatalf("%s 收到了两封：%v", a, got)
		}
		seen[a] = true
	}
}

// nextDay 让数据库里的记录都像是昨天的，到点的排期都到了。
func nextDay(t *testing.T, st *Store) {
	t.Helper()
	for _, q := range []string{
		`UPDATE mailbox_sends SET at = at - 86400`,
		`UPDATE mailbox_limits SET warmup_since = warmup_since - 86400 WHERE warmup_since > 0`,
		`UPDATE followup_limit_holds SET held_at = held_at - 86400`,
		`UPDATE campaign_limit_holds SET resume_at = datetime(resume_at, '-1 day', '-1 minute')`,
		`UPDATE campaigns SET scheduled_at = datetime(scheduled_at, '-1 day', '-1 minute') WHERE scheduled_at IS NOT NULL`,
		`UPDATE recipients SET scheduled_at = datetime(scheduled_at, '-1 day', '-1 minute') WHERE scheduled_at IS NOT NULL`,
		`UPDATE recipients SET sent_at = datetime(sent_at, '-1 day') WHERE sent_at IS NOT NULL`,
		`UPDATE followup_logs SET sent_at = datetime(sent_at, '-1 day')`,
	} {
		if _, err := st.db.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
}

// runScheduler 让定时发送检查很多次，相当于过了很多分钟。
func runScheduler(st *Store, m *services.Mailer) {
	cs := services.NewCampaignScheduler(st, func(int64) (services.SendOptions, error) {
		return services.SendOptions{Mailer: m, BaseURL: "http://x", IntervalMs: 1}, nil
	})
	cs.CheckInterval = 20 * time.Millisecond
	cs.Start()
	time.Sleep(900 * time.Millisecond)
	cs.Stop()
	time.Sleep(100 * time.Millisecond)
}

func sendNow(t *testing.T, st *Store, m *services.Mailer, id int64) {
	t.Helper()
	if ok, err := st.ClaimCampaignForManualSend(id); err != nil || !ok {
		t.Fatalf("占用轮次：%v %v", ok, err)
	}
	rs, err := st.GetPendingRecipients(id)
	if err != nil {
		t.Fatal(err)
	}
	services.SendCampaignBatch(st, m, "http://x", 1, id, "主题", "<p>正文</p>", rs)
}

// 手动发到上限：剩下的人还是待发送，当天不再发；第二天定时任务自动接着发，发几天，每人只收到一封。
func TestDailyLimitContinuesNextDay(t *testing.T) {
	st, smtp := newTestStore(t), newFakeSMTP(t)
	me := addSender(t, st, 1, "Me@send.test", 2, false)
	m := limitedMailer(smtp, me, "me@send.test")
	id := newCampaignWithRecipients(t, st, emails("a", 5)...)
	sendNow(t, st, m, id)

	if got := countStatus(t, st, id); got["sent"] != 2 || got["pending"] != 3 || len(got) != 2 {
		t.Fatalf("到上限后的状态 %v", got)
	}
	if s := campaignStatus(t, st, id); s != "scheduled" {
		t.Fatalf("到上限后应排到明天，实际 %s", s)
	}
	holds, err := st.LimitHolds()
	if err != nil || holds[id].Left != 3 || !services.DayStart(holds[id].Resume).Equal(services.NextDayStart(time.Now())) {
		t.Fatalf("%+v %v", holds, err)
	}
	if !hasSystemLog(t, st, "今天到每天的发信上限了，还剩 3 位") {
		t.Fatal("日志没写清楚")
	}
	runScheduler(st, m)
	if n := len(smtp.delivered()); n != 2 {
		t.Fatalf("当天又发了，共 %d 封", n)
	}
	for day, want := range []int{4, 5} {
		nextDay(t, st)
		runScheduler(st, m)
		if n := len(smtp.delivered()); n != want {
			t.Fatalf("第 %d 天共 %d 封，应为 %d", day+2, n, want)
		}
	}
	noDuplicates(t, smtp.delivered())
	if s := campaignStatus(t, st, id); s != "sent" {
		t.Fatalf("发完后是 %s", s)
	}
	if holds, _ := st.LimitHolds(); len(holds) != 0 {
		t.Fatalf("发完了还显示停着：%v", holds)
	}
}

// 用户取消排期或改时间后，不再显示「到上限」。
func TestLimitHoldEndsWhenUserChangesSchedule(t *testing.T) {
	st, smtp := newTestStore(t), newFakeSMTP(t)
	m := limitedMailer(smtp, addSender(t, st, 1, "me@send.test", 1, false), "me@send.test")
	id := newCampaignWithRecipients(t, st, emails("a", 2)...)
	sendNow(t, st, m, id)
	if err := st.SetCampaignSchedule(id, time.Now().Add(50*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if holds, _ := st.LimitHolds(); len(holds) != 0 {
		t.Fatalf("改了时间还显示停着：%v", holds)
	}
	if err := st.ClearCampaignSchedule(id); err != nil || campaignStatus(t, st, id) != "draft" {
		t.Fatalf("取消不了：%v", err)
	}
}

// 同一个邮箱同时发两轮，再加自动跟进，合起来也不能超。
func TestDailyLimitSharedByConcurrentSends(t *testing.T) {
	st, smtp := newTestStore(t), newFakeSMTP(t)
	me := addSender(t, st, 1, "me@send.test", 7, false)
	old := newCampaignWithRecipients(t, st, emails("f", 6)...)
	sentDaysAgo(t, st, old, 4)
	saveTwoSteps(t, st, old)
	a, b := newCampaignWithRecipients(t, st, emails("a", 6)...), newCampaignWithRecipients(t, st, emails("b", 6)...)
	var wg sync.WaitGroup
	for _, id := range []int64{a, b} {
		wg.Go(func() { sendNow(t, st, limitedMailer(smtp, me, "me@send.test"), id) })
	}
	wg.Go(func() { runFollowups(st, limitedMailer(smtp, me, "me@send.test")) })
	wg.Wait()
	if n := len(smtp.delivered()); n != 7 {
		t.Fatalf("上限 7 封，实际发了 %d 封", n)
	}
	noDuplicates(t, smtp.delivered())
	if q, err := me.MySendQuota(); err != nil || q.Used != 7 || !q.Full() {
		t.Fatalf("%+v %v", q, err)
	}
	for _, id := range []int64{a, b, old} {
		if got := countStatus(t, st, id); got["failed"]+got["sending"] != 0 {
			t.Fatalf("轮次 %d 有人被标成失败或停在发送中：%v", id, got)
		}
	}
	var stuck int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM followup_logs WHERE status <> 'sent'`).Scan(&stuck); err != nil || stuck != 0 {
		t.Fatalf("跟进留下了 %d 条没发的记录（%v）", stuck, err)
	}
}

// 很多个同时抢最后几个名额。
func TestReserveSendNeverExceeds(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	st := New(conn)
	me := addSender(t, st, 1, "me@send.test", 10, false)
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for range 40 {
		wg.Go(func() {
			_, err := me.ReserveSend("ME@send.test ", services.SendOutreach)
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				ok++
			} else if !errors.Is(err, services.ErrDailyLimit) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if ok != 10 {
		t.Fatalf("上限 10，抢到 %d 个", ok)
	}
	conn.Close()
}

// 重启不清零；回复客户不受限制，但算进已发数量。
func TestDailyCountSurvivesRestartAndRepliesAreFree(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.db")
	conn, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	me := addSender(t, New(conn), 1, "me@send.test", 2, false)
	if _, err := me.ReserveSend("me@send.test", services.SendOutreach); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if conn, err = db.Open(path); err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	st, smtp := New(conn), newFakeSMTP(t)
	m := limitedMailer(smtp, st.As(1), "me@send.test")
	for range 3 {
		if _, err := m.SendMail(services.Envelope{To: "amy@shop.test", Kind: services.SendReply}, "Re", "<p>x</p>"); err != nil {
			t.Fatalf("回复被上限拦住了：%v", err)
		}
	}
	if q, err := st.As(1).MySendQuota(); err != nil || q.Used != 4 {
		t.Fatalf("应已发 4 封：%+v %v", q, err)
	}
	if _, err := m.SendMail(services.Envelope{To: "new@shop.test"}, "Hi", "<p>x</p>"); !errors.Is(err, services.ErrDailyLimit) {
		t.Fatalf("到上限还能发开发信：%v", err)
	}
}

// 确定没发出去的退回名额；结果不明和被拒收的都算一封。
func TestQuotaReleasedOnlyWhenNotSent(t *testing.T) {
	st, smtp := newTestStore(t), newFakeSMTP(t)
	me := addSender(t, st, 1, "me@send.test", 50, false)
	m := limitedMailer(smtp, me, "me@send.test")
	used := func() int { q, _ := me.MySendQuota(); return q.Used }
	smtp.reject = map[string]bool{"gone@shop.test": true}
	_, _ = m.SendMail(services.Envelope{To: "gone@shop.test"}, "x", "x")
	if used() != 1 {
		t.Fatalf("被拒收的也要算，实际 %d", used())
	}
	smtp.onData = hangUp
	if _, err := m.SendMail(services.Envelope{To: "a@shop.test"}, "x", "x"); !services.IsDeliveryUnknown(err) || used() != 2 {
		t.Fatalf("结果不明的也要算：%v %d", err, used())
	}
	bad := *m
	bad.Port = 1
	if _, err := bad.SendMail(services.Envelope{To: "a@shop.test"}, "x", "x"); err == nil || used() != 2 {
		t.Fatalf("没连上的要退回：%v %d", err, used())
	}
}

// brokenCounter 模拟数据库读不出来。
type brokenCounter struct {
	*Store
	failQuota bool
}

func (b brokenCounter) SendQuota(from string) (services.SendQuota, error) {
	if b.failQuota {
		return services.SendQuota{}, errors.New("disk I/O error")
	}
	return services.SendQuota{}, nil
}
func (brokenCounter) ReserveSend(string, string) (int64, error) {
	return 0, errors.New("disk I/O error")
}

// 数不出今天发了几封时，一封都不发，也不标成失败。
func TestCounterErrorMeansNoSend(t *testing.T) {
	for _, early := range []bool{true, false} {
		st, smtp := newTestStore(t), newFakeSMTP(t)
		m := limitedMailer(smtp, brokenCounter{st, early}, "me@send.test")
		id := newCampaignWithRecipients(t, st, emails("a", 2)...)
		sendNow(t, st, m, id)
		old := newCampaignWithRecipients(t, st, emails("f", 1)...)
		sentDaysAgo(t, st, old, 4)
		saveTwoSteps(t, st, old)
		runFollowups(st, m)
		if n := len(smtp.delivered()); n != 0 {
			t.Fatalf("读不出数量还发了 %d 封", n)
		}
		if got := countStatus(t, st, id); got["pending"] != 2 {
			t.Fatalf("没发的人应留在待发送：%v", got)
		}
		var logs int
		_ = st.db.QueryRow(`SELECT COUNT(*) FROM followup_logs`).Scan(&logs)
		if logs != 0 {
			t.Fatalf("跟进被记成了失败或占着位：%d", logs)
		}
	}
}

// 跟进到上限：今天反复检查也不算失败，第二天接着发，一个不少。第 2 封跟着往后推，不会和第 1 封挨着到。
func TestFollowupHeldByLimitLosesNobody(t *testing.T) {
	st, smtp := newTestStore(t), newFakeSMTP(t)
	m := limitedMailer(smtp, addSender(t, st, 1, "me@send.test", 2, false), "me@send.test")
	id := newCampaignWithRecipients(t, st, emails("a", 5)...)
	sentDaysAgo(t, st, id, 8) // 两封的天数都到了
	saveTwoSteps(t, st, id)
	for day, want := range []int{2, 4, 5} {
		runFollowups(st, m)
		if n := len(smtp.delivered()); n != want {
			t.Fatalf("第 %d 天共 %d 封，应为 %d：%v", day+1, n, want, smtp.delivered())
		}
		if n, err := st.FollowupsHeldToday(id); err != nil || n != 5-want {
			t.Fatalf("第 %d 天还剩 %d 位，应为 %d（%v）", day+1, n, 5-want, err)
		}
		nextDay(t, st)
	}
	noDuplicates(t, smtp.delivered())
	var logs int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM system_logs WHERE source = 'followup' AND message LIKE '%到每天的发信上限了%'`).Scan(&logs); err != nil || logs != 2 {
		t.Fatalf("每天只该记一次，记了 %d 次（%v）", logs, err)
	}
	// 第 1 天收到第 1 封的 2 位，隔 4 天（7 - 3）后才收第 2 封。
	nextDay(t, st)
	runFollowups(st, m)
	if n := len(smtp.delivered()); n != 7 {
		t.Fatalf("第 5 天共 %d 封，应为 7", n)
	}
}

// 按对方习惯时间发的：到上限后没发的人排到明天以后，不会每分钟反复取出来，也不挡别的邮箱。
func TestDailyLimitWithSTO(t *testing.T) {
	st, smtp := newTestStore(t), newFakeSMTP(t)
	me := addSender(t, st, 1, "me@send.test", 1, false)
	m := limitedMailer(smtp, me, "me@send.test")
	id := newCampaignWithRecipients(t, me, emails("a", 3)...)
	if err := st.SetCampaignSTOSchedule(id, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE recipients SET scheduled_at = datetime('now', '-1 minute')`); err != nil {
		t.Fatal(err)
	}
	runScheduler(st, m)
	if n := len(smtp.delivered()); n != 1 {
		t.Fatalf("发了 %d 封，应为 1", n)
	}
	if due, err := st.GetDueSTORecipients(50); err != nil || len(due) != 0 {
		t.Fatalf("还有 %d 位到点没排开（%v）", len(due), err)
	}
	tomorrow := services.NextDayStart(time.Now())
	for _, r := range statusByEmail(t, st, id) {
		if r.Status == "pending" && r.ScheduledAt.Before(tomorrow) {
			t.Fatalf("%s 排在今天 %v", r.Email, r.ScheduledAt)
		}
	}
	if h, _ := st.LimitHolds(); h[id].Left != 2 {
		t.Fatalf("%+v", h)
	}
	for range 2 {
		if _, err := st.db.Exec(`UPDATE recipients SET scheduled_at = datetime('now', '-1 minute') WHERE status = 'pending'`); err != nil {
			t.Fatal(err)
		}
		if _, err := st.db.Exec(`UPDATE mailbox_sends SET at = at - 86400`); err != nil {
			t.Fatal(err)
		}
		runScheduler(st, m)
	}
	noDuplicates(t, smtp.delivered())
	if s := campaignStatus(t, st, id); s != "sent" || len(smtp.delivered()) != 3 {
		t.Fatalf("%s，发了 %d 封", s, len(smtp.delivered()))
	}
}

// 分几天发的轮次，第二天发到一半重启：正在发的那封标成失败，剩下的接着发，不用再点。
func TestRestartWhileContinuing(t *testing.T) {
	st, smtp := newTestStore(t), newFakeSMTP(t)
	m := limitedMailer(smtp, addSender(t, st, 1, "me@send.test", 1, false), "me@send.test")
	id := newCampaignWithRecipients(t, st, emails("a", 3)...)
	sendNow(t, st, m, id)
	nextDay(t, st)
	if ok, err := st.ClaimScheduledCampaign(id); err != nil || !ok {
		t.Fatal(ok, err)
	}
	rs, _ := st.GetPendingRecipients(id)
	if ok, err := st.ClaimRecipientForSend(rs[0].ID); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if n, err := st.RecoverInterruptedSends(); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if s := campaignStatus(t, st, id); s != "scheduled" {
		t.Fatalf("重启后是 %s", s)
	}
	runScheduler(st, m)
	noDuplicates(t, smtp.delivered())
	if got := countStatus(t, st, id); got["failed"] != 1 || got["sent"] != 2 {
		t.Fatalf("%v", got)
	}
	// 没碰到过上限的轮次还是和以前一样，重启后回到草稿。
	plain := newCampaignWithRecipients(t, st, "x@plain.test")
	_ = st.UpdateCampaignStatus(plain, "sending")
	if _, err := st.RecoverInterruptedSends(); err != nil || campaignStatus(t, st, plain) != "draft" {
		t.Fatalf("%v %s", err, campaignStatus(t, st, plain))
	}
}

// A/B 测试组要分几天发：没发完之前不能定胜负。
func TestDailyLimitWithABTest(t *testing.T) {
	st, smtp := newTestStore(t), newFakeSMTP(t)
	m := limitedMailer(smtp, addSender(t, st, 1, "me@send.test", 6, false), "me@send.test")
	id := newCampaignWithRecipients(t, st, emails("a", 20)...)
	if _, _, _, err := st.SetupABTest(id, "B", "<p>b</p>", 24); err != nil {
		t.Fatal(err)
	}
	sendNow(t, st, m, id)
	if s := campaignStatus(t, st, id); s != "scheduled" {
		t.Fatalf("测试组没发完，是 %s", s)
	}
	if logs, err := st.ProcessABTests(time.Now().Add(1000 * time.Hour)); err != nil || len(logs) != 0 {
		t.Fatalf("测试组没发完就定了：%v %v", logs, err)
	}
	nextDay(t, st)
	runScheduler(st, m)
	if s, got := campaignStatus(t, st, id), countStatus(t, st, id); s != "ab_testing" || got["sent"] != 10 || got["ab_hold"] != 10 {
		t.Fatalf("%s %v", s, got)
	}
}

// AI 逐个写的轮次到上限后，第二天还是只发写好的，每人用自己的那封。
func TestDailyLimitWithAIPersonalized(t *testing.T) {
	st, smtp := newTestStore(t), newFakeSMTP(t)
	m := limitedMailer(smtp, addSender(t, st, 1, "me@send.test", 1, false), "me@send.test")
	id, err := st.CreateCampaign("ai", "占位", "<p>占位</p>", false, models.CampaignSourceAIPersonalized)
	if err != nil {
		t.Fatal(err)
	}
	for i, e := range emails("a", 3) {
		_ = st.AddRecipientForAI(id, e, "", "", fmt.Sprintf("t%d", i))
	}
	rs, _ := st.GetPendingRecipients(id)
	for i, r := range rs {
		status := models.GenStatusReady
		if i == 2 {
			status = models.GenStatusFailed
		}
		if err := st.UpdateRecipientGeneratedContent(r.ID, "主题 "+r.Email, "<p>给 "+r.Email+"</p>", status); err != nil {
			t.Fatal(err)
		}
	}
	_ = st.SetCampaignSchedule(id, time.Now().Add(-time.Minute))
	runScheduler(st, m)
	nextDay(t, st)
	runScheduler(st, m)
	if got := smtp.delivered(); !reflect.DeepEqual(got, []string{rs[0].Email, rs[1].Email}) {
		t.Fatalf("发给了 %v", got)
	}
	var subject string
	_ = st.db.QueryRow(`SELECT sent_subject FROM recipients WHERE id = ?`, rs[1].ID).Scan(&subject)
	if subject != "主题 "+rs[1].Email {
		t.Fatalf("第二天的信用错了内容：%q", subject)
	}
}

// 预热按发过开发信的天数往上加，没发信的日子和只回复客户的日子不算。
func TestWarmupGrowsBySendingDays(t *testing.T) {
	st := newTestStore(t)
	me := addSender(t, st, 1, "me@send.test", 22, true)
	now := time.Now()
	at := func(days int) time.Time { return now.AddDate(0, 0, days) }
	for _, c := range []struct{ day, cap, warm int }{{0, 10, 1}, {1, 15, 2}, {5, 20, 3}, {6, 22, 4}, {30, 22, 4}} {
		q, err := me.sendQuotaAt("me@send.test", at(c.day))
		if err != nil || q.Today != c.cap || q.WarmupDay != c.warm {
			t.Fatalf("第 %d 天：%+v，应为 %d 封、第 %d 天（%v）", c.day, q, c.cap, c.warm, err)
		}
		if _, err := me.reserveSendAt("me@send.test", services.SendOutreach, at(c.day)); err != nil {
			t.Fatal(err)
		}
		// 当天发了信，当天的上限不变。
		if q, _ := me.sendQuotaAt("me@send.test", at(c.day)); q.Today != c.cap || q.Used != 1 {
			t.Fatalf("发了一封后：%+v", q)
		}
		_, _ = me.reserveSendAt("me@send.test", services.SendReply, at(c.day+2))
	}
	// 再存一次，预热不从头算；换了邮箱，从第一天算起。
	_ = st.SetSendLimit(1, SendLimit{Limit: 22, Warmup: true})
	if q, _ := me.sendQuotaAt("me@send.test", at(31)); q.Today != 22 {
		t.Fatalf("%+v", q)
	}
	if q, _ := me.sendQuotaAt("new@send.test", at(31)); q.Today != 10 {
		t.Fatalf("%+v", q)
	}
}

// 两个人用同一个邮箱，合在一起数，按小的上限；停用的人不算。
func TestSharedMailboxUsesSmallerLimit(t *testing.T) {
	st := newTestStore(t)
	a, b := addSender(t, st, 1, "team@send.test", 5, false), addSender(t, st, 2, "Team@send.test", 0, false)
	if _, err := a.ReserveSend("team@send.test", services.SendOutreach); err != nil {
		t.Fatal(err)
	}
	if q, err := b.MySendQuota(); err != nil || q.Today != 5 || q.Used != 1 {
		t.Fatalf("%+v %v", q, err)
	}
	_, _ = st.db.Exec(`UPDATE users SET status = 'disabled' WHERE id = 1`)
	if q, _ := b.MySendQuota(); q.Limited() {
		t.Fatalf("%+v", q)
	}
}

// 全新安装时第一个邮箱默认每天 100 封，改成不限制后换邮箱也不会变回来；升级来的不限制。
func TestDefaultLimitOnlyForNewInstall(t *testing.T) {
	st := newTestStore(t)
	add := func(id int64) {
		if _, err := st.db.Exec(`INSERT INTO users (id, email, name, role, webauthn_handle, created_at) VALUES (?, ?, 'x', 'member', ?, 0)`, id, fmt.Sprint(id), []byte{byte(id)}); err != nil {
			t.Fatal(err)
		}
		if err := st.SaveSignature(id, "x", ""); err != nil {
			t.Fatal(err)
		}
	}
	save := func(id int64, from string) int {
		if err := st.SaveMailbox(&Mailbox{UserID: id, From: from, SMTPHost: "h", SMTPPort: 25}); err != nil {
			t.Fatal(err)
		}
		l, err := st.GetSendLimit(id)
		if err != nil {
			t.Fatal(err)
		}
		return l.Limit
	}
	add(1)
	if n := save(1, "a@send.test"); n != services.SuggestedDailyLimit {
		t.Fatalf("默认 %d", n)
	}
	_ = st.SetSendLimit(1, SendLimit{})
	if n := save(1, "b@send.test"); n != 0 {
		t.Fatalf("改成不限制后又变回 %d", n)
	}
	_, _ = st.db.Exec(`DELETE FROM app_settings WHERE key = 'new_mailbox_daily_limit'`)
	add(2)
	if n := save(2, "c@send.test"); n != 0 {
		t.Fatalf("升级来的应不限制，实际 %d", n)
	}
}

func TestQuotaDays(t *testing.T) {
	for _, c := range []struct {
		q       services.SendQuota
		n, want int
	}{
		{services.SendQuota{}, 5000, 1},
		{services.SendQuota{Limit: 100, Today: 100}, 100, 1},
		{services.SendQuota{Limit: 100, Today: 100, Used: 30}, 71, 2},
		{services.SendQuota{Limit: 100, Today: 100, Used: 100}, 100, 1},
		{services.SendQuota{Limit: 100, Today: 100, Used: 100}, 201, 3},
		{services.SendQuota{Limit: 100, Today: 10, WarmupDay: 1}, 45, 3},                    // 10 + 15 + 20
		{services.SendQuota{Limit: 100, Today: 10, WarmupDay: 1}, 46, 4},                    // 再多一封就要 4 天
		{services.SendQuota{Limit: 20, Today: 10, WarmupDay: 1}, 10 + 15 + 20 + 1, 4},       // 到顶后每天一样
		{services.SendQuota{Limit: 20, Today: 10, Used: 10, WarmupDay: 1}, 15 + 20, 2},      // 今天发满了
		{services.SendQuota{Limit: 5000, Today: 10, WarmupDay: 1}, 1 << 30, 1 << 30 / 5000}, // 不会死循环
	} {
		got := c.q.Days(c.n)
		if c.n == 1<<30 {
			if got < c.want {
				t.Errorf("%+v", got)
			}
		} else if got != c.want {
			t.Errorf("%+v 发 %d 封算出 %d 天，应为 %d", c.q, c.n, got, c.want)
		}
	}
}
