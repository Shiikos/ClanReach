package backup

import (
	"archive/zip"
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clanreach/internal/db"
	"clanreach/internal/models"
	"clanreach/internal/secret"
	"clanreach/internal/store"
)

type env struct {
	Config
	root string
	conn *sql.DB
	st   *store.Store
}

func put(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func openStore(t *testing.T, root string) (*sql.DB, *store.Store) {
	t.Helper()
	conn, err := db.Open(filepath.Join(root, "data", "data.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	st := store.New(conn)
	sealed, err := st.HasSealed()
	if err != nil {
		t.Fatal(err)
	}
	key, err := secret.LoadKey("", filepath.Join(root, "data", "master.key"), !sealed)
	if err != nil {
		t.Fatal(err)
	}
	box, err := secret.NewBox(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UseSecrets(box); err != nil {
		t.Fatal(err)
	}
	return conn, st
}

func newEnv(t *testing.T) *env {
	root := t.TempDir()
	put(t, filepath.Join(root, "uploads", "a.png"), "图片")
	if err := os.Mkdir(filepath.Join(root, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	conn, st := openStore(t, root)
	data := filepath.Join(root, "data")
	return &env{root: root, conn: conn, st: st, Config: Config{DB: conn, DBPath: filepath.Join(data, "data.db"), Dir: filepath.Join(data, "backups"),
		Uploads: filepath.Join(root, "uploads"), Attachments: filepath.Join(data, "attachments"), Public: []string{filepath.Join(root, "web")}, KeyFile: filepath.Join(data, "master.key")}}
}

func entries(t *testing.T, path string) map[string]string {
	t.Helper()
	z, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	out := map[string]string{}
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = string(b)
	}
	return out
}

func leftovers(t *testing.T, dir string) []string {
	t.Helper()
	list, _ := os.ReadDir(dir)
	var out []string
	for _, e := range list {
		if strings.Contains(e.Name(), "partial") {
			out = append(out, e.Name())
		}
	}
	return out
}

// 备份、改数据、按 README 的步骤恢复，确认数据和加密的设置都能读。
func TestBackupAndRestore(t *testing.T) {
	e := newEnv(t)
	put(t, filepath.Join(e.Attachments, "1", "报价.pdf"), "附件")
	put(t, filepath.Join(e.Attachments, "master.key"), "别打包我")
	if err := e.st.SetSetting(store.KeyTavilyAPIKey, "tvly-很秘密"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.CreateAccount(&models.Account{DisplayName: "原来的店", Website: "https://old.test"}); err != nil {
		t.Fatal(err)
	}

	// 备份时别处照样能写。
	stop, done := make(chan struct{}), make(chan struct{})
	var writes atomic.Int64
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			if err := e.st.SetSetting("busy", "1"); err != nil {
				t.Errorf("备份时写不进去: %v", err)
				return
			}
			writes.Add(1)
		}
	}()
	f, err := e.Run(t.Context(), time.Now())
	close(stop)
	<-done
	if err != nil || f.Size == 0 || writes.Load() == 0 {
		t.Fatal(f, err, writes.Load())
	}
	path := filepath.Join(e.Dir, f.Name)
	if info, _ := os.Stat(path); runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("权限是 %v", info.Mode())
	}
	if x := leftovers(t, e.Dir); len(x) != 0 {
		t.Fatalf("留下了半成品 %v", x)
	}
	key, err := os.ReadFile(e.KeyFile)
	if err != nil {
		t.Fatal(err)
	}
	in := entries(t, path)
	for name, body := range in {
		if strings.Contains(name, "master.key") || strings.Contains(body, strings.TrimSpace(string(key))) || strings.Contains(body, "tvly-很秘密") {
			t.Fatalf("%s 里有主密钥或明文密钥", name)
		}
	}
	if in["uploads/a.png"] != "图片" || in["attachments/1/报价.pdf"] != "附件" || in["data.db"] == "" || in["README.txt"] == "" {
		t.Fatalf("内容不全，有 %d 个文件", len(in))
	}

	// 备份后数据被改坏了。
	if _, err := e.conn.Exec(`UPDATE accounts SET display_name = '改坏了'`); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetSetting(store.KeyTavilyAPIKey, "新的"); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(e.Uploads, "a.png"), "坏图")

	// 1 停掉程序；2 移走现在的文件；3 解压放回去；4 主密钥还在原处；5 启动。
	e.conn.Close()
	old := filepath.Join(e.root, "old")
	_ = os.Mkdir(old, 0o755)
	data := filepath.Join(e.root, "data")
	for _, p := range []string{filepath.Join(data, "data.db"), filepath.Join(data, "data.db-wal"), filepath.Join(data, "data.db-shm"), e.Uploads, e.Attachments} {
		if err := os.Rename(p, filepath.Join(old, filepath.Base(p))); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	for name, body := range in {
		switch {
		case name == "data.db" || strings.HasPrefix(name, "attachments/"):
			put(t, filepath.Join(data, filepath.FromSlash(name)), body)
		case strings.HasPrefix(name, "uploads/"):
			put(t, filepath.Join(e.root, filepath.FromSlash(name)), body)
		}
	}
	conn, st := openStore(t, e.root)
	var name string
	if err := conn.QueryRow(`SELECT display_name FROM accounts`).Scan(&name); err != nil || name != "原来的店" {
		t.Fatal(name, err)
	}
	if v, err := st.GetSetting(store.KeyTavilyAPIKey); err != nil || v != "tvly-很秘密" {
		t.Fatal(v, err)
	}
	if b, _ := os.ReadFile(filepath.Join(e.Uploads, "a.png")); string(b) != "图片" {
		t.Fatal(string(b))
	}
	// 没有主密钥时要停下来说清楚，不能新建一个。
	if sealed, err := st.HasSealed(); err != nil || !sealed {
		t.Fatal(sealed, err)
	}
	if _, err := secret.LoadKey("", filepath.Join(e.root, "nokey"), false); err == nil {
		t.Fatal("没有主密钥也没报错")
	}
}

// 只清自己做的：升级前的备份、别的文件、改了名的都不动。
func TestPruneOnlyOwnBackups(t *testing.T) {
	e := newEnv(t)
	at := time.Date(2026, 1, 1, 3, 30, 0, 0, time.UTC)
	for i := range 4 {
		if _, err := e.Run(t.Context(), at.AddDate(0, 0, i)); err != nil {
			t.Fatal(err)
		}
	}
	keep := []string{"clanreach-backup-20200101-000000.zip", "data.db.before-upgrade-20200101-000000", "客户.zip", "clanreach-backup-20200101-000000.zip.bak", "partial.txt"}
	for _, n := range keep {
		put(t, filepath.Join(e.Dir, n), "不是程序做的")
	}
	if err := e.Prune(2, "clanreach-backup-20260104-033000.zip"); err != nil {
		t.Fatal(err)
	}
	list, err := e.List()
	if err != nil || len(list) != 2 || list[0].Name != "clanreach-backup-20260104-033000.zip" || list[1].Name != "clanreach-backup-20260103-033000.zip" {
		t.Fatal(list, err)
	}
	// 系统时间被调回去时，刚做好的那份看起来最旧，也要留着。
	f, err := e.Run(t.Context(), at.AddDate(-1, 0, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Prune(1, f.Name); err != nil {
		t.Fatal(err)
	}
	if list, _ = e.List(); len(list) != 1 || list[0].Name != f.Name {
		t.Fatal(list)
	}
	e.CleanPartial()
	for _, n := range keep {
		if _, err := os.Stat(filepath.Join(e.Dir, n)); err != nil {
			t.Errorf("%s 被删了", n)
		}
	}
	for _, bad := range []string{"../data.db", "data.db", "clanreach-backup-20260104-033000.zip/../x", ""} {
		if f, err := e.Open(bad); err == nil {
			f.Close()
			t.Errorf("能打开 %q", bad)
		}
	}
}

type fullDisk struct {
	w    io.Writer
	left int
}

func (f *fullDisk) Write(p []byte) (int, error) {
	if f.left -= len(p); f.left < 0 {
		return 0, errors.New("write: database or disk is full")
	}
	return f.w.Write(p)
}

func TestBackupFailuresLeaveNothing(t *testing.T) {
	check := func(name string, e *env, err, want error) {
		t.Helper()
		if err == nil || (want != nil && !errors.Is(err, want)) {
			t.Errorf("%s：%v", name, err)
		}
		if list, _ := e.List(); len(list) != 0 || len(leftovers(t, e.Dir)) != 0 {
			t.Errorf("%s：留下了 %v %v", name, list, leftovers(t, e.Dir))
		}
	}
	now := time.Now()
	e := newEnv(t)
	put(t, filepath.Join(e.Dir, "clanreach-backup-20260101-000000.partial.db"), "上次做到一半")
	e.freeSpace = func(string) (uint64, bool) { return 1000, true }
	_, err := e.Run(t.Context(), now)
	check("空间不够", e, err, ErrNoSpace)

	e.freeSpace = nil
	e.wrap = func(w io.Writer) io.Writer { return &fullDisk{w, 5000} }
	_, err = e.Run(t.Context(), now)
	check("写到一半满了", e, err, ErrNoSpace)

	e.wrap = func(w io.Writer) io.Writer { return &flipper{w: w} }
	_, err = e.Run(t.Context(), now)
	check("写坏了", e, err, nil)

	e.wrap = nil
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = e.Run(ctx, now)
	check("中途停下", e, err, nil)

	good := e.Dir
	for _, dir := range []string{filepath.Join(e.Uploads, "b"), filepath.Join(e.root, "web", "static", "b")} {
		e.Dir = dir
		_, err = e.Run(t.Context(), now)
		check("放在公开的文件夹", e, err, ErrBadDir)
	}
	e.Dir = good
	if _, err := e.Run(t.Context(), now); err != nil {
		t.Fatal("好了以后还是不行", err)
	}
	if _, err := e.Run(t.Context(), now); err == nil {
		t.Fatal("盖掉了同名的备份")
	}
	if list, _ := e.List(); len(list) != 1 {
		t.Fatal(list)
	}
}

// flipper 悄悄写错一些字节，像坏掉的硬盘。
type flipper struct {
	w io.Writer
	n int
}

func (f *flipper) Write(p []byte) (int, error) {
	q := append([]byte(nil), p...)
	if f.n += len(q); f.n > 3000 && len(q) > 100 {
		q[50] ^= 0xff
	}
	return f.w.Write(q)
}

func TestCheckDBFindsDamage(t *testing.T) {
	e := newEnv(t)
	bad := filepath.Join(e.root, "bad.db")
	if _, err := e.conn.Exec(`VACUUM INTO ?`, bad); err != nil {
		t.Fatal(err)
	}
	if err := checkDB(t.Context(), bad); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(bad)
	for i := 8192; i < 12288; i++ {
		b[i] = 0xAA
	}
	put(t, bad, string(b))
	if err := checkDB(t.Context(), bad); err == nil {
		t.Fatal("坏的数据库也通过了")
	}
}

func TestFreeSpace(t *testing.T) {
	if n, ok := freeSpace(t.TempDir()); !ok || n == 0 {
		t.Fatal(n, ok)
	}
}
