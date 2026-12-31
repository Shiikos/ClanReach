package handlers

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"clanreach/internal/models"
	"clanreach/internal/services"
)

func plainMail(body string) string {
	return "Content-Type: text/plain; charset=utf-8\r\n\r\n" + body
}

func form(kv ...string) string {
	v := url.Values{}
	for i := 0; i < len(kv); i += 2 {
		v.Add(kv[i], kv[i+1])
	}
	return v.Encode()
}

// 换邮箱回信：页面标明、一键加联系人、回复发到实际来信的邮箱；退订时两个邮箱都退。
func TestOtherAddressReplyPage(t *testing.T) {
	s, admin, st, mails := mailSite(t)
	aid, _ := st.CreateAccount(&models.Account{DisplayName: "Amy Shop"})
	_, _, _ = st.UpsertContactFields("buyer@store.test", aid, "", "")
	cid, _ := st.CreateCampaign("一轮", "Hi", "<p>hello</p>", false, "manual")
	_ = st.AddRecipient(cid, "buyer@store.test", "Amy", "tok-a")
	list, _ := st.ListRecipients(cid)
	_ = st.MarkRecipientSent(list[0].ID)
	_ = st.RecordSentMail(list[0].ID, services.SentFirst, "<first@shop.test>", "buyer@store.test", nil)
	if n := receive(t, st, services.IncomingMail{From: "amy@gmail.com", FromName: `Amy <script>alert(1)</script>`, InReplyTo: "<first@shop.test>", Subject: "Re: Hi"}, plainMail("Send prices please")); n != 1 {
		t.Fatal(n)
	}
	got, _ := st.ListInboundReplies(5)
	path := fmt.Sprintf("/replies/%d", got[0].ID)
	b := s.do("GET", path, "", with(admin)).Body.String()
	for _, want := range []string{"用另一个邮箱回的", "你的信发给 buyer@store.test", "加为这家店的联系人", "Amy Shop"} {
		if !strings.Contains(b, want) {
			t.Fatalf("页面缺少 %q", want)
		}
	}
	if strings.Contains(b, "<script>alert(1)") {
		t.Fatal("发件人名字没转义")
	}
	post := func(path, body string) string {
		w := s.do("POST", path, body, with(admin))
		if w.Code != http.StatusSeeOther {
			t.Fatalf("%s：%d %s", path, w.Code, w.Body)
		}
		return w.Header().Get("Location")
	}
	for range 2 { // 点两次也只加一个
		if to := post(path+"/add-contact", ""); !strings.HasSuffix(to, "added=1") {
			t.Fatal(to)
		}
	}
	if ct, err := st.GetContactByEmail("amy@gmail.com"); err != nil || ct.AccountID != aid {
		t.Fatalf("%+v %v", ct, err)
	}
	if b := s.do("GET", path, "", with(admin)).Body.String(); strings.Contains(b, "加为这家店的联系人</button>") {
		t.Fatal("加过了还显示按钮")
	}
	if to := post(path+"/send", form("body", "Here you go")); !strings.HasSuffix(to, "sent=1") {
		t.Fatal(to)
	}
	if m := waitMail(t, mails); !strings.Contains(m, "To: amy@gmail.com") && !strings.Contains(m, "To: <amy@gmail.com>") {
		t.Fatalf("没发给实际来信的邮箱：%.400s", m)
	}
	post(path+"/category", form("category", "unsubscribe"))
	for _, e := range []string{"amy@gmail.com", "buyer@store.test"} {
		if dnc, err := st.IsDoNotContact(e); err != nil || !dnc {
			t.Fatalf("%s 没退订 %v", e, err)
		}
	}
}

