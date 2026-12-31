package handlers

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"clanreach/config"
	"clanreach/internal/services"
)

func backupSite(t *testing.T) (*site, *http.Cookie) {
	t.Helper()
	dir := t.TempDir()
	s := newSite(t, &config.Config{DatabasePath: filepath.Join(dir, "data.db"), BackupDir: filepath.Join(dir, "backups"), MasterKeyFile: filepath.Join(dir, "master.key")})
	s.h.backups.Uploads = filepath.Join(dir, "uploads")
	return s, s.setup()
}

func waitBackup(t *testing.T, h *Handler) {
	t.Helper()
	for range 2000 {
		if !h.backups.running.Load() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("备份一直没做完")
}

func TestBackupDue(t *testing.T) {
	if err := services.SetScheduleTimezone("America/New_York"); err != nil {
		t.Fatal(err)
	}
	defer services.SetScheduleTimezone("")
	at := func(s string) time.Time {
		x, err := time.ParseInLocation("2006-01-02 15:04", s, zone())
		if err != nil {
			t.Fatal(err)
		}
		return x.UTC()
	}
	on := backupSettings{On: true, Time: "03:30", Keep: 7}
	ok := func(s string) backupState { return backupState{OK: true, At: at(s), SuccessAt: at(s)} }
	for _, x := range []struct {
		name, now string
		set       backupSettings
		st        backupState
		want      bool
	}{
		{"从没备份过", "2026-05-02 01:00", on, backupState{}, true},
		{"还没到点", "2026-05-02 03:29", on, ok("2026-05-01 03:30"), false},
		{"到点了", "2026-05-02 03:30", on, ok("2026-05-01 03:30"), true},
		{"今天做过", "2026-05-02 23:00", on, ok("2026-05-02 03:31"), false},
		{"关机错过，启动后补", "2026-05-04 09:00", on, ok("2026-05-02 03:31"), true},
		{"关掉了", "2026-05-04 09:00", backupSettings{Time: "03:30"}, ok("2026-05-02 03:31"), false},
		{"刚失败，等一小时", "2026-05-02 04:00", on, backupState{At: at("2026-05-02 03:30"), SuccessAt: at("2026-05-01 03:30")}, false},
		{"失败满一小时再试", "2026-05-02 04:30", on, backupState{At: at("2026-05-02 03:30"), SuccessAt: at("2026-05-01 03:30")}, true},
		{"时间往回调过", "2026-05-02 04:30", on, ok("2027-01-01 03:30"), true},
		{"夏令时跳过的时刻", "2026-03-08 12:00", backupSettings{On: true, Time: "02:30"}, ok("2026-03-07 02:30"), true},
	} {
		if got := backupDue(at(x.now), x.set, x.st); got != x.want {
			t.Errorf("%s：%v", x.name, got)
		}
	}
}

func TestBackupTickAndHomeWarning(t *testing.T) {
	s, ck := backupSite(t)
	h := s.h
	now := time.Now()
	h.backups.now = func() time.Time { return now }
	files := func() int { l, _ := h.backups.List(); return len(l) }
	h.backupTick() // 默认打开，装好就先备份一次
	if h.backupTick(); files() != 1 {
		t.Fatalf("有 %d 份", files())
	}
	if code, d := s.json("POST", "/api/settings/backup", `{"on":true,"time":"03:30","keep":2}`, ck); code != 200 {
		t.Fatal(d)
	}
	for range 3 {
		now = now.AddDate(0, 0, 1)
		h.backupTick()
	}
	if files() != 2 {
		t.Fatalf("该留 2 份，有 %d 份", files())
	}
	home := func(ck *http.Cookie) string { return s.do("GET", "/?skip=1", "", with(ck)).Body.String() }
	if strings.Contains(home(ck), "备份没成功") {
		t.Fatal("成功了还提示")
	}
	// 失败：旧的都留着，首页提示能改设置的人，成员看不到。
	good := h.backups.Dir
	h.backups.Dir = h.backups.Uploads
	now = now.AddDate(0, 0, 1)
	h.backupTick()
	h.backups.Dir = good
	emma, _ := s.join(ck, "Emma", "emma@example.com", "member")
	if files() != 2 || !strings.Contains(home(ck), "最近一次备份没成功") || strings.Contains(home(emma), "备份没成功") {
		t.Fatal("失败提示不对", files())
	}
	if h.backupTick(); files() != 2 {
		t.Fatal("刚失败就又试了")
	}
	// 重启后结果还在；满一小时自动再试，成功后提示消失。
	if New(h.cfg, h.store).backupTrouble() == "" {
		t.Fatal("重启后忘了失败过")
	}
	now = now.Add(time.Hour)
	h.backupTick()
	if strings.Contains(home(ck), "备份没成功") {
		t.Fatal("修好了还提示")
	}
}

func TestBackupPage(t *testing.T) {
	s, ck := backupSite(t)
	emma, _ := s.join(ck, "Emma", "emma@example.com", "member")
	page := s.do("GET", "/settings/backup", "", with(ck))
	for _, want := range []string{"主密钥不在备份里", "master.key", `value="03:30"`, `value="7"`, "还没有备份过", `name="on" checked`} {
		if page.Code != 200 || !strings.Contains(page.Body.String(), want) {
			t.Fatalf("页面少了 %q（%d）", want, page.Code)
		}
	}
	for _, bad := range []string{`{"on":true,"time":"25:00","keep":7}`, `{"on":true,"time":"03:30","keep":0}`, `{"on":true,"time":"03:30","keep":9999}`} {
		if code, _ := s.json("POST", "/api/settings/backup", bad, ck); code != 400 {
			t.Errorf("%s 返回 %d", bad, code)
		}
	}
	s.h.backups.running.Store(true)
	if code, _ := s.json("POST", "/api/settings/backup/run", "{}", ck); code != 409 {
		t.Fatal("同时做了两次", code)
	}
	s.h.backups.running.Store(false)
	if code, d := s.json("POST", "/api/settings/backup/run", "{}", ck); code != 200 {
		t.Fatal(d)
	}
	waitBackup(t, s.h)
	list, err := s.h.backups.List()
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	file := "/api/settings/backup/files/" + list[0].Name
	if b := s.do("GET", "/api/settings/backup/status", "", with(ck)).Body.String(); !strings.Contains(b, list[0].Name) || !strings.Contains(b, "成功") {
		t.Fatal(b)
	}
	code, d := s.json("POST", "/api/settings/backup/download", `{"name":"`+list[0].Name+`"}`, ck)
	if code != 200 || d["url"] != file {
		t.Fatal(code, d)
	}
	w := s.do("GET", file, "", with(ck))
	if w.Code != 200 || !strings.HasPrefix(w.Body.String(), "PK") || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Header().Get("Content-Disposition"), "attachment") {
		t.Fatal(w.Code, w.Header())
	}
	if b := s.do("GET", "/users/audit", "", with(ck)).Body.String(); !strings.Contains(b, "下载备份") {
		t.Fatal("下载没有留下安全记录")
	}
	for _, p := range []string{"..%2Fdata.db", "data.db", "clanreach-backup-20200101-000000.zip"} {
		if w := s.do("GET", "/api/settings/backup/files/"+p, "", with(ck)); w.Code != 404 {
			t.Errorf("%s 返回 %d", p, w.Code)
		}
	}
	// 过了确认时间要重新确认；成员一样都不能用。
	if _, err := s.conn.Exec(`UPDATE sessions SET verified_at = 0`); err != nil {
		t.Fatal(err)
	}
	if code, d := s.json("POST", "/api/settings/backup/download", `{"name":"`+list[0].Name+`"}`, ck); code != 403 || d["verify"] != true {
		t.Fatal(code, d)
	}
	if w := s.do("GET", file, "", with(ck)); w.Code != 403 {
		t.Fatal(w.Code)
	}
	for _, x := range [][2]string{{"GET", "/settings/backup"}, {"POST", "/api/settings/backup"}, {"POST", "/api/settings/backup/run"}, {"GET", "/api/settings/backup/status"}, {"GET", file}, {"POST", "/api/settings/backup/download"}} {
		if w := s.do(x[0], x[1], "", with(emma)); w.Code != 403 {
			t.Errorf("成员 %s %s 返回 %d", x[0], x[1], w.Code)
		}
	}
	if _, err := os.Stat(filepath.Join(s.h.backups.Dir, list[0].Name)); err != nil {
		t.Fatal(err)
	}
}
