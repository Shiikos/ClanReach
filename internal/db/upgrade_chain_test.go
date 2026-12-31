package db

import (
	"database/sql"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"testing"

	"github.com/pressly/goose/v3"
)

const latestVersion = 7

var createTableRe = regexp.MustCompile(`(?i)CREATE TABLE IF NOT EXISTS (\w+)`)

// atVersion 造一个停在 version 的库：去掉之后的升级文件建的表和版本记录。只能用于 3 以后，这些升级文件只加新表。
func atVersion(t *testing.T, version int, stmts ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "old.db")
	openMust(t, path).Close() // 先建好旧补列清单管的那些列
	conn := openRaw(t, path)
	defer conn.Close()
	var tables []string
	for v := version + 1; v <= latestVersion; v++ {
		files, err := filepath.Glob(fmt.Sprintf("migrations/%05d_*.sql", v))
		if err != nil || len(files) != 1 {
			t.Fatal(v, files, err)
		}
		script, err := migrationFiles.ReadFile(filepath.ToSlash(files[0]))
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range createTableRe.FindAllStringSubmatch(string(script), -1) {
			tables = append(tables, m[1])
		}
	}
	for _, name := range slices.Backward(tables) { // 后建的可能引用先建的
		mustExec(t, conn, `DROP TABLE `+name)
	}
	mustExec(t, conn, fmt.Sprintf(`DELETE FROM %s WHERE version_id > %d`, goose.DefaultTablename, version))
	mustExec(t, conn, stmts...)
	return path
}

// structure 逐表列出每一列（类型、能不能空、默认值、主键）、外键和索引，键里带表名。
func structure(t *testing.T, conn *sql.DB) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, q := range []string{
		`SELECT m.name || ' 列 ' || c.name, c.type || ' notnull=' || c."notnull" || ' default=' || COALESCE(c.dflt_value, 'NULL') || ' pk=' || c.pk
			FROM sqlite_master m, pragma_table_info(m.name) c WHERE m.type = 'table'`,
		`SELECT m.name || ' 外键 ' || f."from", f."table" || '.' || COALESCE(f."to", '') || ' ' || f.on_delete
			FROM sqlite_master m, pragma_foreign_key_list(m.name) f WHERE m.type = 'table'`,
		`SELECT m.name || ' 索引 ' || i.origin || ' ' || CASE i.origin WHEN 'c' THEN i.name ELSE '' END || '(' || (SELECT group_concat(COALESCE(x.name, '表达式')) FROM pragma_index_info(i.name) x) || ')',
			'unique=' || i."unique" || ' partial=' || i.partial || ' ' || COALESCE((SELECT s.sql FROM sqlite_master s WHERE s.type = 'index' AND s.name = i.name), '')
			FROM sqlite_master m, pragma_index_list(m.name) i WHERE m.type = 'table'`,
	} {
		rows, err := conn.Query(q)
		if err != nil {
			t.Fatal(q, err)
		}
		for rows.Next() {
			var k, v string
			if err := rows.Scan(&k, &v); err != nil {
				t.Fatal(err)
			}
			out[k] = v
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
	}
	return out
}

// 升级文件的编号从 1 连续到最新，没有重号。
func TestMigrationsAreContiguous(t *testing.T) {
	conn := openRaw(t, filepath.Join(t.TempDir(), "x.db"))
	defer conn.Close()
	p, err := newProvider(conn) // 重号时这里就报错
	if err != nil {
		t.Fatal(err)
	}
	list := p.ListSources()
	for i, m := range list {
		if m.Version != int64(i+1) {
			t.Errorf("第 %d 个升级文件是 %s", i+1, m.Path)
		}
	}
	if len(list) != latestVersion {
		t.Fatalf("有 %d 个升级文件，应为 %d 个；加了新的请改 latestVersion", len(list), latestVersion)
	}
}

// 从最老的库、稍晚的库和 00003 以后的每个版本升到最新，结构都要和全新库一模一样，多了少了都不行。
func TestEveryUpgradePathMatchesFresh(t *testing.T) {
	fresh := openMust(t, filepath.Join(t.TempDir(), "new.db"))
	defer fresh.Close()
	want := structure(t, fresh)
	paths := map[string]string{"最老": legacyDB(t, oldestSQL), "稍晚": legacyDB(t, oldestSQL, laterSQL)}
	for v := 3; v < latestVersion; v++ {
		paths[fmt.Sprintf("%05d", v)] = atVersion(t, v)
	}
	for name, path := range paths {
		t.Run(name, func(t *testing.T) {
			conn := openMust(t, path)
			defer conn.Close()
			if v := scanInt(t, conn, `SELECT MAX(version_id) FROM `+goose.DefaultTablename); v != latestVersion {
				t.Fatalf("停在 %d", v)
			}
			checkHealthy(t, conn)
			if n := len(backupsOf(t, path)); n != 1 {
				t.Errorf("升级前应留 1 份备份，有 %d 份", n)
			}
			got := structure(t, conn)
			for _, k := range slices.Sorted(maps.Keys(want)) {
				if g, ok := got[k]; !ok {
					t.Errorf("升级后缺 %s（%s）", k, want[k])
				} else if g != want[k] {
					t.Errorf("%s 是 %s，全新库是 %s", k, g, want[k])
				}
			}
			for _, k := range slices.Sorted(maps.Keys(got)) {
				if _, ok := want[k]; !ok {
					t.Errorf("升级后多出 %s（%s）", k, got[k])
				}
			}
		})
	}
}