// 已经在别家店里的邮箱不能一键抢过来。
func TestAddReplierConflict(t *testing.T) {
	s, admin, st, _ := mailSite(t)
	a, _ := st.CreateAccount(&models.Account{DisplayName: "A"})
	b, _ := st.CreateAccount(&models.Account{DisplayName: "B"})
	_, _, _ = st.UpsertContactFields("buyer@store.test", a, "", "")
	_, _, _ = st.UpsertContactFields("amy@gmail.com", b, "", "")
	cid, _ := st.CreateCampaign("一轮", "Hi", "<p>hello</p>", false, "manual")
	_ = st.AddRecipient(cid, "buyer@store.test", "", "tok-a")
	list, _ := st.ListRecipients(cid)
	_ = st.MarkRecipientSent(list[0].ID)
	_ = st.RecordSentMail(list[0].ID, services.SentFirst, "<first@shop.test>", "buyer@store.test", nil)
	receive(t, st, services.IncomingMail{From: "amy@gmail.com", InReplyTo: "<first@shop.test>"}, plainMail("Send prices please"))
	got, _ := st.ListInboundReplies(5)
	w := s.do("POST", fmt.Sprintf("/replies/%d/add-contact", got[0].ID), "", with(admin))
	if !strings.Contains(w.Header().Get("Location"), "error=") {
		t.Fatal(w.Code, w.Header())
	}
	if ct, _ := st.GetContactByEmail("amy@gmail.com"); ct.AccountID != b {
		t.Fatal("联系人被挪走了")
	}
}

// 「可能是客户回信」：确认后和普通回信一样停跟进，否认后什么都不变。
func TestPossibleReplyFlow(t *testing.T) {
	s, admin, st, _ := mailSite(t)
	cid, _ := st.CreateCampaign("一轮", "Hi", "<p>hello</p>", false, "manual")
	_ = st.AddRecipient(cid, "buyer@store.test", "", "tok-a")
	list, _ := st.ListRecipients(cid)
	_ = st.MarkRecipientSent(list[0].ID)
	status := func() string { r, _ := st.GetRecipientByID(list[0].ID); return r.Status }
	send := func(from, body string) int64 {
		if n := receive(t, st, services.IncomingMail{From: from, Subject: "Question", MessageID: "<" + from + ">"}, plainMail(body)); n != 0 {
			t.Fatal("没确认就当成了回信")
		}
		p, err := st.ListPossibleReplies()
		if err != nil || len(p) != 1 {
			t.Fatalf("%+v %v", p, err)
		}
		return p[0].ID
	}
	do := func(id int64, what string) string {
		w := s.do("POST", fmt.Sprintf("/possible-replies/%d/%s", id, what), "", with(admin))
		if w.Code != http.StatusSeeOther {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return w.Header().Get("Location")
	}

	id := send("desk@store.test", "Private <img src=x onerror=alert(1)>")
	b := s.do("GET", "/replies?f=maybe", "", with(admin)).Body.String()
	if !strings.Contains(b, "是客户回信</button>") || !strings.Contains(b, "&lt;img src=x") || strings.Contains(b, "<img src=x") {
		t.Fatal("确认页不对，或没转义")
	}
	if b := s.do("GET", "/replies", "", with(admin)).Body.String(); !strings.Contains(b, "有 1 封信可能是客户回信") {
		t.Fatal("回信页没提醒")
	}
	do(id, "dismiss")
	if n, _ := st.ListInboundReplies(5); len(n) != 0 || status() != "sent" {
		t.Fatal("否认后不该有变化")
	}

	id = send("sales@store.test", "Please send prices")
	to := do(id, "confirm")
	if do(id, "confirm") != to {
		t.Fatal("点两次应去同一封")
	}
	got, _ := st.ListInboundReplies(5)
	if len(got) != 1 || got[0].AsEmail != "buyer@store.test" || got[0].Body != "Please send prices" || status() != "replied" {
		t.Fatalf("%+v %s", got, status())
	}
	if w := s.do("GET", to, "", with(admin)); w.Code != 200 || !strings.Contains(w.Body.String(), "用另一个邮箱回的") {
		t.Fatal(w.Code)
	}
	if w := s.do("POST", "/possible-replies/1/confirm", "", nil); w.Code == http.StatusSeeOther && !strings.Contains(w.Header().Get("Location"), "login") {
		t.Fatal("没登录也能确认")
	}
}
