package store

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"clanreach/internal/models"
	"clanreach/internal/services"
)

// fakeSMTP 是一个最小的 SMTP 服务器，记录每个 RCPT TO 地址。
type fakeSMTP struct {
	ln   net.Listener
	mu   sync.Mutex
	rcpt []string
	// reject 里的地址在 RCPT 阶段返回 550，模拟地址不存在。
	reject map[string]bool
	// onData 在收完整封信后调用，返回要回的话；返回空表示不回应、直接断开。
	onData func(to string) string
}

func newFakeSMTP(t *testing.T) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	f := &fakeSMTP{ln: ln}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return f
}

func (f *fakeSMTP) serve(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	fmt.Fprint(c, "220 fake ESMTP\r\n")
	inData, to := false, ""
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		if inData {
			if line == "." {
				inData = false
				reply := "250 queued"
				if f.onData != nil {
					reply = f.onData(to)
				}
				if reply == "" {
					return
				}
				fmt.Fprint(c, reply+"\r\n")
			}
			continue
		}
		cmd := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
			fmt.Fprint(c, "250 fake\r\n")
		case strings.HasPrefix(cmd, "RCPT TO:"):
			addr := strings.Trim(strings.TrimSpace(line[len("RCPT TO:"):]), "<>")
			if f.reject[addr] {
				fmt.Fprint(c, "550 5.1.1 Mailbox not found\r\n")
				continue
			}
			to = addr
			f.mu.Lock()
			f.rcpt = append(f.rcpt, addr)
			f.mu.Unlock()
			// 让发送慢一点，放大并发窗口。
			time.Sleep(20 * time.Millisecond)
			fmt.Fprint(c, "250 ok\r\n")
		case cmd == "DATA":
			inData = true
			fmt.Fprint(c, "354 go\r\n")
		case cmd == "QUIT":
			fmt.Fprint(c, "221 bye\r\n")
			return
		default:
			fmt.Fprint(c, "250 ok\r\n")
		}
	}
}

func (f *fakeSMTP) mailer() *services.Mailer {
	addr := f.ln.Addr().(*net.TCPAddr)
	return &services.Mailer{Host: "127.0.0.1", Port: addr.Port, From: "noreply@example.com", Security: services.SecurityNone}
}

func (f *fakeSMTP) delivered() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.rcpt...)
}

func TestMain(m *testing.M) {
	// 测试里不需要按 Microsoft 365 的上限慢慢发。
	services.MinSendIntervalMs = 1
	os.Exit(m.Run())
}

func newCampaignWithRecipients(t *testing.T, st *Store, emails ...string) int64 {
	t.Helper()
	id, err := st.CreateCampaign("测试活动", "主题", "<p>正文</p>", false, "manual")
	if err != nil {
		t.Fatalf("CreateCampaign: %v", err)
	}
	for i, e := range emails {
		if err := st.AddRecipient(id, e, "", fmt.Sprintf("tok-%d-%d", id, i)); err != nil {
			t.Fatalf("AddRecipient: %v", err)
		}
	}
	return id
}

func campaignStatus(t *testing.T, st *Store, id int64) string {
	t.Helper()
	c, err := st.GetCampaign(id)
	if err != nil {
		t.Fatalf("GetCampaign: %v", err)
	}
	return c.Status
}

// #2：双击发送 / 手动发送撞上定时任务时，同一个收件人只能被投递一次。
func TestConcurrentBatchesDeliverEachRecipientOnce(t *testing.T) {
	st := newTestStore(t)
	smtp := newFakeSMTP(t)
	id := newCampaignWithRecipients(t, st, "a@example.com", "b@example.com", "c@example.com")
	if err := st.UpdateCampaignStatus(id, "sending"); err != nil {
		t.Fatal(err)
	}
	recipients, err := st.GetPendingRecipients(id)
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			services.SendCampaignBatch(st, smtp.mailer(), "http://localhost", 1, id, "主题", "<p>正文</p>", recipients)
		}()
	}
	wg.Wait()

	got := smtp.delivered()
	if len(got) != 3 {
		t.Fatalf("每个收件人应只投递一次，实际投递 %d 次: %v", len(got), got)
	}
	if s := campaignStatus(t, st, id); s != "sent" {
		t.Fatalf("全部发完后活动应为 sent，实际 %s", s)
	}
}

