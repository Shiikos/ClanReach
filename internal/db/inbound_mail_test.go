package db

import "testing"

// at3 造一个停在 00003 的库。
func at3(t *testing.T, stmts ...string) string { return atVersion(t, 3, stmts...) }

// 升级前发的信：第一封和系统里的回信都能按 Message-ID 找到；没寄出的不补。
func TestSentMessagesBackfill(t *testing.T) {
	path := at3(t,
		`INSERT INTO campaigns (id, name, subject, html_body, owner_user_id) VALUES (1, 'a', 's', 'b', 7)`,
		`INSERT INTO recipients (id, campaign_id, email, tracking_token, status, sent_at, message_id, to_addr, cc) VALUES
			(1, 1, 'cc@shop.test', 't1', 'sent', '2026-01-02 03:04:05', '<ABC@us.test>', 'to@shop.test', 'cc@shop.test, x@shop.test'),
			(2, 1, 'b@shop.test', 't2', 'failed', NULL, '<never@us.test>', '', '')`,
		`INSERT INTO unsubscribe_links (recipient_id, code, email) VALUES (1, 'k', 'real@shop.test')`,
		`INSERT INTO inbound_replies (id, source_id, recipient_id, campaign_id, contact_email, mailbox_user_id) VALUES (1, 9, 1, 1, 'to@shop.test', 7)`,
		`INSERT INTO inbound_answers (inbound_reply_id, body, message_id, sent_at) VALUES (1, 'hi', '<ans@us.test>', '2026-01-03 03:04:05')`)
	conn := openMust(t, path)
	defer conn.Close()
	want := `["<abc@us.test>" "first" "real@shop.test" "cc@shop.test,x@shop.test" '\a']
["<ans@us.test>" "reply" "to@shop.test" "" '\a']
`
	if got := dump(t, conn, `SELECT message_id, kind, to_addr, cc, user_id FROM sent_messages ORDER BY message_id`); got != want {
		t.Fatalf("补出来的：\n%s应为：\n%s", got, want)
	}
	if n := len(backupsOf(t, path)); n != 1 {
		t.Fatalf("升级前应留 1 份备份，有 %d 份", n)
	}
}

// 升级后收件箱的进度和旧回信都不变。
func TestInboundMailUpgradeKeepsProgress(t *testing.T) {
	path := at3(t,
		`INSERT INTO users (id, email, name, role, status, webauthn_handle, created_at) VALUES (7, 'u@us.test', 'U', 'admin', 'active', x'01', 0)`,
		`INSERT INTO mailboxes (user_id, from_email, imap_host, imap_user, poll_validity, poll_uid) VALUES (7, 'u@us.test', 'imap.test', 'u', 11, 222)`,
		`INSERT INTO inbound_replies (id, source_id, recipient_id, campaign_id, contact_email, body, mailbox_user_id) VALUES (1, 9, 1, 1, 'to@shop.test', 'hello', 7)`)
	for range 2 {
		conn := openMust(t, path)
		if got, want := dump(t, conn, `SELECT m.poll_validity, m.poll_uid, i.body, i.contact_email FROM mailboxes m, inbound_replies i`), "['\\v' 'Þ' \"hello\" \"to@shop.test\"]\n"; got != want {
			t.Fatalf("%s应为 %s", got, want)
		}
		if n := scanInt(t, conn, `SELECT COUNT(*) FROM mail_folders`) + scanInt(t, conn, `SELECT COUNT(*) FROM inbound_reply_info`); n != 0 {
			t.Fatal(n)
		}
		conn.Close()
	}
}
