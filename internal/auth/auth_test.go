package auth

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"clanreach/internal/db"
)

const goodPW = "correct horse 1"

var ctx = context.Background()

func service(t *testing.T) (*Service, *sql.DB) {
	t.Helper()
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	s, err := New(conn)
	if err != nil {
		t.Fatal(err)
	}
	return s, conn
}

func admin(t *testing.T, s *Service) *User {
	t.Helper()
	u, err := s.CreateFirstAdmin(ctx, "Alex", " Alex@Example.com ", goodPW, Client{})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func count(t *testing.T, conn *sql.DB, q string, args ...any) (n int) {
	t.Helper()
	if err := conn.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return
}

func TestFirstAdminOnlyOnce(t *testing.T) {
	s, conn := service(t)
	if _, err := conn.Exec(`INSERT INTO campaigns (name, subject, html_body) VALUES ('旧轮次', 's', 'b')`); err != nil {
		t.Fatal(err)
	}
	var ok atomic.Int32
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Go(func() {
			_, err := s.CreateFirstAdmin(ctx, "U", string(rune('a'+i))+"@example.com", goodPW, Client{})
			if err == nil {
				ok.Add(1)
			} else if !errors.Is(err, ErrAlreadySetUp) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if ok.Load() != 1 || count(t, conn, `SELECT COUNT(*) FROM users`) != 1 {
		t.Fatalf("成功 %d 次", ok.Load())
	}
	if count(t, conn, `SELECT COUNT(*) FROM campaigns WHERE owner_user_id IS NULL`) != 0 {
		t.Fatal("旧数据没有归给管理员")
	}
}

func TestFirstAdminInput(t *testing.T) {
	s, _ := service(t)
	for _, c := range [][3]string{{"A", "a@example.com", "short"}, {"", "a@example.com", goodPW}, {"A", "nope", goodPW}, {"A", "x <a@example.com>", goodPW}} {
		var bad InputError
		if _, err := s.CreateFirstAdmin(ctx, c[0], c[1], c[2], Client{}); !errors.As(err, &bad) {
			t.Errorf("%v: %v", c, err)
		}
	}
}

func TestLoginAndSession(t *testing.T) {
	s, conn := service(t)
	u := admin(t, s)
	if !u.Can(PermUsers) || u.Can("") {
		t.Fatal("管理员权限不对")
	}
	_, _, e1 := s.Login(ctx, "alex@example.com", "wrong password", Client{})
	_, _, e2 := s.Login(ctx, "nobody@example.com", "wrong password", Client{})
	if !errors.Is(e1, ErrBadLogin) || e1.Error() != e2.Error() {
		t.Fatalf("提示不一样：%v / %v", e1, e2)
	}
	token, _, err := s.Login(ctx, "ALEX@example.com", goodPW, Client{IP: "192.0.2.1"})
	if err != nil {
		t.Fatal(err)
	}
	if count(t, conn, `SELECT COUNT(*) FROM sessions WHERE CAST(token_hash AS TEXT) = ?`, token) != 0 {
		t.Fatal("令牌明文进了数据库")
	}
	if _, err := s.Lookup(ctx, token); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`UPDATE users SET status = 'disabled'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Lookup(ctx, token); !errors.Is(err, ErrNoSession) {
		t.Fatalf("禁用后还能用：%v", err)
	}
	if _, _, err := s.Login(ctx, "alex@example.com", goodPW, Client{}); !errors.Is(err, ErrBadLogin) {
		t.Fatalf("禁用的人还能登录，或提示不同：%v", err)
	}
	var log string
	_ = conn.QueryRow(`SELECT group_concat(event || detail || ip || user_agent) FROM auth_audit_logs`).Scan(&log)
	if strings.Contains(log, goodPW) || strings.Contains(log, token) || strings.Contains(log, "wrong password") {
		t.Fatal("审计日志里有密码或令牌")
	}
}

func TestSessionExpiry(t *testing.T) {
	s, _ := service(t)
	admin(t, s)
	now := time.Now()
	s.now = func() time.Time { return now }
	token, _, err := s.Login(ctx, "alex@example.com", goodPW, Client{})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 15; i++ { // 一直在用，每 11 小时来一次
		now = now.Add(11 * time.Hour)
		if _, err := s.Lookup(ctx, token); err != nil {
			t.Fatalf("第 %d 次：%v", i, err)
		}
	}
	now = now.Add(4 * time.Hour) // 满 7 天
	if _, err := s.Lookup(ctx, token); !errors.Is(err, ErrNoSession) {
		t.Fatal("超过 7 天还能用")
	}
	token, _, _ = s.Login(ctx, "alex@example.com", goodPW, Client{})
	now = now.Add(12 * time.Hour)
	if _, err := s.Lookup(ctx, token); !errors.Is(err, ErrNoSession) {
		t.Fatal("闲置 12 小时还能用")
	}
}

func TestThrottle(t *testing.T) {
	s, _ := service(t)
	admin(t, s)
	now := time.Now()
	s.now = func() time.Time { return now }
	for _, email := range []string{"alex@example.com", "nobody@example.com"} { // 账号在不在，表现一样
		var bad, wait atomic.Int32
		var wg sync.WaitGroup
		for range 12 { // 同时发来也只放过 5 次
			wg.Go(func() {
				_, _, err := s.Login(ctx, email, "wrong password", Client{})
				var w ErrTooMany
				if errors.As(err, &w) {
					wait.Add(1)
				} else if errors.Is(err, ErrBadLogin) {
					bad.Add(1)
				} else {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if bad.Load() != 5 || wait.Load() != 7 {
			t.Fatalf("%s：验证 %d 次，拦下 %d 次", email, bad.Load(), wait.Load())
		}
	}
	// 密码对也要等，等够了就能登录，之后清零。
	var w ErrTooMany
	if _, _, err := s.Login(ctx, "alex@example.com", goodPW, Client{}); !errors.As(err, &w) {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Second)
	if _, _, err := s.Login(ctx, "alex@example.com", goodPW, Client{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Login(ctx, "alex@example.com", "wrong password", Client{}); !errors.Is(err, ErrBadLogin) {
		t.Fatal("成功后没有清零")
	}
	if waitAfter(4) != 0 || waitAfter(5) != time.Second || waitAfter(7) != 4*time.Second || waitAfter(100) != 15*time.Minute {
		t.Fatal("等待时间不对")
	}
}

func TestChangePasswordRevokesOthers(t *testing.T) {
	s, _ := service(t)
	admin(t, s)
	mine, _, _ := s.Login(ctx, "alex@example.com", goodPW, Client{})
	other, _, _ := s.Login(ctx, "alex@example.com", goodPW, Client{})
	sess, err := s.Lookup(ctx, mine)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ChangePassword(ctx, sess, "wrong password", "brand new pw 2", Client{}); err == nil {
		t.Fatal("旧密码不对也改成功了")
	}
	fresh, err := s.ChangePassword(ctx, sess, goodPW, "brand new pw 2", Client{})
	if err != nil {
		t.Fatal(err)
	}
	for _, old := range []string{mine, other} {
		if _, err := s.Lookup(ctx, old); !errors.Is(err, ErrNoSession) {
			t.Fatal("旧会话还能用")
		}
	}
	if _, err := s.Lookup(ctx, fresh); err != nil {
		t.Fatal("当前浏览器也被退出了")
	}
	if _, _, err := s.Login(ctx, "alex@example.com", goodPW, Client{}); !errors.Is(err, ErrBadLogin) {
		t.Fatal("旧密码还能登录")
	}
}