func TestManualSendClaimRejectsSecondClick(t *testing.T) {
	st := newTestStore(t)
	id := newCampaignWithRecipients(t, st, "a@example.com")

	ok, err := st.ClaimCampaignForManualSend(id)
	if err != nil || !ok {
		t.Fatalf("第一次点击应成功: ok=%v err=%v", ok, err)
	}
	ok, err = st.ClaimCampaignForManualSend(id)
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("活动已在发送中，第二次点击应被拒绝")
	}
}

// #3：有收件人发送失败时，活动不能一直停在「发送中」，失败的收件人可以重试。
func TestFailedSendSettlesCampaignAndCanRetry(t *testing.T) {
	st := newTestStore(t)
	smtp := newFakeSMTP(t)
	id := newCampaignWithRecipients(t, st, "a@example.com", "b@example.com")
	if ok, _ := st.ClaimCampaignForManualSend(id); !ok {
		t.Fatal("claim failed")
	}
	recipients, _ := st.GetPendingRecipients(id)

	broken := &services.Mailer{} // 没有配置 SMTP，每封都会失败
	services.SendCampaignBatch(st, broken, "http://localhost", 1, id, "主题", "<p>正文</p>", recipients)

	if s := campaignStatus(t, st, id); s != "sent" {
		t.Fatalf("没有待发送的收件人后活动应结束为 sent，实际 %s", s)
	}
	stats, _ := st.GetCampaignStats(id)
	if stats.Failed != 2 || stats.Pending != 0 || stats.Sending != 0 {
		t.Fatalf("应有 2 个失败收件人: %+v", stats)
	}
	list, _ := st.ListRecipients(id)
	if list[0].Status != "failed" || list[0].LastError == "" {
		t.Fatalf("失败收件人应记录原因: %+v", list[0])
	}

	n, err := st.RetryFailedRecipients(id)
	if err != nil || n != 2 {
		t.Fatalf("RetryFailedRecipients: n=%d err=%v", n, err)
	}
	if s := campaignStatus(t, st, id); s != "draft" {
		t.Fatalf("重试后活动应回到草稿等待发送，实际 %s", s)
	}

	if ok, _ := st.ClaimCampaignForManualSend(id); !ok {
		t.Fatal("重试后应能再次发送")
	}
	recipients, _ = st.GetPendingRecipients(id)
	services.SendCampaignBatch(st, smtp.mailer(), "http://localhost", 1, id, "主题", "<p>正文</p>", recipients)
	if got := smtp.delivered(); len(got) != 2 {
		t.Fatalf("重试应投递 2 封，实际 %v", got)
	}
	stats, _ = st.GetCampaignStats(id)
	if stats.Sent != 2 || stats.Failed != 0 {
		t.Fatalf("重试后应全部发出: %+v", stats)
	}
}

func TestRetryRejectedWhileSending(t *testing.T) {
	st := newTestStore(t)
	id := newCampaignWithRecipients(t, st, "a@example.com")
	_ = st.UpdateCampaignStatus(id, "sending")
	if _, err := st.RetryFailedRecipients(id); !errors.Is(err, ErrCampaignBusy) {
		t.Fatalf("发送中的活动不应允许重试，got %v", err)
	}
}

// 读不到设置等原因一封都没发时，活动回到草稿，而不是被标成已发送。
func TestSettleWithPendingReturnsToDraft(t *testing.T) {
	st := newTestStore(t)
	id := newCampaignWithRecipients(t, st, "a@example.com")
	_ = st.UpdateCampaignStatus(id, "sending")
	if err := st.SettleCampaignAfterBatch(id); err != nil {
		t.Fatal(err)
	}
	if s := campaignStatus(t, st, id); s != "draft" {
		t.Fatalf("还有待发送的收件人时应回到草稿，实际 %s", s)
	}
}

