package db

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func TestOpen_LegacyRecipientsWithoutScheduledAt(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "legacy.db")

	conn, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = conn.Exec(`
		CREATE TABLE campaigns (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL,
			subject TEXT NOT NULL,
			html_body TEXT NOT NULL,
			status TEXT DEFAULT 'draft',
			auto_followup BOOLEAN DEFAULT 0,
			source TEXT DEFAULT 'manual',
			scheduled_at DATETIME,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE recipients (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			campaign_id INTEGER NOT NULL,
			email TEXT NOT NULL,
			name TEXT,
			website TEXT,
			tracking_token TEXT NOT NULL UNIQUE,
			sent_at DATETIME,
			first_read_at DATETIME,
			read_count INTEGER DEFAULT 0,
			status TEXT DEFAULT 'pending'
		);
	`)
	conn.Close()
	if err != nil {
		t.Fatal(err)
	}

	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open legacy db: %v", err)
	}
	defer db.Close()

	var hasScheduledAt bool
	rows, err := db.Query(`PRAGMA table_info(recipients)`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		if name == "scheduled_at" {
			hasScheduledAt = true
		}
	}
	rows.Close()
	if !hasScheduledAt {
		t.Fatal("expected scheduled_at column after migration")
	}

	var indexCount int
	if err := db.QueryRow(`
		SELECT COUNT(*) FROM sqlite_master
		WHERE type = 'index' AND name = 'idx_recipients_scheduled'
	`).Scan(&indexCount); err != nil {
		t.Fatal(err)
	}
	if indexCount != 1 {
		t.Fatalf("expected idx_recipients_scheduled, got %d", indexCount)
	}
}

func TestOpen_ExistingDataDB(t *testing.T) {
	if _, err := os.Stat("../../data.db"); err != nil {
		t.Skip("data.db not present")
	}
	path := filepath.Join(t.TempDir(), "data.db")
	src, err := os.ReadFile("../../data.db")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, src, 0644); err != nil {
		t.Fatal(err)
	}

	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open copied data.db: %v", err)
	}
	db.Close()
}

// #12：没有 busy_timeout 时，后台任务和网页同时写库会立刻报 database is locked。
func TestOpenSetsBusyTimeout(t *testing.T) {
	conn, err := Open(t.TempDir() + "/busy.db")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer conn.Close()
	var ms int
	if err := conn.QueryRow(`PRAGMA busy_timeout`).Scan(&ms); err != nil {
		t.Fatal(err)
	}
	if ms < 5000 {
		t.Fatalf("busy_timeout 应至少 5000ms，实际 %d", ms)
	}
}
