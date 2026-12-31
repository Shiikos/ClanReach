package store

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"clanreach/internal/db"
	"clanreach/internal/models"
	"clanreach/internal/services"
)

// 一次 DATA 之后就断开的服务器：收下了信，但我们收不到回应。
func hangUp(string) string { return "" }

func statusByEmail(t *testing.T, st *Store, id int64) map[string]models.Recipient {
	t.Helper()
	list, err := st.ListRecipients(id)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]models.Recipient{}
	for _, r := range list {
		out[r.Email] = r
	}
	return out
}

func hasSystemLog(t *testing.T, st *Store, text string) bool {
	t.Helper()
	var n int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM system_logs WHERE message LIKE '%' || ? || '%'`, text).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n > 0
}

// runFollowups 让定时任务连着检查很多次，每次都像过了一小时。
func runFollowups(st services.StoreInterface, m *services.Mailer) {
	sch := services.NewScheduler(st, m, nil, "http://x")
	sch.CheckInterval = 20 * time.Millisecond
	sch.Start()
	time.Sleep(700 * time.Millisecond)
	sch.Stop()
	time.Sleep(100 * time.Millisecond)
}

// 首封信结果不明：只投一次，标成失败并说明要先确认，后面的人照常发。
func TestFirstMailUnknownDelivery(t *testing.T) {
	st, smtp := newTestStore(t), newFakeSMTP(t)
	smtp.onData = func(to string) string {
		if to == "a@example.com" {
			return ""
		}
		return "250 ok"
	}
	id := newCampaignWithRecipients(t, st, "a@example.com", "b@example.com")
	rs, _ := st.GetPendingRecipients(id)
	services.SendCampaignBatch(st, smtp.mailer(), "http://x", 1, id, "主题", "<p>正文</p>", rs)
	if got := smtp.delivered(); !reflect.DeepEqual(got, []string{"a@example.com", "b@example.com"}) {
		t.Fatalf("投递了 %v", got)
	}
	m := statusByEmail(t, st, id)
	if a := m["a@example.com"]; a.Status != "failed" || !strings.Contains(a.LastError, "请确认对方没有收到后再重试") {
		t.Fatalf("%s %q", a.Status, a.LastError)
	}
	if m["b@example.com"].Status != "sent" {
		t.Fatalf("后面的人没发出：%s", m["b@example.com"].Status)
	}
}

// 同一家店有两行：TO 那一行结果不明时，另一行不能再给 TO 发一封。
func TestUnknownDeliveryBlocksSameStoreRow(t *testing.T) {
	st, smtp := newTestStore(t), newFakeSMTP(t)
	smtp.onData = hangUp
	a, b := oldEmailShop(t, st, "to@shop.com"), oldEmailShop(t, st, "cc@shop.com")
	if err := st.MoveContactToAccount(b.ID, a.AccountID); err != nil {
		t.Fatal(err)
	}
	if err := st.SetAccountMailRoles(a.AccountID, "to@shop.com", []string{"cc@shop.com"}); err != nil {
		t.Fatal(err)
	}
	id := newCampaignWithRecipients(t, st, "to@shop.com", "cc@shop.com")
	rs, _ := st.GetPendingRecipients(id)
	services.SendCampaignBatch(st, smtp.mailer(), "http://x", 1, id, "主题", "<p>正文</p>", rs)
	if got := smtp.delivered(); !reflect.DeepEqual(got, []string{"to@shop.com", "cc@shop.com"}) { // 一封信：TO 加抄送
		t.Fatalf("投递了 %v", got)
	}
}

// 跟进信结果不明：以后每次检查都不再发，也不当成「收到了第 1 封」。
func TestFollowupUnknownDeliverySentOnce(t *testing.T) {
	st, smtp := newTestStore(t), newFakeSMTP(t)
	smtp.onData = hangUp
	id := newCampaignWithRecipients(t, st, "a@example.com")
	sentDaysAgo(t, st, id, 8)
	saveTwoSteps(t, st, id)
	runFollowups(st, smtp.mailer())
	if got := smtp.delivered(); len(got) != 1 {
		t.Fatalf("客户收到 %d 封", len(got))
	}
	if !hasSystemLog(t, st, "无法确认是否已送达") {
		t.Fatal("没写系统日志")
	}
}

// 服务器明确回 4xx：确定没收下，照旧重试，最多 3 次。
func TestFollowupTemporaryRejectRetries(t *testing.T) {
	st, smtp := newTestStore(t), newFakeSMTP(t)
	smtp.onData = func(string) string { return "451 try later" }
	followupCampaign(t, st, "a@example.com")
	runFollowups(st, smtp.mailer())
	if got := smtp.delivered(); len(got) != 3 {
		t.Fatalf("试了 %d 次", len(got))
	}
}

// 信发出去了、但写不进记录：接着检查和重启之后都不能再发。
func TestFollowupNotResentWhenRecordFails(t *testing.T) {
	st, smtp := newTestStore(t), newFakeSMTP(t)
	followupCampaign(t, st, "a@example.com")
	for _, op := range []string{"INSERT", "UPDATE"} {
		if _, err := st.db.Exec(`CREATE TRIGGER fail_` + op + ` BEFORE ` + op + ` ON followup_logs WHEN NEW.status = 'sent' BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
			t.Fatal(err)
		}
	}
	runFollowups(st, smtp.mailer())
	runFollowups(st, smtp.mailer())
	if got := smtp.delivered(); len(got) != 1 {
		t.Fatalf("客户收到 %d 封", len(got))
	}
}

