package db

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// 最早的库只有这 5 张表：customers 没有 phone、state、country，campaigns 没有 auto_followup，recipients 没有 website。
const oldestSQL = `
	CREATE TABLE campaigns (
		id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, subject TEXT NOT NULL, html_body TEXT NOT NULL,
		status TEXT DEFAULT 'draft', created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);
	CREATE TABLE recipients (
		id INTEGER PRIMARY KEY AUTOINCREMENT, campaign_id INTEGER NOT NULL REFERENCES campaigns(id), email TEXT NOT NULL,
		name TEXT, tracking_token TEXT NOT NULL UNIQUE, sent_at DATETIME, first_read_at DATETIME,
		read_count INTEGER DEFAULT 0, status TEXT DEFAULT 'pending'
	);
	CREATE TABLE read_events (
		id INTEGER PRIMARY KEY AUTOINCREMENT, recipient_id INTEGER NOT NULL REFERENCES recipients(id),
		ip TEXT, user_agent TEXT, opened_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);
	CREATE TABLE app_settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
	CREATE TABLE customers (
		id INTEGER PRIMARY KEY AUTOINCREMENT, email TEXT NOT NULL UNIQUE, store_name TEXT, website TEXT,
		manager_name TEXT, address TEXT, zip_code TEXT, score INTEGER DEFAULT 50,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP, updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);
	INSERT INTO campaigns (id, name, subject, html_body, status) VALUES (1, '春季', '新品', '<p>hi</p>', 'sent'), (2, '夏季', '上新', '<p>yo</p>', 'draft');
	INSERT INTO recipients (id, campaign_id, email, name, tracking_token, sent_at, first_read_at, read_count, status) VALUES
		(1, 1, 'amy@example.test', 'Amy', 't1', '2024-01-02 03:04:05', '2024-01-03 03:04:05', 1, 'sent'),
		(2, 2, 'bob@example.test', NULL, 't2', NULL, NULL, 0, 'pending');
	INSERT INTO read_events (recipient_id, ip, user_agent, opened_at) VALUES (1, '192.0.2.1', 'ua', '2024-01-03 03:04:05');
	INSERT INTO app_settings (key, value) VALUES ('sender_name', '测试');
	INSERT INTO customers (id, email, store_name, website, manager_name, address, zip_code, score, created_at, updated_at) VALUES
		(1, 'amy@example.test', 'Amy 店', 'https://shop.example.test', 'Amy', '1 Main St', '10001', 80, '2024-01-01 00:00:00', '2024-01-02 00:00:00'),
		(2, 'bob@example.test', 'Bob 店', 'https://shop.example.test', NULL, NULL, NULL, 50, '2024-01-01 00:00:00', '2024-01-01 00:00:00'),
		(3, 'cat@example.test', NULL, NULL, NULL, NULL, NULL, 20, '2024-01-01 00:00:00', '2024-01-01 00:00:00');`

// 稍晚一点的库多了这三张表，还有 phone、auto_followup、website 三列。
const laterSQL = `
	CREATE TABLE domain_providers (domain TEXT PRIMARY KEY, provider TEXT NOT NULL, last_checked DATETIME DEFAULT CURRENT_TIMESTAMP);
	CREATE TABLE campaign_followups (
		id INTEGER PRIMARY KEY AUTOINCREMENT, campaign_id INTEGER NOT NULL REFERENCES campaigns(id), delay_days INTEGER NOT NULL,
		condition TEXT NOT NULL, subject TEXT NOT NULL, html_body TEXT NOT NULL, status TEXT DEFAULT 'active', created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);
	CREATE TABLE followup_logs (
		id INTEGER PRIMARY KEY AUTOINCREMENT, recipient_id INTEGER NOT NULL REFERENCES recipients(id),
		followup_id INTEGER NOT NULL REFERENCES campaign_followups(id), sent_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);
	ALTER TABLE customers ADD COLUMN phone TEXT;
	UPDATE customers SET phone = '+1 555 0100' WHERE id = 1;
	UPDATE customers SET phone = '+1 555 0101' WHERE id = 2;
	ALTER TABLE campaigns ADD COLUMN auto_followup BOOLEAN DEFAULT 0;
	UPDATE campaigns SET auto_followup = 1 WHERE id = 1;
	ALTER TABLE recipients ADD COLUMN website TEXT;
	UPDATE recipients SET website = 'https://shop.example.test' WHERE id = 1;`

