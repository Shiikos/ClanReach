package db

import (
	"path/filepath"
	"strings"
	"testing"
)

// 00006 只加新表：已有客户的负责人、回信的「已转」都不变；再执行一遍也不报错、不丢数据。
func TestCustomerWorkUpgradeKeepsData(t *testing.T) {
	conn, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	exec := func(q string) {
		t.Helper()
		if _, err := conn.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	script, err := migrationFiles.ReadFile("migrations/00006_customer_work.sql")
	if err != nil {
		t.Fatal(err)
	}
	up := strings.TrimPrefix(strings.TrimSpace(string(script)), "-- +goose Up")
	exec(`INSERT INTO users (id, email, name, role, webauthn_handle, created_at) VALUES (1, 'a@x.test', 'A', 'admin', x'01', 1), (2, 'b@x.test', 'B', 'member', x'02', 1)`)
	exec(`INSERT INTO accounts (id, display_name, owner_user_id) VALUES (1, 'One', 2), (2, 'Two', NULL)`)
	exec(`INSERT INTO inbound_replies (id, source_id, recipient_id, campaign_id, contact_email, forwarded_at, forwarded_to) VALUES (1, 1, 0, 0, 'c@x.test', '2026-01-02 03:04:05', 's@x.test')`)
	// 先回到没有这两张表的样子。
	exec(`DROP TABLE reminders`)
	exec(`DROP TABLE inbound_forwards`)
	state := func() string {
		return dump(t, conn, `SELECT id, display_name, owner_user_id FROM accounts`) + dump(t, conn, `SELECT id, forwarded_at, forwarded_to FROM inbound_replies`)
	}
	before := state()
	exec(up)
	exec(`INSERT INTO reminders (account_id, user_id, due_date, note, created_at) VALUES (1, 2, '2026-05-01', 'n', 1)`)
	exec(up)
	if got := state(); got != before {
		t.Fatalf("升级改动了原来的数据\n%s\n%s", before, got)
	}
	var n int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM reminders`).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