// 发第一封时，后面的人退订、回信、退信、外出：都不再发。
func TestFollowupRechecksBeforeEachSend(t *testing.T) {
	st, smtp := newTestStore(t), newFakeSMTP(t)
	id := followupCampaign(t, st, "a@example.com", "unsub@example.com", "reply@example.com", "bounce@example.com", "away@example.com", "last@example.com")
	rows := statusByEmail(t, st, id)
	smtp.onData = func(to string) string {
		if to == "a@example.com" {
			_, e1 := st.MarkRecipientReplied("reply@example.com", time.Now())
			_, e2 := st.PostponeFollowups("away@example.com", time.Now().Add(240*time.Hour))
			if err := errors.Join(e1, e2, st.AddDoNotContact("unsub@example.com", "test"), st.MarkRecipientBounced(rows["bounce@example.com"].ID, "550")); err != nil {
				t.Error(err)
			}
		}
		return "250 ok"
	}
	runFollowups(st, smtp.mailer())
	if got := smtp.delivered(); !reflect.DeepEqual(got, []string{"a@example.com", "last@example.com"}) {
		t.Fatalf("发给了 %v", got)
	}
}

// 发到一半关掉自动跟进：剩下的不发。
func TestFollowupStopsWhenTurnedOff(t *testing.T) {
	st, smtp := newTestStore(t), newFakeSMTP(t)
	id := followupCampaign(t, st, "a@example.com", "b@example.com")
	smtp.onData = func(string) string {
		if err := st.SaveCampaignFollowups(id, false, nil); err != nil {
			t.Error(err)
		}
		return "250 ok"
	}
	runFollowups(st, smtp.mailer())
	if got := smtp.delivered(); len(got) != 1 {
		t.Fatalf("发给了 %v", got)
	}
}

// brokenPlan 模拟算 TO / 抄送时读库失败。
type brokenPlan struct{ *Store }

func (brokenPlan) MailPlan(email string) (string, []string, error) {
	return email, nil, errors.New("disk I/O error")
}

// 算不出该发给谁时这次不发，不标成失败，以后还能发。
func TestMailPlanErrorDefersSend(t *testing.T) {
	st, smtp := newTestStore(t), newFakeSMTP(t)
	id := newCampaignWithRecipients(t, st, "a@example.com")
	if ok, err := st.ClaimCampaignForManualSend(id); !ok || err != nil {
		t.Fatal(ok, err)
	}
	rs, _ := st.GetPendingRecipients(id)
	services.SendCampaignBatch(brokenPlan{st}, smtp.mailer(), "http://x", 1, id, "主题", "<p>正文</p>", rs)
	if got := smtp.delivered(); len(got) != 0 {
		t.Fatalf("还是发了 %v", got)
	}
	if s := statusByEmail(t, st, id)["a@example.com"].Status; s != "pending" || campaignStatus(t, st, id) != "draft" {
		t.Fatalf("收件人 %s，活动 %s", s, campaignStatus(t, st, id))
	}
	services.SendCampaignBatch(st, smtp.mailer(), "http://x", 1, id, "主题", "<p>正文</p>", rs)
	if got := smtp.delivered(); len(got) != 1 {
		t.Fatalf("恢复后应能发出：%v", got)
	}
}

