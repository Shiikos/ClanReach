package store

import (
	"testing"
	"time"
)

// #9：客户来信只会把已经发给他的邮件标成已回复，还没发出的不受影响。
func TestMarkRepliedOnlyAffectsSentRecipients(t *testing.T) {
	st := newTestStore(t)
	sentID := newCampaignWithRecipients(t, st, "Buyer@Example.com")
	pendingID := newCampaignWithRecipients(t, st, "buyer@example.com")

	sent, _ := st.ListRecipients(sentID)
	if err := st.MarkRecipientSent(sent[0].ID); err != nil {
		t.Fatal(err)
	}

	n, err := st.MarkRecipientReplied("buyer@example.com", time.Now().Add(time.Minute))
	if err != nil || n != 1 {
		t.Fatalf("应只标记 1 个已发出的收件人: n=%d err=%v", n, err)
	}
	pending, _ := st.ListRecipients(pendingID)
	if pending[0].Status != "pending" {
		t.Fatalf("待发送的收件人不应被标成已回复，实际 %s", pending[0].Status)
	}
	sent, _ = st.ListRecipients(sentID)
	if sent[0].Status != "replied" {
		t.Fatalf("已发出的收件人应为 replied，实际 %s", sent[0].Status)
	}

	// 打开记录不能把「已回复」改回「已读」。
	if _, err := st.RecordRead(sent[0].ID, "1.1.1.1", "ua"); err != nil {
		t.Fatal(err)
	}
	sent, _ = st.ListRecipients(sentID)
	if sent[0].Status != "replied" {
		t.Fatalf("打开记录覆盖了已回复状态: %s", sent[0].Status)
	}
}

// 发信之前就来的邮件不算回复。
func TestMailBeforeSendIsNotAReply(t *testing.T) {
	st := newTestStore(t)
	id := newCampaignWithRecipients(t, st, "c@example.com")
	list, _ := st.ListRecipients(id)
	_ = st.MarkRecipientSent(list[0].ID)
	n, err := st.MarkRecipientReplied("c@example.com", time.Now().Add(-24*time.Hour))
	if err != nil || n != 0 {
		t.Fatalf("发信前收到的邮件不应算回复: n=%d err=%v", n, err)
	}
}

func TestIMAPPollStateRoundTrip(t *testing.T) {
	st := newTestStore(t)
	if _, err := st.db.Exec(`INSERT INTO users (id, email, name, role, webauthn_handle, created_at) VALUES (1, 'a@b.c', 'A', 'admin', x'01', 0)`); err != nil {
		t.Fatal(err)
	}
	st = st.As(1)
	if err := st.SaveSignature(1, "", ""); err != nil {
		t.Fatal(err)
	}
	v, u, err := st.GetIMAPPollState()
	if err != nil || v != 0 || u != 0 {
		t.Fatalf("初始应为 0: %d %d %v", v, u, err)
	}
	if err := st.SetIMAPPollState(123, 456); err != nil {
		t.Fatal(err)
	}
	v, u, _ = st.GetIMAPPollState()
	if v != 123 || u != 456 {
		t.Fatalf("got %d:%d", v, u)
	}
}
