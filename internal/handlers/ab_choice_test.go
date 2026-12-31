package handlers

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"clanreach/config"
	"clanreach/internal/store"
)

func TestChooseABFromPage(t *testing.T) {
	s := newSite(t, &config.Config{BaseURL: "https://crm.example.com"})
	admin := s.setup()
	s.box(1, "me@send.test", 25, false)
	_ = s.h.store.SetSetting(store.KeyPostalAddress, "1 Main St")
	st := s.h.store.As(1)
	setup := func(done bool) (int64, string) {
		t.Helper()
		id := s.round(1, 20)
		if _, _, _, err := st.SetupABTest(id, "主题 <b>B</b>", "<p>b</p>", 24); err != nil {
			t.Fatal(err)
		}
		if done {
			_, _ = s.conn.Exec(`UPDATE recipients SET status = 'sent', sent_at = datetime('now', '-1 hour') WHERE campaign_id = ? AND status = 'pending'`, id)
			_, _ = s.conn.Exec(`UPDATE campaigns SET status = 'ab_testing' WHERE id = ?`, id)
		}
		return id, fmt.Sprintf("/campaigns/%d", id)
	}
	post := func(path, body string, want int, text string) {
		t.Helper()
		code, d := s.json("POST", path+"/ab", body, admin)
		if got := fmt.Sprint(d["message"], d["error"]); code != want || !strings.Contains(got, text) {
			t.Fatalf("%s 返回 %d %s，应为 %d %s", body, code, got, want, text)
		}
	}

	// 等结果时：说清楚规则，人太少也说清楚，三个按钮都在。
	id, path := setup(true)
	body := s.page(path, admin, "看结果", "每版至少发出 30 封", "打开率不算进去", "A 版 5 人、B 版 5 人，不到 30 人",
		"用 A 版发给剩下的 10 位", "用 B 版发给剩下的 10 位", "再等 24 小时", "主题 &lt;b&gt;B&lt;/b&gt;")
	if strings.Contains(body, "（胜出）") {
		t.Error("还没结果就写了胜出")
	}
	for _, bad := range []string{`{}`, `{"choice":"C"}`, `{"choice":1}`, `x`} {
		post(path, bad, 400, "")
	}
	post("/campaigns/999", `{"choice":"A"}`, 404, "不存在")
	post(path, `{"choice":"wait","wait_hours":24}`, 200, "看结果")
	post(path, `{"choice":"wait","wait_hours":24}`, http.StatusConflict, "刷新")
	post(path, `{"choice":"B"}`, 200, "剩下的 10 位都用 B 版。一分钟内开始发")
	post(path, `{"choice":"A"}`, http.StatusConflict, "已经定好")
	body = s.page(path, admin, "手动选了 B 版", "剩下的人用这版")
	if strings.Contains(body, "胜出") || strings.Contains(body, `id="ab-actions"`) {
		t.Error("手动选的写成了胜出，或者还能再选")
	}
	s.page(path+"?tab=people", admin, "B（剩下的人）")
	s.page(path+"/edit", admin, "已经定了剩下的人用 B 版")

	// 测试组没发：能选，发送安排不变；正在发：不让选。
	id, path = setup(false)
	body = s.page(path, admin, "测试组还有 10 封没发", "发送时间不变", "用 A 版发给剩下的 20 位")
	if strings.Contains(body, `data-ab="wait"`) {
		t.Error("还没开始计时，不该有再等 24 小时")
	}
	_, _ = s.conn.Exec(`UPDATE campaigns SET status = 'sending' WHERE id = ?`, id)
	if body = s.page(path, admin, "测试组正在发"); strings.Contains(body, `id="ab-actions"`) {
		t.Error("正在发时还能选")
	}
	post(path, `{"choice":"A"}`, http.StatusConflict, "等这一批发完")
	_, _ = s.conn.Exec(`UPDATE campaigns SET status = 'draft' WHERE id = ?`, id)
	post(path, `{"choice":"A"}`, 200, "这一轮是草稿")

	// 没比出来的不写胜出；旧规则定的照旧显示。
	id, path = setup(true)
	_, _ = s.conn.Exec(`UPDATE campaigns SET ab_winner = 'A', ab_note = '没比出明显差别，按原版（A 版）发：x' WHERE id = ?`, id)
	s.page(path, admin, "A 版胜出，剩下的人都用 A 版", "（胜出）")
	_, _ = s.conn.Exec(`INSERT INTO ab_outcomes VALUES (?, 'no_diff')`, id)
	if body = s.page(path, admin, "没比出明显差别，剩下的人按原版"); strings.Contains(body, "胜出") {
		t.Error("没比出来却写了胜出")
	}

	// 一封都没发出去；没开 A/B。
	id, path = setup(true)
	_, _ = s.conn.Exec(`UPDATE recipients SET status = 'failed', sent_at = NULL WHERE campaign_id = ? AND status = 'sent'`, id)
	s.page(path, admin, "测试组一封都没发出去", "系统不会自动往下发")
	post(fmt.Sprintf("/campaigns/%d", s.round(1, 2)), `{"choice":"A"}`, 400, "没有开 A/B")

	// 邮箱用不了时不生效。
	id, path = setup(true)
	_, _ = s.conn.Exec(`DELETE FROM mailboxes`)
	if code, _ := s.json("POST", path+"/ab", `{"choice":"A"}`, admin); code == 200 {
		t.Error("没有邮箱也说开始发了")
	}
	if r, _ := st.GetABResult(id); r.Winner != "" {
		t.Error("没生效却记下了")
	}
}