func TestMailPlanErrorDefersFollowup(t *testing.T) {
	st, smtp := newTestStore(t), newFakeSMTP(t)
	followupCampaign(t, st, "a@example.com")
	runFollowups(brokenPlan{st}, smtp.mailer())
	if got := smtp.delivered(); len(got) != 0 {
		t.Fatalf("还是发了 %v", got)
	}
	runFollowups(st, smtp.mailer())
	if got := smtp.delivered(); len(got) != 1 {
		t.Fatalf("恢复后应发一封：%v", got)
	}
}

// 同时占位只有一个成功；重启后占了位没结果的标成「无法确认」，写日志，不再发，也不接着发第 2 封。
func TestClaimFollowupAndRecover(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db")) // 用文件库，多个连接真的同时抢
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	st, smtp := New(conn), newFakeSMTP(t)
	id := newCampaignWithRecipients(t, st, "a@example.com")
	sentDaysAgo(t, st, id, 8)
	fs := saveTwoSteps(t, st, id)
	rid := statusByEmail(t, st, id)["a@example.com"].ID

	wins := make(chan bool, 8)
	for range cap(wins) {
		go func() {
			ok, err := st.ClaimFollowup(rid, fs[0].ID, "a@example.com")
			if err != nil {
				t.Error(err)
			}
			wins <- ok
		}()
	}
	n := 0
	for range cap(wins) {
		if <-wins {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("占位成功 %d 次", n)
	}

	if n, err := st.RecoverInterruptedFollowups(); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if !hasSystemLog(t, st, "第 1 封跟进信发给 a@example.com：发送过程中服务重启") {
		t.Fatal("没写系统日志")
	}
	runFollowups(st, smtp.mailer())
	if got := smtp.delivered(); len(got) != 0 {
		t.Fatalf("重启后又发了 %v", got)
	}
	all, err := st.ListCampaignFollowups(id)
	if err != nil || all[0].UnknownCount != 1 || all[0].SentCount != 0 {
		t.Fatalf("%+v %v", all, err)
	}
	if n, err := st.RecoverInterruptedFollowups(); n != 0 || err != nil {
		t.Fatal("整理过的不应再整理", n, err)
	}
}

// 实际要发给的邮箱（不一定是名单里那个）刚退订，也占不了位。
func TestClaimFollowupChecksActualTO(t *testing.T) {
	st := newTestStore(t)
	id := followupCampaign(t, st, "old@example.com")
	fs, _ := st.GetActiveFollowups()
	if err := st.AddDoNotContact("new@example.com", "test"); err != nil {
		t.Fatal(err)
	}
	if ok, err := st.ClaimFollowup(statusByEmail(t, st, id)["old@example.com"].ID, fs[0].ID, "New@example.com"); ok || err != nil {
		t.Fatal(ok, err)
	}
}

// 老库的 followup_logs 没有 status、error，还可能有重复记录：能正常升级，记录都在，发过的不再发。
func TestFollowupLogsFromOldDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	open := func() *Store {
		conn, err := db.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		return New(conn)
	}
	st := open()
	id := followupCampaign(t, st, "a@example.com", "b@example.com")
	fs, _ := st.GetActiveFollowups()
	rows := statusByEmail(t, st, id)
	aid, bid := rows["a@example.com"].ID, rows["b@example.com"].ID
	for _, q := range []string{
		`ALTER TABLE followup_logs DROP COLUMN status`,
		`ALTER TABLE followup_logs DROP COLUMN error`,
	} {
		if _, err := st.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if _, err := st.db.Exec(`INSERT INTO followup_logs (recipient_id, followup_id) VALUES (?, ?)`, aid, fs[0].ID); err != nil {
			t.Fatal(err)
		}
	}
	st.db.Close()

	st = open()
	defer st.db.Close()
	var n int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM followup_logs`).Scan(&n); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if ok, err := st.ClaimFollowup(aid, fs[0].ID, "a@example.com"); ok || err != nil {
		t.Fatal("发过的又占上了", err)
	}
	if ok, err := st.ClaimFollowup(bid, fs[0].ID, "b@example.com"); !ok || err != nil {
		t.Fatal("没发过的应能占位", err)
	}
}