// #4：智能发送 (STO) 的收件人失败后，不能每分钟被定时任务再发一次。
func TestSTOFailedRecipientIsNotPickedAgain(t *testing.T) {
	st := newTestStore(t)
	id := newCampaignWithRecipients(t, st, "a@example.com", "b@example.com")
	past := time.Now().Add(-time.Hour).UTC().Format("2006-01-02 15:04:05")
	if _, err := st.db.Exec(`UPDATE campaigns SET status = 'scheduled', schedule_mode = ? WHERE id = ?`, models.ScheduleModeSTO, id); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE recipients SET scheduled_at = ? WHERE campaign_id = ?`, past, id); err != nil {
		t.Fatal(err)
	}
	// 只让 a 到期，b 排在明天。
	future := time.Now().Add(24 * time.Hour).UTC().Format("2006-01-02 15:04:05")
	if _, err := st.db.Exec(`UPDATE recipients SET scheduled_at = ? WHERE email = 'b@example.com'`, future); err != nil {
		t.Fatal(err)
	}

	due, err := st.GetDueSTORecipients(50)
	if err != nil || len(due) != 1 {
		t.Fatalf("应有 1 个到期收件人: %d %v", len(due), err)
	}
	_ = st.MarkCampaignSendingIfNeeded(id)
	services.SendCampaignBatch(st, &services.Mailer{}, "http://localhost", 1, id, "主题", "<p>正文</p>", []models.Recipient{due[0].Recipient})

	due, err = st.GetDueSTORecipients(50)
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 0 {
		t.Fatalf("失败的收件人不应再次到期: %+v", due)
	}
	if s := campaignStatus(t, st, id); s != "sending" {
		t.Fatalf("STO 活动还有排在后面的收件人，应保持 sending，实际 %s", s)
	}
}

// 服务在发送过程中重启：卡在 sending 的收件人标为失败，活动不再停在「发送中」。
func TestRecoverInterruptedSends(t *testing.T) {
	st := newTestStore(t)
	id := newCampaignWithRecipients(t, st, "a@example.com", "b@example.com")
	_ = st.UpdateCampaignStatus(id, "sending")
	list, _ := st.ListRecipients(id)
	if ok, _ := st.ClaimRecipientForSend(list[0].ID); !ok {
		t.Fatal("claim failed")
	}

	n, err := st.RecoverInterruptedSends()
	if err != nil || n != 1 {
		t.Fatalf("应整理 1 个中断的收件人: n=%d err=%v", n, err)
	}
	stats, _ := st.GetCampaignStats(id)
	if stats.Failed != 1 || stats.Pending != 1 || stats.Sending != 0 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
	if s := campaignStatus(t, st, id); s != "draft" {
		t.Fatalf("重启后活动应回到草稿，实际 %s", s)
	}
}

// 对方服务器拒收的地址记为退信（不是普通失败），不会被「重试失败的收件人」放回去。
func TestRejectedAddressIsMarkedBounced(t *testing.T) {
	st := newTestStore(t)
	smtp := newFakeSMTP(t)
	smtp.reject = map[string]bool{"nobody@example.com": true}
	id := newCampaignWithRecipients(t, st, "nobody@example.com", "ok@example.com")
	if ok, _ := st.ClaimCampaignForManualSend(id); !ok {
		t.Fatal("claim failed")
	}
	recipients, _ := st.GetPendingRecipients(id)
	services.SendCampaignBatch(st, smtp.mailer(), "http://localhost", 1, id, "主题", "<p>正文</p>", recipients)

	list, _ := st.ListRecipients(id)
	status := map[string]string{}
	for _, r := range list {
		status[r.Email] = r.Status
	}
	if status["nobody@example.com"] != "bounced" || status["ok@example.com"] != "sent" {
		t.Fatalf("unexpected statuses: %v", status)
	}
	if n, _ := st.RetryFailedRecipients(id); n != 0 {
		t.Fatalf("退信不应被重试放回，got %d", n)
	}
}
