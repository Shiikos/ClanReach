package handlers

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"clanreach/config"
	"clanreach/internal/models"
	"clanreach/internal/services"
	"clanreach/internal/store"
)

// box 给一个人填好邮箱，发信服务器是假的。
func (s *site) box(userID int64, from string, port int, assigned bool) {
	s.t.Helper()
	if err := s.h.store.SaveMailbox(&store.Mailbox{UserID: userID, Assigned: assigned, From: from, SMTPHost: "127.0.0.1", SMTPPort: port, SMTPUser: from, SMTPPass: "x", Security: "none", Auth: "plain"}); err != nil {
		s.t.Fatal(err)
	}
}

func (s *site) round(userID int64, n int) int64 {
	s.t.Helper()
	st := s.h.store.As(userID)
	id, err := st.CreateCampaign("一轮", "Hi", "<p>x</p>", false, "manual")
	if err != nil {
		s.t.Fatal(err)
	}
	for i := range n {
		if err := st.AddRecipient(id, fmt.Sprintf("a%d@shop%d-%d.test", i, id, i), "", fmt.Sprintf("tk-%d-%d", id, i)); err != nil {
			s.t.Fatal(err)
		}
	}
	return id
}

func (s *site) page(path string, ck *http.Cookie, parts ...string) string {
	s.t.Helper()
	w := s.do("GET", path, "", with(ck))
	if w.Code != 200 {
		s.t.Fatalf("%s 返回 %d %s", path, w.Code, w.Body)
	}
	for _, p := range parts {
		if !strings.Contains(w.Body.String(), p) {
			s.t.Errorf("%s 上没有「%s」", path, p)
		}
	}
	return w.Body.String()
}

func TestSaveSendLimit(t *testing.T) {
	s := newSite(t, &config.Config{})
	admin := s.setup()
	emma, id := s.join(admin, "Emma", "emma@example.com", "member")
	uid := "/api/users/" + strconv.FormatInt(id, 10) + "/mailbox/limit"
	post := func(path, body string, ck *http.Cookie, want int) {
		t.Helper()
		if code, d := s.json("POST", path, body, ck); code != want {
			t.Errorf("%s %s 返回 %d %v，应为 %d", path, body, code, d, want)
		}
	}
	post("/api/mailbox/limit", `{"daily_limit":50}`, emma, 400) // 还没有邮箱
	s.box(id, "emma@send.test", 25, false)
	s.page("/mailbox", emma, "每天发多少", "今天最多 100 封", "建议：", "检查发信域名") // 全新安装的默认值看得到
	for _, bad := range []string{`{"daily_limit":-1}`, `{"daily_limit":5001}`, `{"daily_limit":"x"}`, `{"daily_limit":1.5}`, `{"daily_limit":0,"warmup":true}`} {
		post("/api/mailbox/limit", bad, emma, 400)
	}
	post("/api/mailbox/limit", `{"daily_limit":80,"warmup":true}`, emma, 200)
	s.page("/mailbox", emma, "今天最多 10 封", "预热第 1 天，会慢慢加到 80 封", `value="80"`)
	// 自己填的邮箱，别人改不了。
	post(uid, `{"daily_limit":5}`, admin, 400)
	post(uid, `{"daily_limit":5}`, emma, 403)

	// 管理员分配的：本人只能看，管理员能改。
	s.box(id, "emma@send.test", 25, true)
	post("/api/mailbox/limit", `{"daily_limit":0}`, emma, 403)
	post(uid, `{"daily_limit":30}`, admin, 200)
	if body := s.page("/mailbox", emma, "管理员设的上限是每天 30 封", "要改请找管理员"); strings.Contains(body, `id="limit-form"`) {
		t.Error("分配的邮箱还显示能改的表单")
	}
	s.page("/users", admin, "data-limit", `value="30"`)
	if l, err := s.h.store.GetSendLimit(id); err != nil || l != (store.SendLimit{Limit: 30}) {
		t.Fatalf("%+v %v", l, err)
	}
	var n int
	_ = s.conn.QueryRow(`SELECT COUNT(*) FROM auth_audit_logs WHERE event = 'mailbox.limit'`).Scan(&n)
	if n != 2 {
		t.Errorf("安全记录 %d 条，应为 2", n)
	}
}