func legacyDB(t *testing.T, stmts ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "old.db")
	conn := openRaw(t, path)
	defer conn.Close()
	mustExec(t, conn, stmts...)
	return path
}

// dump 把查询结果逐行写成文字，用来比较升级前后的内容。
func dump(t *testing.T, conn *sql.DB, q string) string {
	t.Helper()
	rows, err := conn.Query(q)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for rows.Next() {
		vals, ptrs := make([]any, len(cols)), make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "%q\n", vals)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

const (
	tablesSQL = `SELECT type, name, sql FROM sqlite_master ORDER BY type, name`
	phonesSQL = `SELECT email, phone FROM customers ORDER BY id`
	// 后来才加的两列：自动跟进和收件人网站。
	addedSQL = `SELECT 'campaign ' || id, quote(auto_followup) FROM campaigns UNION ALL SELECT 'recipient ' || id, quote(website) FROM recipients ORDER BY 1`
)

// oldContent 取最早那 5 张表原有各列的全部内容。
func oldContent(t *testing.T, conn *sql.DB) string {
	t.Helper()
	var b strings.Builder
	for _, q := range []string{
		`SELECT id, name, subject, html_body, status, created_at FROM campaigns ORDER BY id`,
		`SELECT id, campaign_id, email, name, tracking_token, sent_at, first_read_at, read_count, status FROM recipients ORDER BY id`,
		`SELECT id, recipient_id, ip, user_agent, opened_at FROM read_events ORDER BY id`,
		`SELECT key, value FROM app_settings ORDER BY key`,
		`SELECT id, email, store_name, website, manager_name, address, zip_code, score, created_at, updated_at FROM customers ORDER BY id`,
	} {
		b.WriteString(q + "\n" + dump(t, conn, q))
	}
	return b.String()
}

// checkLegacyUpgrade 打开两次：每次都是最新版本、原有内容不变、客户都转成联系人且电话一致、后加的两列对得上，
// 一共只留 1 份备份，备份和升级前一样。
func checkLegacyUpgrade(t *testing.T, path, wantPhones, wantAdded string) {
	t.Helper()
	raw := openRaw(t, path)
	tables, content := dump(t, raw, tablesSQL), oldContent(t, raw)
	raw.Close()
	for range 2 {
		conn := openMust(t, path)
		p, err := newProvider(conn)
		if err != nil {
			t.Fatal(err)
		}
		sources := p.ListSources()
		if v, want := scanInt(t, conn, versionSQL), int(sources[len(sources)-1].Version); v != want {
			t.Fatalf("升级后版本是 %d，应为 %d", v, want)
		}
		if got := oldContent(t, conn); got != content {
			t.Fatalf("原有内容变了：\n%s\n应为：\n%s", got, content)
		}
		if got := dump(t, conn, addedSQL); got != wantAdded {
			t.Fatalf("auto_followup 和 website：\n%s应为：\n%s", got, wantAdded)
		}
		for name, q := range map[string]string{
			"customers": `SELECT email, COALESCE(phone, '') FROM customers ORDER BY id`,
			"contacts":  `SELECT email, COALESCE(phone, '') FROM contacts ORDER BY id`,
			"accounts":  `SELECT c.email, COALESCE(a.phone, '') FROM contacts c JOIN accounts a ON a.id = c.account_id ORDER BY c.id`,
		} {
			if got := dump(t, conn, q); got != wantPhones {
				t.Fatalf("%s 的邮箱和电话：\n%s应为：\n%s", name, got, wantPhones)
			}
		}
		if n := scanInt(t, conn, `SELECT COUNT(*) FROM accounts`); n != 3 {
			t.Fatalf("店铺 %d 家，应为 3", n)
		}
		checkHealthy(t, conn)
		conn.Close()
		if n := len(backupsOf(t, path)); n != 1 {
			t.Fatalf("备份 %d 份，应为 1", n)
		}
	}
	bak := openRaw(t, backupsOf(t, path)[0])
	defer bak.Close()
	if got := dump(t, bak, tablesSQL); got != tables {
		t.Fatalf("备份的表结构不是升级前的：\n%s", got)
	}
	if got := oldContent(t, bak); got != content {
		t.Fatalf("备份的内容不是升级前的：\n%s", got)
	}
	checkHealthy(t, bak)
}

const noPhones = `["amy@example.test" ""]
["bob@example.test" ""]
["cat@example.test" ""]
`

// 补出来的列：旧活动都没开自动跟进，收件人没有网站。
const noAdded = `["campaign 1" "0"]
["campaign 2" "0"]
["recipient 1" "NULL"]
["recipient 2" "NULL"]
`

// 最早的库 customers 没有 phone，以前打开会报 no such column: phone。
func TestOpenOldestCustomersWithoutPhone(t *testing.T) {
	checkLegacyUpgrade(t, legacyDB(t, oldestSQL), noPhones, noAdded)
}

// 已经有这几列的旧库：号码保留并带到店铺和联系人，自动跟进和网站也保留。
func TestOpenOldCustomersKeepsPhone(t *testing.T) {
	path := legacyDB(t, oldestSQL, laterSQL)
	raw := openRaw(t, path)
	phones, added := dump(t, raw, phonesSQL), dump(t, raw, addedSQL)
	raw.Close()
	checkLegacyUpgrade(t, path, `["amy@example.test" "+1 555 0100"]
["bob@example.test" "+1 555 0101"]
["cat@example.test" ""]
`, added)
	for _, p := range []string{path, backupsOf(t, path)[0]} {
		conn := openRaw(t, p)
		got, gotAdded := dump(t, conn, phonesSQL), dump(t, conn, addedSQL)
		conn.Close()
		if got != phones {
			t.Fatalf("%s 的号码变了：\n%s", p, got)
		}
		if gotAdded != added {
			t.Fatalf("%s 的自动跟进或网站变了：\n%s", p, gotAdded)
		}
	}
}

// 以前升级到一半失败的库：新表建好了但是空的，state、country 补了，phone 没补。再打开能接着升级。
func TestOpenResumesFailedCustomersUpgrade(t *testing.T) {
	path := legacyDB(t, oldestSQL, schemaSQL,
		`ALTER TABLE customers ADD COLUMN state TEXT`, `ALTER TABLE customers ADD COLUMN country TEXT`)
	checkLegacyUpgrade(t, path, noPhones, noAdded)
}

// tableColumns 列出每张表的每一列，值是类型和默认值。
func tableColumns(t *testing.T, conn *sql.DB) map[string]string {
	t.Helper()
	rows, err := conn.Query(`SELECT m.name || '.' || c.name, c.type || ' DEFAULT ' || COALESCE(c.dflt_value, 'NULL')
		FROM sqlite_master m, pragma_table_info(m.name) c WHERE m.type = 'table'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols := map[string]string{}
	for rows.Next() {
		var name, def string
		if err := rows.Scan(&name, &def); err != nil {
			t.Fatal(err)
		}
		cols[name] = def
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return cols
}

// 最早的库升级后，全新库里有的表和列都要有，类型和默认值也一样。
// 在 schema.sql 里给旧表加了列却没写补列语句，这里会失败。
func TestOldestUpgradeHasEveryColumn(t *testing.T) {
	fresh := openMust(t, filepath.Join(t.TempDir(), "new.db"))
	defer fresh.Close()
	old := openMust(t, legacyDB(t, oldestSQL))
	defer old.Close()
	got := tableColumns(t, old)
	for name, def := range tableColumns(t, fresh) {
		if g, ok := got[name]; !ok {
			t.Errorf("升级后缺 %s（%s）", name, def)
		} else if g != def {
			t.Errorf("%s 是 %s，全新库是 %s", name, g, def)
		}
	}
}
