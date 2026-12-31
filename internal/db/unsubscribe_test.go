package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/pressly/goose/v3"
)

func mustExec(t *testing.T, conn *sql.DB, stmts ...string) {
	t.Helper()
	for _, q := range stmts {
		if _, err := conn.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func scanInt(t *testing.T, conn *sql.DB, q string) (n int) {
	t.Helper()
	if err := conn.QueryRow(q).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

// openMust 用现在的程序打开；openRaw 只连上，不升级。
func openMust(t *testing.T, path string) *sql.DB {
	t.Helper()
	conn, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	return conn
}

func openRaw(t *testing.T, path string) *sql.DB {
	t.Helper()
	conn, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	return conn
}

func backupsOf(t *testing.T, path string) []string {
	t.Helper()
	m, err := filepath.Glob(path + ".before-upgrade-*")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

const shopSQL = `INSERT INTO accounts (id, display_name) VALUES (1, 'shop')`

// version2DB 建一个停在版本 2 的库：没有退订链接表，有一封改投给 TO 的信和一封没寄出的。
func version2DB(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "v2.db")
	conn := openMust(t, path)
	defer conn.Close()
	mustExec(t, conn, `DROP VIEW old_unsubscribe_targets`, `DROP TABLE unsubscribe_links`,
		`DELETE FROM goose_db_version WHERE version_id > 2`,
		`INSERT INTO campaigns (id, name, subject, html_body) VALUES (1, 'c', 's', 'b')`, shopSQL,
		`INSERT INTO contacts (id, account_id, email, role) VALUES (1, 1, 'to@x.test', 'primary'), (2, 1, 'cc@x.test', 'cc')`,
		`INSERT INTO recipients (id, campaign_id, email, tracking_token, status, sent_at, to_addr, cc) VALUES (1, 1, 'cc@x.test', 'a', 'sent', CURRENT_TIMESTAMP, 'to@x.test', 'cc@x.test')`,
		`INSERT INTO recipients (id, campaign_id, email, tracking_token) VALUES (2, 1, 'wait@x.test', 'b')`)
	return path
}

func checkHealthy(t *testing.T, conn *sql.DB) {
	t.Helper()
	var ok string
	if err := conn.QueryRow(`PRAGMA integrity_check`).Scan(&ok); err != nil || ok != "ok" {
		t.Fatalf("integrity_check：%q %v", ok, err)
	}
	rows, err := conn.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if rows.Next() {
		t.Fatal("foreign_key_check 有问题")
	}
}

func rowCounts(t *testing.T, conn *sql.DB) [4]int {
	t.Helper()
	return [4]int{scanInt(t, conn, `SELECT COUNT(*) FROM campaigns`), scanInt(t, conn, `SELECT COUNT(*) FROM accounts`),
		scanInt(t, conn, `SELECT COUNT(*) FROM contacts`), scanInt(t, conn, `SELECT COUNT(*) FROM recipients`)}
}

const (
	versionSQL  = `SELECT MAX(version_id) FROM goose_db_version`
	hasLinksSQL = `SELECT COUNT(*) FROM sqlite_master WHERE name IN ('unsubscribe_links', 'old_unsubscribe_targets')`
)

// 从版本 2 升级：先留恰好一份升级前的备份，数据不变；再打开不再备份。
func TestUnsubscribeUpgradeBacksUp(t *testing.T) {
	path := version2DB(t)
	if n := len(backupsOf(t, path)); n != 0 {
		t.Fatalf("还没升级就有 %d 份备份", n)
	}
	raw := openRaw(t, path)
	before := rowCounts(t, raw)
	if v, n := scanInt(t, raw, versionSQL), scanInt(t, raw, hasLinksSQL); v != 2 || n != 0 {
		t.Fatalf("测试用的旧库不对：版本 %d，新表 %d", v, n)
	}
	raw.Close()
	for range 2 {
		conn := openMust(t, path)
		if v := scanInt(t, conn, versionSQL); v < 3 {
			t.Fatalf("升级后版本是 %d", v)
		}
		if got := rowCounts(t, conn); got != before {
			t.Fatalf("行数变了：%v，应为 %v", got, before)
		}
		if n := scanInt(t, conn, `SELECT COUNT(*) FROM unsubscribe_links WHERE recipient_id = 1 AND code = '' AND email = 'to@x.test'`); n != 1 || scanInt(t, conn, `SELECT COUNT(*) FROM unsubscribe_links`) != 1 {
			t.Fatal("旧链接没认定对")
		}
		checkHealthy(t, conn)
		conn.Close()
		if n := len(backupsOf(t, path)); n != 1 {
			t.Fatalf("备份 %d 份，应为 1", n)
		}
	}
	bak := openRaw(t, backupsOf(t, path)[0])
	defer bak.Close()
	if v, n := scanInt(t, bak, versionSQL), scanInt(t, bak, hasLinksSQL); v != 2 || n != 0 {
		t.Fatalf("备份不是升级前的：版本 %d，新表 %d", v, n)
	}
	if got := rowCounts(t, bak); got != before {
		t.Fatalf("备份的行数 %v，应为 %v", got, before)
	}
	checkHealthy(t, bak)
}

// 跑过上一版（表已经有了、版本还是 2）的库：能升级，已有的记录不变。
func TestUnsubscribeUpgradeKeepsExistingLinks(t *testing.T) {
	path := version2DB(t)
	raw := openRaw(t, path)
	mustExec(t, raw, `CREATE TABLE unsubscribe_links (
		recipient_id INTEGER NOT NULL REFERENCES recipients(id) ON DELETE CASCADE,
		code TEXT NOT NULL DEFAULT '',
		email TEXT NOT NULL,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		PRIMARY KEY (recipient_id, code)
	)`, `INSERT INTO unsubscribe_links (recipient_id, code, email, created_at) VALUES (1, '', 'first@x.test', 'then'), (1, 'k1', 'second@x.test', 'then')`)
	raw.Close()
	conn := openMust(t, path)
	defer conn.Close()
	if v := scanInt(t, conn, versionSQL); v < 3 {
		t.Fatalf("升级后版本是 %d", v)
	}
	if n := scanInt(t, conn, `SELECT COUNT(*) FROM unsubscribe_links WHERE created_at = 'then' AND email = CASE code WHEN '' THEN 'first@x.test' ELSE 'second@x.test' END`); n != 2 || scanInt(t, conn, `SELECT COUNT(*) FROM unsubscribe_links`) != 2 {
		t.Fatal("已有的退订记录变了")
	}
	if n := len(backupsOf(t, path)); n != 1 {
		t.Fatalf("备份 %d 份，应为 1", n)
	}
	checkHealthy(t, conn)
}

// 升级后退回旧版发了信，再换回新版：启动时就认定好，之后换 TO 不受影响。
func TestUnsubscribeLinksAfterRollback(t *testing.T) {
	path := version2DB(t)
	openMust(t, path).Close()

	// 旧版只认识前两个升级文件，要能照常打开这个库。
	old := fstest.MapFS{}
	for _, name := range []string{"00001_users.sql", "00002_multi_user.sql"} {
		b, err := fs.ReadFile(migrationFiles, "migrations/"+name)
		if err != nil {
			t.Fatal(err)
		}
		old[name] = &fstest.MapFile{Data: b}
	}
	raw := openRaw(t, path)
	p, err := goose.NewProvider(goose.DialectSQLite3, raw, old)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Up(context.Background()); err != nil {
		t.Fatalf("旧版打不开升级后的库：%v", err)
	}
	mustExec(t, raw, `UPDATE recipients SET status = 'sent', sent_at = CURRENT_TIMESTAMP, email = 'cc@x.test', to_addr = 'to@x.test', cc = 'cc@x.test' WHERE id = 2`)
	raw.Close()

	conn := openMust(t, path)
	defer conn.Close()
	// 新来的人当了 TO。等到点链接时才认，这里就会认成他。
	mustExec(t, conn, `UPDATE recipients SET to_addr = 'boss@x.test' WHERE id = 2`)
	var late, got string
	if err := conn.QueryRow(`SELECT email FROM old_unsubscribe_targets WHERE recipient_id = 2`).Scan(&late); err != nil || late != "boss@x.test" {
		t.Fatalf("现在才认是 %q（%v）；如果已经能认对，启动时的补填就可以去掉", late, err)
	}
	if err := FillOldUnsubscribeLink(conn, 2); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(`SELECT email FROM unsubscribe_links WHERE recipient_id = 2 AND code = ''`).Scan(&got); err != nil || got != "to@x.test" {
		t.Fatalf("认成 %q，应为 to@x.test（%v）", got, err)
	}
}

// 旧库升级：已经寄出的信认定当时发给了谁，之后换 TO、再启动都不变。
func TestUnsubscribeLinksFromOldDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	conn, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	// 退回版本 2 的样子：没有这张表。
	for _, q := range []string{
		`DROP VIEW old_unsubscribe_targets`, `DROP TABLE unsubscribe_links`, `DELETE FROM goose_db_version WHERE version_id > 2`,
		`INSERT INTO campaigns (id, name, subject, html_body) VALUES (1, 'c', 's', 'b')`,
		shopSQL,
		`INSERT INTO contacts (id, account_id, email, role, cc_off) VALUES
			(1, 1, 'to@x.test', 'cc', 0), (2, 1, 'cc@x.test', 'cc', 0), (3, 1, 'boss@x.test', 'primary', 0),
			(4, 1, 'off@x.test', 'cc', 1), (5, 1, 'new@x.test', 'cc', 0)`,
		`INSERT INTO contact_old_emails (email, contact_id) VALUES ('old@x.test', 5)`,
	} {
		if _, err := conn.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	cases := []struct{ name, email, to, cc, want string }{
		{"没改投", " Plain@x.test", "", "", "plain@x.test"},
		{"有抄送，本人就是 TO", "to@x.test", "to@x.test", "cc@x.test", "to@x.test"},
		{"改投给 TO", "cc@x.test", "to@x.test", "cc@x.test,boss@x.test", "to@x.test"},
		{"改投，名单里的人关了抄送", "off@x.test", "to@x.test", "", "to@x.test"},
		{"改投，名单里是改掉的旧邮箱", "old@x.test", "to@x.test", "new@x.test", "to@x.test"},
		{"直接寄的，后来才定了别人当 TO", "to@x.test", "boss@x.test", "", "to@x.test"},
		{"寄给本人，后来换成了抄送人", "to@x.test", "boss@x.test", "cc@x.test,boss@x.test", "to@x.test"},
		{"改投，后来换成了抄送人", "cc@x.test", "boss@x.test", "cc@x.test,boss@x.test,new@x.test", "to@x.test"},
		{"认不出来就算名单里的", "cc@x.test", "boss@x.test", "cc@x.test,boss@x.test", "cc@x.test"},
	}
	for i, c := range cases {
		if _, err := conn.Exec(`INSERT INTO recipients (id, campaign_id, email, tracking_token, status, sent_at, to_addr, cc) VALUES (?, 1, ?, ?, 'sent', CURRENT_TIMESTAMP, ?, ?)`,
			i+1, c.email, c.name, c.to, c.cc); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := conn.Exec(`INSERT INTO recipients (id, campaign_id, email, tracking_token) VALUES (100, 1, 'wait@x.test', 'wait')`); err != nil {
		t.Fatal(err)
	}
	conn.Close()

	for round := 0; round < 2; round++ {
		if conn, err = Open(path); err != nil {
			t.Fatal(err)
		}
		for i, c := range cases {
			var got string
			if err := conn.QueryRow(`SELECT email FROM unsubscribe_links WHERE recipient_id = ? AND code = ''`, i+1).Scan(&got); err != nil || got != c.want {
				t.Errorf("第 %d 次打开，%s：认成 %q，应为 %q（%v）", round+1, c.name, got, c.want, err)
			}
		}
		var n int
		_ = conn.QueryRow(`SELECT COUNT(*) FROM unsubscribe_links`).Scan(&n)
		if n != len(cases) {
			t.Errorf("记录了 %d 条，还没寄出的不该有", n)
		}
		if _, err := conn.Exec(`UPDATE recipients SET to_addr = 'boss@x.test'`); err != nil {
			t.Fatal(err)
		}
		conn.Close()
	}
}
