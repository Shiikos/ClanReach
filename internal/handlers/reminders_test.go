package handlers

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"clanreach/config"
	"clanreach/internal/models"
	"clanreach/internal/services"
	"clanreach/internal/store"
)

func (s *site) shop(name, email string) int64 {
	s.t.Helper()
	id, err := s.h.store.CreateAccount(&models.Account{DisplayName: name})
	if err != nil {
		s.t.Fatal(err)
	}
	if _, err := s.h.store.CreateContact(&models.Contact{AccountID: id, Email: email, Score: 50}); err != nil {
		s.t.Fatal(err)
	}
	return id
}

// reply 造一封 userID 的邮箱里收到的回信。
func (s *site) reply(userID int64, email, category, body string) int64 {
	s.t.Helper()
	res, err := s.conn.Exec(`INSERT INTO inbound_replies (source_id, recipient_id, campaign_id, contact_email, from_name, subject, body, received_at, category, mailbox_user_id)
		VALUES ((SELECT COALESCE(MAX(source_id), 0) + 1 FROM inbound_replies), 0, 0, ?, 'Ivy', 'Re: hello', ?, ?, ?, ?)`,
		email, body, time.Now().UTC().Format("2006-01-02 15:04:05"), category, userID)
	if err != nil {
		s.t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (s *site) must(method, path, body string, ck *http.Cookie, want int) string {
	s.t.Helper()
	code, d := s.json(method, path, body, ck)
	if code != want {
		s.t.Fatalf("%s %s 返回 %d %v，要 %d", method, path, code, d, want)
	}
	if want == 200 {
		return fmt.Sprint(d["message"])
	}
	return fmt.Sprint(d["error"])
}

func day(n int) string { return time.Now().In(zone()).AddDate(0, 0, n).Format("2006-01-02") }

func TestReminderFlow(t *testing.T) {
	s := newSite(t, &config.Config{})
	admin := s.setup()
	_ = s.h.store.SetSetting("onboarding_done", "1")
	bob, bobID := s.join(admin, "Bob", "bob@x.test", "member")
	eve, _ := s.join(admin, "Eve", "eve@x.test", "member")
	shop := s.shop("Ivy <b>Shop</b>", "ivy@shop.test")
	create := fmt.Sprintf("/api/customers/%d/reminders", shop)

	for _, bad := range []string{
		`{"date":"","note":"x"}`, `{"date":"2026-13-40","note":"x"}`, `{"date":"` + day(-1) + `","note":"x"}`, `{"date":"2999-01-01","note":"x"}`,
		`{"date":"` + day(1) + `","note":"  "}`, `{"date":"` + day(1) + `","note":"` + strings.Repeat("长", 201) + `"}`,
		`{"date":"` + day(1) + `","time":"25:00","note":"x"}`, `{"date":"` + day(1) + `","note":"x","user_id":99}`, `[]`,
	} {
		s.must("POST", create, bad, admin, 400)
	}
	s.must("POST", "/api/customers/999/reminders", `{"date":"`+day(1)+`","note":"x"}`, admin, 404)

	s.must("POST", create, `{"date":"`+day(0)+`","note":"<script>call</script>\n today"}`, admin, 200)
	s.must("POST", create, fmt.Sprintf(`{"date":%q,"time":"15:30","note":"assigned","user_id":%d}`, day(3), bobID), admin, 200)

	home := s.page("/", admin)
	if !strings.Contains(home, "今天要做 1") || !strings.Contains(home, "&lt;script&gt;call&lt;/script&gt; today") || strings.Contains(home, "<script>call") || strings.Contains(home, "assigned") {
		t.Fatal("首页不对")
	}
	if p := s.page("/reminders", bob); !strings.Contains(p, "assigned") || !strings.Contains(p, "15:30") || strings.Contains(p, "script&gt;call") || strings.Contains(p, "所有人的") {
		t.Fatal("Bob 的提醒页不对")
	}
	// 普通用户改网址也看不到所有人的。
	if p := s.page("/reminders?who=all", eve); strings.Contains(p, "assigned") {
		t.Fatal("成员看到了别人的提醒")
	}
	if p := s.page("/reminders?who=given", admin); !strings.Contains(p, "assigned") {
		t.Fatal("看不到指派出去的")
	}
	panel := s.page(fmt.Sprintf("/customers/%d?partial=1", shop), eve)
	if !strings.Contains(panel, "Alex设了提醒") || !strings.Contains(panel, "Bob来做") {
		t.Fatal("往来记录里没有提醒")
	}
	// 给 AI 写信用的往来记录里不带内部提醒。
	if ev, _ := s.h.store.AccountEvents(shop, 30); len(ev) != 0 {
		t.Fatal(ev)
	}

	list, _ := s.h.store.ListReminders(store.ReminderFilter{})
	first, second := list[0].ID, list[1].ID
	api := func(id int64, x string) string { return fmt.Sprintf("/api/reminders/%d%s", id, x) }
	s.must("POST", api(second, "/done"), `{}`, eve, 403)
	s.must("DELETE", api(second, ""), ``, eve, 403)

	// 推迟从今天算起，钟点不变。
	s.must("POST", api(second, "/snooze"), `{"to":"never"}`, bob, 400)
	s.must("POST", api(second, "/snooze"), `{"to":"week"}`, bob, 200)
	if r, _ := s.h.store.GetReminder(second); r.Date != day(7) || r.Time != "15:30" {
		t.Fatal(r)
	}
	// 过期的显示过期几天，只改内容时不用换日期。
	if _, err := s.conn.Exec(`UPDATE reminders SET due_date = ? WHERE id = ?`, day(-2), first); err != nil {
		t.Fatal(err)
	}
	if p := s.page("/", admin); !strings.Contains(p, "过期 2 天") {
		t.Fatal("首页没写过期")
	}
	s.must("POST", api(first, ""), `{"date":"`+day(-2)+`","note":"changed"}`, admin, 200)
	s.must("POST", api(first, ""), `{"date":"`+day(-1)+`","note":"changed"}`, admin, 400)

	// 停用 Bob：提醒还在，管理员首页有提示，能转走；停用的人不能再接新的。
	s.must("POST", fmt.Sprintf("/api/users/%d/active", bobID), `{"active":false}`, admin, 200)
	if p := s.page("/", admin); !strings.Contains(p, "已停用的人还有 1 条") {
		t.Fatal("首页没提示停用的人的提醒")
	}
	if p := s.page("/", eve); strings.Contains(p, "已停用的人还有") {
		t.Fatal("成员也看到了")
	}
	if p := s.page("/reminders?who=off", admin); !strings.Contains(p, "assigned") || !strings.Contains(p, "已停用") {
		t.Fatal("看不到停用的人的提醒")
	}
	if p := s.page("/users", admin); !strings.Contains(p, "1 条提醒转给") {
		t.Fatal("用户管理里没有转交提醒")
	}
	s.must("POST", create, fmt.Sprintf(`{"date":%q,"note":"x","user_id":%d}`, day(1), bobID), admin, 400)
	// 只改日期时，可以还留在停用的人名下。
	s.must("POST", api(second, ""), fmt.Sprintf(`{"date":%q,"note":"assigned","user_id":%d}`, day(4), bobID), admin, 200)
	hand := fmt.Sprintf("/api/users/%d/transfer-reminders", bobID)
	s.must("POST", hand, fmt.Sprintf(`{"to":%d}`, bobID), admin, 400)
	s.must("POST", hand, `{"to":1}`, eve, 403)
	if m := s.must("POST", hand, `{"to":1}`, admin, 200); !strings.Contains(m, "1 条") {
		t.Fatal(m)
	}
	if !strings.Contains(s.page("/users/audit", admin), "转交提醒") {
		t.Fatal("没记安全记录")
	}

	// 完成只算一次；再点说明已经做完。
	s.must("POST", api(first, "/done"), `{}`, admin, 200)
	s.must("POST", api(first, "/done"), `{}`, admin, 409)
	if p := s.page(fmt.Sprintf("/customers/%d?partial=1", shop), admin); !strings.Contains(p, "Alex做完了提醒：changed") {
		t.Fatal("往来记录里没有完成")
	}
	// 店删了，首页和提醒页照常打开。
	s.must("POST", "/api/customers/delete", fmt.Sprintf(`{"account_ids":[%d]}`, shop), admin, 200)
	s.page("/", admin)
	if p := s.page("/reminders", admin); !strings.Contains(p, "没有未完成的提醒") {
		t.Fatal("删店后提醒还在")
	}
	s.must("POST", api(second, "/done"), `{}`, admin, 404)
}

// 「今天」按系统设置的时区算；换了时区，写好的日期不变。
func TestReminderTimezone(t *testing.T) {
	defer func(l *time.Location) { _ = services.SetScheduleTimezone(l.String()) }(zone())
	r := []store.Reminder{{Date: "2026-05-02", Time: "08:00"}}
	at := time.Date(2026, 5, 1, 20, 0, 0, 0, time.UTC)
	for name, want := range map[string]string{"Asia/Shanghai": "今天", "America/New_York": "明天"} {
		if err := services.SetScheduleTimezone(name); err != nil {
			t.Fatal(err)
		}
		if v := reminderViews(r, nil, at.In(zone()))[0]; v.Tag != want || !strings.HasPrefix(v.When, "5 月 2 日 08:00") {
			t.Errorf("%s: %+v", name, v)
		}
	}
}

func TestReplyReminderHint(t *testing.T) {
	s := newSite(t, &config.Config{})
	admin := s.setup()
	shop := s.shop("Ivy", "ivy@shop.test")
	later, other := s.reply(1, "ivy@shop.test", services.ReplyLater, "Not now, please write again in two weeks"), s.reply(1, "ivy@shop.test", services.ReplyInterested, "in two weeks")
	p := s.page(fmt.Sprintf("/replies/%d", later), admin)
	if !strings.Contains(p, "对方说以后再说，设个提醒吧") || !strings.Contains(p, `data-date="`+day(14)+`"`) || !strings.Contains(p, "in two weeks」") {
		t.Fatal("没有提示或没预填")
	}
	// 只是提示，没有自动建。
	if n, _ := s.h.store.CountReminders(store.ReminderFilter{WithDone: true}); n != 0 {
		t.Fatal("自动建了提醒")
	}
	if p := s.page(fmt.Sprintf("/replies/%d", other), admin); strings.Contains(p, "设个提醒吧") || !strings.Contains(p, "＋ 设提醒") {
		t.Fatal("别的分类不该提示，但要能设")
	}
	s.must("POST", fmt.Sprintf("/api/customers/%d/reminders", shop), `{"date":"`+day(14)+`","note":"again"}`, admin, 200)
	if p := s.page(fmt.Sprintf("/replies/%d", later), admin); strings.Contains(p, "设个提醒吧") || !strings.Contains(p, "again") {
		t.Fatal("设过了还在提示")
	}
}
