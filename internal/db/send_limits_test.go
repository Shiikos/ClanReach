package db

import (
	"path/filepath"
	"testing"
)

const defaultLimitSQL = `SELECT COUNT(*) FROM app_settings WHERE key = 'new_mailbox_daily_limit'`

// 升级来的库不设上限，今天已经发过的算进今天，再打开不重复算。
func TestSendLimitsUpgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v3.db")
	conn := openMust(t, path)
	if n := scanInt(t, conn, defaultLimitSQL); n != 1 {
		t.Fatal("全新安装应有默认上限")
	}
	mustExec(t, conn, `DELETE FROM app_settings`,
		`DROP TABLE mailbox_limits`, `DROP TABLE campaign_limit_holds`, `DROP TABLE followup_limit_holds`, `DROP TABLE ab_outcomes`, `DROP TABLE mailbox_sends`,
		`DELETE FROM goose_db_version WHERE version_id >= 5`,
		`INSERT INTO users (id, email, name, role, webauthn_handle, created_at) VALUES (1, 'a@login.test', 'A', 'admin', x'01', 0)`,
		`INSERT INTO mailboxes (user_id, from_email, smtp_host) VALUES (1, 'Me@Send.test', 'h')`,
		`INSERT INTO campaigns (id, name, subject, html_body, status, owner_user_id) VALUES (1, 'c', 's', 'b', 'sending', 1)`,
		`INSERT INTO campaign_followups (id, campaign_id, delay_days, condition, subject, html_body) VALUES (1, 1, 3, 'unread', 's', 'b')`,
		`INSERT INTO recipients (id, campaign_id, email, tracking_token, status, sent_at) VALUES
			(1, 1, 'a@x.test', 'a', 'sent', datetime('now')), (2, 1, 'b@x.test', 'b', 'replied', datetime('now', '-10 days')), (3, 1, 'c@x.test', 'c', 'pending', NULL)`,
		`INSERT INTO followup_logs (recipient_id, followup_id, status) VALUES (2, 1, 'sent'), (1, 1, 'error')`)
	before := rowCounts(t, conn)
	conn.Close()
	for range 2 {
		conn = openMust(t, path)
		if n := scanInt(t, conn, defaultLimitSQL); n != 0 {
			t.Fatal("升级来的库不该有默认上限")
		}
		if n := scanInt(t, conn, `SELECT COUNT(*) FROM mailbox_limits`); n != 0 {
			t.Fatal("升级后被设上了上限")
		}
		if n := scanInt(t, conn, `SELECT COUNT(*) FROM mailbox_sends WHERE address = 'me@send.test'`); n != 2 || scanInt(t, conn, `SELECT COUNT(*) FROM mailbox_sends`) != 2 {
			t.Fatalf("今天发过的应算 2 封，实际 %d", n)
		}
		if got := rowCounts(t, conn); got != before {
			t.Fatalf("行数变了 %v，应为 %v", got, before)
		}
		checkHealthy(t, conn)
		conn.Close()
	}
}
