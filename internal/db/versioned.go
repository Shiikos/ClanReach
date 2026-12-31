package db

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/pressly/goose/v3"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

func newProvider(conn *sql.DB) (*goose.Provider, error) {
	sub, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		return nil, err
	}
	return goose.NewProvider(goose.DialectSQLite3, conn, sub)
}

func tableExists(conn *sql.DB, name string) (bool, error) {
	var n int
	err := conn.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&n)
	return n > 0, err
}

// backupBeforeUpgrade 在要升级表结构时，先在数据库旁边存一份升级前的副本。全新的库不用备份。
func backupBeforeUpgrade(conn *sql.DB, path string) error {
	if used, err := tableExists(conn, "campaigns"); err != nil || !used {
		return err
	}
	p, err := newProvider(conn)
	if err != nil {
		return err
	}
	var current int64
	if ok, err := tableExists(conn, "goose_db_version"); err != nil {
		return err
	} else if ok {
		if current, err = p.GetDBVersion(context.Background()); err != nil {
			return err
		}
	}
	sources := p.ListSources()
	if len(sources) == 0 || sources[len(sources)-1].Version <= current {
		return nil
	}
	target := fmt.Sprintf("%s.before-upgrade-%s", path, time.Now().Format("20060102-150405"))
	if _, err := conn.Exec(`VACUUM INTO ?`, target); err != nil {
		return err
	}
	return os.Chmod(target, 0o600)
}

// upgrade 按版本号依次执行 migrations 里的脚本。
func upgrade(conn *sql.DB) error {
	p, err := newProvider(conn)
	if err != nil {
		return err
	}
	_, err = p.Up(context.Background())
	return err
}
