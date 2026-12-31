package handlers

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"clanreach/config"
	"clanreach/internal/auth"
	"clanreach/internal/models"
	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

// asAdmin 给不走登录的测试加一个管理员，并让后面的请求都算他发的。
func asAdmin(t *testing.T, h *Handler, st *store.Store, r *gin.Engine) *auth.User {
	t.Helper()
	svc, err := auth.New(st.DB())
	if err != nil {
		t.Fatal(err)
	}
	h.UseAuth(svc)
	u, err := svc.CreateFirstAdmin(t.Context(), "Alex", "alex@example.com", "correct horse 1", auth.Client{})
	if err != nil {
		t.Fatal(err)
	}
	r.Use(func(c *gin.Context) { c.Set(sessionCtxKey, &auth.Session{User: u, VerifiedAt: time.Now()}) })
	return u
}

func (s *site) json(method, path, body string, ck *http.Cookie) (int, map[string]any) {
	s.t.Helper()
	w := s.do(method, path, body, with(ck))
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

// join 邀请一个人并注册，返回他的 Cookie 和 ID。
func (s *site) join(admin *http.Cookie, name, email, role string) (*http.Cookie, int64) {
	s.t.Helper()
	code, d := s.json("POST", "/api/users/invite", `{"name":"`+name+`","email":"`+email+`","role":"`+role+`"}`, admin)
	if code != 200 {
		s.t.Fatalf("邀请失败 %d %v", code, d)
	}
	u, _ := url.Parse(d["url"].(string))
	form := url.Values{"t": {u.Query().Get("t")}, "name": {name}, "password": {"member pass 1"}, "again": {"member pass 1"}}.Encode()
	if w := s.do("GET", u.RequestURI(), "", nil); w.Code != 200 || !strings.Contains(w.Body.String(), email) || w.Header().Get("Referrer-Policy") != "no-referrer" {
		s.t.Fatalf("邀请页 %d", w.Code)
	}
	w := s.do("POST", "/invite", form, nil)
	if w.Code != http.StatusSeeOther {
		s.t.Fatalf("接受邀请 %d %s", w.Code, w.Body)
	}
	if again := s.do("POST", "/invite", form, nil); again.Code != http.StatusNotFound {
		s.t.Fatalf("邀请能用第二次：%d", again.Code)
	}
	var id int64
	if err := s.conn.QueryRow(`SELECT id FROM users WHERE email = ?`, email).Scan(&id); err != nil {
		s.t.Fatal(err)
	}
	return w.Result().Cookies()[0], id
}

func TestManageUsers(t *testing.T) {
	s := newSite(t, &config.Config{})
	admin := s.setup()
	emma, id := s.join(admin, "Emma", "emma@example.com", "member")
	uid := "/api/users/" + strconv.FormatInt(id, 10)

	for _, p := range []string{"/users", "/users/audit", "/settings"} {
		if w := s.do("GET", p, "", with(emma)); w.Code != http.StatusForbidden {
			t.Errorf("成员打开 %s 返回 %d", p, w.Code)
		}
		if w := s.do("GET", p, "", with(admin)); w.Code != 200 {
			t.Errorf("管理员打开 %s 返回 %d %s", p, w.Code, w.Body)
		}
	}
	for _, p := range []string{"/", "/mailbox", "/customers", "/campaigns/new", "/account"} {
		if w := s.do("GET", p, "", with(emma)); w.Code != 200 {
			t.Errorf("成员打开 %s 返回 %d", p, w.Code)
		}
	}
	if code, _ := s.json("POST", "/api/users/1/active", `{"active":false}`, emma); code != http.StatusForbidden {
		t.Fatalf("成员能停用管理员：%d", code)
	}
	// 防呆：不能停用自己，不能降级最后一个管理员。
	for path, body := range map[string]string{"/api/users/1/active": `{"active":false}`, "/api/users/1/role": `{"role":"member"}`} {
		if code, _ := s.json("POST", path, body, admin); code != http.StatusBadRequest {
			t.Errorf("%s 返回 %d", path, code)
		}
	}
	// 强制下线和停用，下一次请求就生效。
	if code, _ := s.json("POST", uid+"/logout", `{}`, admin); code != 200 {
		t.Fatal(code)
	}
	if w := s.do("GET", "/customers", "", with(emma)); w.Code == 200 {
		t.Fatal("强制下线后还能用")
	}
	login := func(pw string) (int, *http.Cookie) {
		w := s.do("POST", "/login", `{"email":"emma@example.com","password":"`+pw+`"}`, nil)
		if cs := w.Result().Cookies(); len(cs) > 0 {
			return w.Code, cs[0]
		}
		return w.Code, nil
	}
	code, emma2 := login("member pass 1")
	if code != 200 {
		t.Fatal(code)
	}
	s.json("POST", uid+"/active", `{"active":false}`, admin)
	if w := s.do("GET", "/customers", "", with(emma2)); w.Code == 200 {
		t.Fatal("停用后还能用")
	}
	if code, _ := login("member pass 1"); code != http.StatusUnauthorized {
		t.Fatalf("停用的人还能登录：%d", code)
	}
	s.json("POST", uid+"/active", `{"active":true}`, admin)
	// 重置密码：旧密码失效。
	_, d := s.json("POST", uid+"/reset", `{}`, admin)
	u, _ := url.Parse(d["url"].(string))
	if w := s.do("POST", "/reset", url.Values{"t": {u.Query().Get("t")}, "password": {"brand new pw 2"}, "again": {"brand new pw 2"}}.Encode(), nil); w.Code != http.StatusSeeOther {
		t.Fatalf("重置密码 %d", w.Code)
	}
	if code, _ := login("member pass 1"); code != http.StatusUnauthorized {
		t.Fatalf("旧密码还能用：%d", code)
	}
	if code, _ := login("brand new pw 2"); code != 200 {
		t.Fatalf("新密码不能用：%d", code)
	}
	// 角色改了马上生效。
	s.json("POST", uid+"/role", `{"role":"admin"}`, admin)
	_, emma3 := login("brand new pw 2")
	if w := s.do("GET", "/users", "", with(emma3)); w.Code != 200 {
		t.Fatalf("升为管理员后打不开用户管理：%d", w.Code)
	}
	var leaked int
	_ = s.conn.QueryRow(`SELECT COUNT(*) FROM auth_audit_logs WHERE detail LIKE '%member pass%' OR detail LIKE '%brand new%' OR detail LIKE '%' || ? || '%'`, u.Query().Get("t")).Scan(&leaked)
	if leaked != 0 {
		t.Fatal("安全记录里有密码或令牌")
	}
}

func TestSensitiveActionsNeedFreshLogin(t *testing.T) {
	s := newSite(t, &config.Config{})
	admin := s.setup()
	if _, err := s.conn.Exec(`UPDATE sessions SET verified_at = verified_at - 3600`); err != nil {
		t.Fatal(err)
	}
	invite := `{"name":"Noah","email":"noah@example.com","role":"member"}`
	code, d := s.json("POST", "/api/users/invite", invite, admin)
	if code != http.StatusForbidden || d["verify"] != true {
		t.Fatalf("%d %v", code, d)
	}
	if code, _ := s.json("POST", "/api/account/verify", `{"password":"wrong"}`, admin); code != http.StatusBadRequest {
		t.Fatal(code)
	}
	if code, _ := s.json("POST", "/api/account/verify", `{"password":"correct horse 1"}`, admin); code != 200 {
		t.Fatal(code)
	}
	if code, d := s.json("POST", "/api/users/invite", invite, admin); code != 200 {
		t.Fatalf("%d %v", code, d)
	}
}

// 两个人各用各的邮箱：各发各的，回信正文只有本人看得到。
func TestEachUserHasOwnMailbox(t *testing.T) {
	s := newSite(t, &config.Config{BaseURL: "https://crm.example.com"})
	admin := s.setup()
	emma, id := s.join(admin, "Emma", "emma@example.com", "member")

	if code, d := s.json("POST", "/api/mailbox", `{"from":"alex@shop.test","smtp_pass":"alex-secret","smtp_host":"smtp.shop.test","imap_host":"imap.shop.test","skip_test":true}`, admin); code != 200 {
		t.Fatalf("%d %v", code, d)
	}
	if code, d := s.json("POST", "/api/users/"+strconv.FormatInt(id, 10)+"/mailbox", `{"from":"emma@shop.test","smtp_pass":"emma-secret","smtp_host":"smtp.shop.test","skip_test":true}`, admin); code != 200 {
		t.Fatalf("%d %v", code, d)
	}
	// 分配的邮箱本人不能改，也看不到密码。
	if code, _ := s.json("POST", "/api/mailbox", `{"from":"x@shop.test","smtp_pass":"p","smtp_host":"evil.test","skip_test":true}`, emma); code != http.StatusForbidden {
		t.Fatalf("成员改了分配的邮箱：%d", code)
	}
	for ck, secret := range map[*http.Cookie]string{emma: "emma-secret", admin: "alex-secret"} {
		for _, p := range []string{"/mailbox", "/users"} {
			if w := s.do("GET", p, "", with(ck)); strings.Contains(w.Body.String(), secret) {
				t.Errorf("%s 露出了密码", p)
			}
		}
	}
	// 换了服务器却没重填密码：不能把旧密码发给新服务器。
	if code, _ := s.json("POST", "/api/mailbox", `{"from":"alex@shop.test","smtp_host":"other.test","skip_test":true}`, admin); code != http.StatusBadRequest {
		t.Fatalf("换服务器时沿用了旧密码：%d", code)
	}

	st := s.h.store
	cid, err := st.As(id).CreateCampaign("Emma 的一轮", "Hi", "<p>x</p>", false, "manual")
	if err != nil {
		t.Fatal(err)
	}
	_ = st.AddRecipient(cid, "buyer@store.test", "Amy", "tok-e")
	o, err := s.h.SendOptions(cid)
	if err != nil || o.Mailer.From != "emma@shop.test" || o.Mailer.Password != "emma-secret" {
		t.Fatalf("没用负责人的邮箱：%+v %v", o.Mailer, err)
	}
	// 群发要有寄件地址。
	_ = st.AddRecipient(cid, "two@store.test", "Bo", "tok-f")
	if _, err := s.h.SendOptions(cid); err != errNeedAddress {
		t.Fatalf("没有寄件地址也能群发：%v", err)
	}
	_ = st.SetSetting(store.KeyPostalAddress, "1 Main St")
	if _, err := s.h.SendOptions(cid); err != nil {
		t.Fatal(err)
	}
	foot := s.h.mailFooter(models.Recipient{CampaignID: cid, TrackingToken: "tok-e"})
	if !strings.Contains(foot, "https://crm.example.com/u/tok-e") || !strings.Contains(foot, "1 Main St") {
		t.Fatalf("群发的信缺退订或地址：%s", foot)
	}

	// Emma 收到回信，管理员只看得到「Emma 收到了回信」。
	list, _ := st.ListRecipients(cid)
	if _, err := st.As(id).SaveInboundReply(models.InboundReply{SourceID: 7, RecipientID: list[0].ID, CampaignID: cid, ContactEmail: "buyer@store.test", Subject: "Re: Hi", Body: "secret offer", ReceivedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if w := s.do("GET", "/replies/1", "", with(emma)); !strings.Contains(w.Body.String(), "secret offer") {
		t.Fatal("本人看不到回信")
	}
	for _, p := range []string{"/", "/replies", "/replies/1", "/customers", "/campaigns/" + strconv.FormatInt(cid, 10)} {
		if w := s.do("GET", p, "", with(admin)); strings.Contains(w.Body.String(), "secret offer") {
			t.Errorf("管理员在 %s 看到了别人的回信", p)
		}
	}
	for _, x := range [][2]string{{"/replies/1/send", "body=hi&subject=x"}, {"/api/replies/1/draft", "{}"}, {"/replies/1/category", "category=pricing"}} {
		if w := s.do("POST", x[0], x[1], with(admin)); w.Code < 400 {
			t.Errorf("管理员能操作别人的回信 %s：%d %s", x[0], w.Code, w.Body)
		}
	}

	// 停用后不发，转给别人后从新负责人的邮箱发。
	s.json("POST", "/api/users/"+strconv.FormatInt(id, 10)+"/active", `{"active":false}`, admin)
	if _, err := s.h.SendOptions(cid); err != store.ErrOwnerDisabled {
		t.Fatalf("停用后还能发：%v", err)
	}
	s.json("POST", "/api/users/"+strconv.FormatInt(id, 10)+"/transfer", `{"to":1}`, admin)
	if o, err := s.h.SendOptions(cid); err != nil || o.Mailer.From != "alex@shop.test" {
		t.Fatalf("转交后没换邮箱：%v", err)
	}
	if boxes, _ := s.h.PollMailboxes(); len(boxes) != 1 || boxes[0].UserID != 1 {
		t.Fatalf("应只读启用中、能收信的邮箱：%+v", boxes)
	}
}

// 以前全系统共用的邮箱，升级后归第一个管理员。
func TestOldMailboxGoesToFirstAdmin(t *testing.T) {
	s := newSite(t, &config.Config{})
	st := s.h.store
	for k, v := range map[string]string{store.KeySMTPHost: "smtp.old.test", store.KeySMTPFrom: "me@old.test", store.KeySMTPUser: "me@old.test", store.KeySMTPPass: "old-pw", store.KeyIMAPHost: "imap.old.test",
		store.KeyIMAPUser: "me@old.test", store.KeySenderName: "Al", store.KeyEmailSignature: "Bye", "imap_poll_state": "9:120"} {
		if err := st.SetSetting(k, v); err != nil {
			t.Fatal(err)
		}
	}
	s.setup()
	rs, err := st.As(1).ResolveSettings(&config.Config{})
	if err != nil || rs.SMTPFrom != "me@old.test" || rs.SMTPPass != "old-pw" || rs.IMAPPass != "old-pw" || rs.SenderName != "Al" || rs.EmailSignature != "Bye" {
		t.Fatalf("%+v %v", rs, err)
	}
	if v, uid, _ := st.As(1).GetIMAPPollState(); v != 9 || uid != 120 {
		t.Fatalf("收信进度没带过来：%d %d", v, uid)
	}
	if v, _ := st.GetSetting(store.KeySMTPPass); v != "" {
		t.Fatal("旧密码还留在设置里")
	}
}

// 假的发信服务器：不联网，把收到的信交给测试。
func fakeSMTP(t *testing.T) (port int, mails chan string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	mails = make(chan string, 10)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				buf := make([]byte, 64<<10)
				say := func(x string) { _, _ = io.WriteString(c, x+"\r\n") }
				say("220 fake")
				for {
					n, err := c.Read(buf)
					if err != nil {
						return
					}
					line := strings.ToUpper(string(buf[:n]))
					switch {
					case strings.HasPrefix(line, "EHLO"):
						say("250-fake\r\n250 AUTH PLAIN LOGIN")
					case strings.HasPrefix(line, "AUTH"):
						say("235 ok")
					case strings.HasPrefix(line, "DATA"):
						say("354 go")
						var msg strings.Builder
						for !strings.HasSuffix(msg.String(), "\r\n.\r\n") {
							n, err := c.Read(buf)
							if err != nil {
								return
							}
							msg.Write(buf[:n])
						}
						mails <- msg.String()
						say("250 ok")
					case strings.HasPrefix(line, "QUIT"):
						say("221 bye")
						return
					default:
						say("250 ok")
					}
				}
			}()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port, mails
}

// 真的走一遍发信流程：定时批次从负责人的邮箱发，带一键退订信头。
func TestBulkMailCarriesUnsubscribe(t *testing.T) {
	s := newSite(t, &config.Config{BaseURL: "https://crm.example.com"})
	admin := s.setup()
	port, mails := fakeSMTP(t)
	if code, d := s.json("POST", "/api/mailbox", `{"from":"alex@shop.test","smtp_pass":"pw","smtp_host":"127.0.0.1","smtp_port":`+strconv.Itoa(port)+`,"smtp_security":"none"}`, admin); code != 200 {
		t.Fatalf("测试并保存邮箱：%d %v", code, d)
	}
	st := s.h.store
	_ = st.SetSetting(store.KeyPostalAddress, "1 Main St")
	cid, _ := st.As(1).CreateCampaign("一轮", "Hi", "<p>hello</p>", false, "manual")
	_ = st.AddRecipient(cid, "a@store.test", "A", "tok-a")
	_ = st.AddRecipient(cid, "b@store.test", "B", "tok-b")
	o, err := s.h.SendOptions(cid)
	if err != nil {
		t.Fatal(err)
	}
	list, _ := st.ListRecipients(cid)
	services.SendCampaignBatch(st, o.Mailer, o.BaseURL, o.IntervalMs, cid, "Hi", "<p>hello</p>", list[:1])
	select {
	case m := <-mails:
		for _, want := range []string{"List-Unsubscribe: <https://crm.example.com/u/tok-", "List-Unsubscribe-Post: List-Unsubscribe=One-Click"} {
			if !strings.Contains(m, want) {
				t.Errorf("信里没有 %q", want)
			}
		}
	case <-time.After(10 * time.Second):
		t.Fatal("没收到信")
	}
	if w := s.do("POST", "/u/tok-a", "List-Unsubscribe=One-Click", nil); w.Code != 200 {
		t.Fatalf("一键退订 %d", w.Code)
	}
}
