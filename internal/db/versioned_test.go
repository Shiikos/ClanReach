package db

import (
	"os"
	"path/filepath"
	"testing"
)

// 旧库升级前要留备份，数据不丢；全新的库和已经升级过的不留。
func TestBackupBeforeUpgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.db")
	backups := func() int { m, _ := filepath.Glob(path + ".before-upgrade-*"); return len(m) }
	conn, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if backups() != 0 {
		t.Fatal("全新的库不用备份")
	}
	// 退回到没有版本表的旧样子。
	for _, q := range []string{
		`INSERT INTO accounts (display_name) VALUES ('旧店')`,
		`DROP TABLE auth_flows`, `DROP TABLE webauthn_credentials`, `DROP TABLE oauth_identities`, `DROP TABLE oauth_providers`, `DROP TABLE mailboxes`, `DROP TABLE api_tokens`, `DROP TABLE user_tokens`,
		`ALTER TABLE inbound_replies DROP COLUMN mailbox_user_id`, `ALTER TABLE call_logs DROP COLUMN owner_user_id`, `ALTER TABLE email_templates DROP COLUMN owner_user_id`,
		`DROP TABLE goose_db_version`, `DROP TABLE sessions`, `DROP TABLE password_credentials`, `DROP TABLE users`,
		`DROP TABLE role_permissions`, `DROP TABLE roles`, `DROP TABLE login_throttles`, `DROP TABLE auth_audit_logs`,
		`ALTER TABLE accounts DROP COLUMN owner_user_id`, `ALTER TABLE campaigns DROP COLUMN owner_user_id`, `ALTER TABLE discovery_jobs DROP COLUMN owner_user_id`,
	} {
		if _, err := conn.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	conn.Close()
	for range 2 {
		if conn, err = Open(path); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := conn.QueryRow(`SELECT COUNT(*) FROM accounts WHERE owner_user_id IS NULL`).Scan(&n); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		conn.Close()
		if backups() != 1 {
			t.Fatalf("备份 %d 份", backups())
		}
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}