// 今天发满后点发送：不开始发，直接排到明天，各个页面都写清楚。
func TestSendWhenDailyLimitReached(t *testing.T) {
	s := newSite(t, &config.Config{BaseURL: "https://crm.example.com"})
	admin := s.setup()
	port, mails := fakeSMTP(t)
	s.box(1, "me@send.test", port, false)
	_ = s.h.store.SetSetting(store.KeyPostalAddress, "1 Main St")
	st := s.h.store.As(1)
	if err := st.SetSendLimit(1, store.SendLimit{Limit: 2}); err != nil {
		t.Fatal(err)
	}
	id := s.round(1, 5)
	path := "/campaigns/" + strconv.FormatInt(id, 10)
	s.page(path, admin, "今天还能发 2 封。按现在的上限，5 封大约要 3 天发完")
	for range 2 {
		if _, err := st.ReserveSend("me@send.test", services.SendOutreach); err != nil {
			t.Fatal(err)
		}
	}
	s.page(path, admin, "今天已经发满上限 2 封。这 5 封从明天开始发，大约要 3 天发完")
	code, d := s.json("POST", path+"/send", "{}", admin)
	if msg, _ := d["message"].(string); code != 200 || !strings.Contains(msg, "今天到上限了，明天") || !strings.Contains(msg, "还剩 5 位") {
		t.Fatalf("%d %v", code, d)
	}
	for _, p := range []string{path, "/", "/campaigns"} {
		want := []string{"到每天上限，自动继续"}
		if p == path {
			want = append(want, "今天到上限了，明天", "还剩 5 位", "不用再点")
		} else if p == "/" {
			want = []string{"今天到上限了，明天", "还剩 5 位"}
		}
		s.page(p, admin, want...)
	}
	// 还没到明天又点「现在就发」：说明原因，排期不变。
	if code, d := s.json("POST", path+"/send", "{}", admin); code != http.StatusConflict || !strings.Contains(fmt.Sprint(d["error"]), "调高上限") {
		t.Fatalf("%d %v", code, d)
	}
	// 调高以后能马上接着发。
	_ = st.SetSendLimit(1, store.SendLimit{Limit: 100})
	old := services.MinSendIntervalMs
	services.MinSendIntervalMs = 1
	defer func() { services.MinSendIntervalMs = old }()
	_ = s.h.store.SetSetting(store.KeySendIntervalMs, "1")
	if code, d := s.json("POST", path+"/send", "{}", admin); code != 200 || !strings.Contains(fmt.Sprint(d["message"]), "已开始发送 5 封") {
		t.Fatalf("%d %v", code, d)
	}
	for range 5 {
		select {
		case <-mails:
		case <-time.After(20 * time.Second):
			t.Fatal("没发出来")
		}
	}
	for i := 0; ; i++ {
		if c, _ := s.h.store.GetCampaign(id); c.Status == "sent" {
			break
		} else if i > 200 {
			t.Fatalf("停在 %s", c.Status)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// 单独写给一家的信也受限制；回复客户不受限制，但会计数；测试信也计数。
func TestSingleMailLimitedButReplyIsNot(t *testing.T) {
	s := newSite(t, &config.Config{})
	admin := s.setup()
	port, mails := fakeSMTP(t)
	s.box(1, "me@send.test", port, false)
	st := s.h.store.As(1)
	_ = st.SetSendLimit(1, store.SendLimit{Limit: 1})
	if _, err := st.ReserveSend("me@send.test", services.SendOutreach); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertCustomer(&models.Customer{Email: "amy@amy.test", StoreName: "Amy 店"}); err != nil {
		t.Fatal(err)
	}
	c, err := st.GetCustomerByEmail("amy@amy.test")
	if err != nil {
		t.Fatal(err)
	}
	code, d := s.json("POST", fmt.Sprintf("/api/customers/%d/send", c.AccountID), `{"subject":"Hi","body":"hello","mode":"now"}`, admin)
	if code != 200 || !strings.Contains(fmt.Sprint(d["message"]), "今天到每天的发信上限了") {
		t.Fatalf("%d %v", code, d)
	}
	rid := s.round(1, 1)
	rs, _ := st.ListRecipients(rid)
	if _, err := st.SaveInboundReply(models.InboundReply{SourceID: 9, RecipientID: rs[0].ID, CampaignID: rid, ContactEmail: rs[0].Email, Subject: "Re", Body: "?", ReceivedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if w := s.do("POST", "/replies/1/send", url.Values{"body": {"thanks"}}.Encode(), with(admin)); !strings.Contains(w.Header().Get("Location"), "sent=1") {
		t.Fatalf("回复被拦住了：%d %s", w.Code, w.Header().Get("Location"))
	}
	if code, d := s.json("POST", "/api/mailbox/test", "{}", admin); code != 200 {
		t.Fatalf("%d %v", code, d)
	}
	<-mails
	<-mails
	if q, _ := st.MySendQuota(); q.Used != 3 {
		t.Fatalf("回复和测试信也要计数：%+v", q)
	}
}

func TestFollowupTabShowsLimit(t *testing.T) {
	s := newSite(t, &config.Config{})
	admin := s.setup()
	s.box(1, "me@send.test", 25, false)
	id := s.round(1, 2)
	st := s.h.store
	_ = st.SaveCampaignFollowups(id, true, []models.CampaignFollowup{{Step: 1, DelayDays: 3, Condition: "unreplied", Subject: "f", HTMLBody: "x", Status: "active"}})
	if _, err := s.conn.Exec(`UPDATE recipients SET status = 'sent', sent_at = datetime('now', '-5 days')`); err != nil {
		t.Fatal(err)
	}
	fs, _ := st.GetActiveFollowups()
	if first, err := st.MarkFollowupHeld(fs[0].ID, time.Now()); err != nil || !first {
		t.Fatal(first, err)
	}
	s.page(fmt.Sprintf("/campaigns/%d?tab=follow", id), admin, "还有 2 封到期的跟进没发，明天自动接着发")
}

func TestLimitHoldText(t *testing.T) {
	now := time.Date(2026, 3, 10, 15, 0, 0, 0, zone())
	for _, c := range []struct {
		at   time.Time
		want string
	}{
		{now.AddDate(0, 0, 1), "今天到上限了，明天 15:00 自动继续，还剩 3 位"},
		{now.Add(2 * time.Hour), "昨天到上限了，今天 17:00 自动继续，还剩 3 位"},
		{now.AddDate(0, 0, 3), "到每天的上限了，3 月 13 日 15:00 起自动继续，还剩 3 位"},
		{now.Add(-time.Minute), "昨天到上限停下了，马上自动继续，还剩 3 位"},
	} {
		if got := limitHoldText(store.LimitHold{Resume: c.at, Left: 3}, now); got != c.want {
			t.Errorf("%q，应为 %q", got, c.want)
		}
	}
}

type stubDNS struct{ asked chan string }

func (d stubDNS) LookupTXT(_ context.Context, name string) ([]string, error) {
	d.asked <- name
	if name == "send.test" {
		return []string{"v=spf1 <script>alert(1)</script> ~all"}, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
}

func TestCheckMyDomain(t *testing.T) {
	s := newSite(t, &config.Config{})
	admin := s.setup()
	dns := stubDNS{make(chan string, 200)}
	old := dnsResolver
	dnsResolver = dns
	defer func() { dnsResolver = old }()
	if code, _ := s.json("POST", "/api/mailbox/domain-check", `{}`, admin); code != 400 {
		t.Fatalf("没有邮箱时返回 %d", code)
	}
	s.box(1, "me@send.test", 25, false)
	s.page("/mailbox", admin)
	if code, _ := s.json("POST", "/api/mailbox/domain-check", `{"selector":"a b.evil"}`, admin); code != 400 {
		t.Fatalf("selector 不对时返回 %d", code)
	}
	if n := len(dns.asked); n != 0 {
		t.Fatalf("没点按钮就查了 %d 次", n)
	}
	code, d := s.json("POST", "/api/mailbox/domain-check", `{}`, admin)
	items, _ := d["items"].([]any)
	if code != 200 || d["domain"] != "send.test" || len(items) != 3 {
		t.Fatalf("%d %v", code, d)
	}
	for i, want := range []string{"ok", "missing", "unknown"} {
		if got := items[i].(map[string]any)["state"]; got != want {
			t.Errorf("第 %d 项是 %v，应为 %s", i+1, got, want)
		}
	}
}

// 新建页的估算和服务端算的一样。
func TestWizardLimitPlanMatchesServer(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("没有 node")
	}
	chdirToModuleRoot(t)
	page, err := os.ReadFile("web/templates/new_campaign.html")
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(string(page), "\r\n", "\n")
	a, b := strings.Index(src, "function limitPlan("), strings.Index(src, "function fillSummary()")
	if a < 0 || b < a {
		t.Fatal("页面里找不到估算")
	}
	for _, q := range []services.SendQuota{{Limit: 100, Today: 100, Used: 40}, {Limit: 60, Today: 15, Used: 15, WarmupDay: 2}, {Limit: 60, Today: 10, WarmupDay: 1}} {
		js := fmt.Sprintf(`const QUOTA={left:%d,today:%d,limit:%d,day:%d,start:%d,step:%d};%s;console.log([1,59,60,61,400].map(n=>{const m=limitPlan(n).match(/大约要 (\d+) 天/);return m?m[1]:1}).join())`,
			q.Left(), q.Today, q.Limit, q.WarmupDay, services.WarmupStart, services.WarmupStep, src[a:b])
		out, err := exec.Command(node, "-e", js).CombinedOutput()
		if err != nil {
			t.Fatalf("%v %s", err, out)
		}
		var want []string
		for _, n := range []int{1, 59, 60, 61, 400} {
			want = append(want, strconv.Itoa(q.Days(n)))
		}
		if got := strings.TrimSpace(string(out)); got != strings.Join(want, ",") {
			t.Errorf("%+v：页面算 %s，服务端算 %s", q, got, strings.Join(want, ","))
		}
	}
}
