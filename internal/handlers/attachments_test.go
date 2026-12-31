package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"clanreach/config"
	"clanreach/internal/attach"
	"clanreach/internal/models"
	"clanreach/internal/services"

	"github.com/jhillyerd/enmime"
)

// upload 走上传接口，返回状态码、编号和错误。
func (s *site) upload(name, data string, ck *http.Cookie) (int, int64, string) {
	s.t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	f, _ := w.CreateFormFile("file", name)
	_, _ = f.Write([]byte(data))
	w.Close()
	req := httptest.NewRequest("POST", "/api/attachments", &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	if ck != nil {
		req.AddCookie(ck)
	}
	rec := httptest.NewRecorder()
	s.r.ServeHTTP(rec, req)
	var d struct {
		ID    int64
		Error string
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &d)
	return rec.Code, d.ID, d.Error
}

func attachSite(t *testing.T) (*site, *http.Cookie, chan string, string) {
	t.Helper()
	s, admin, _, mails := mailSite(t)
	dir := filepath.Join(t.TempDir(), "attachments")
	setupAttachments(&config.Config{AttachmentsDir: dir}, s.h.store)
	return s, admin, mails, dir
}

// buyer 建一家有邮箱的店，返回店的编号。
func (s *site) buyer() string {
	s.t.Helper()
	aid, err := s.h.store.CreateAccount(&models.Account{DisplayName: "Shop"})
	if err != nil {
		s.t.Fatal(err)
	}
	if _, _, err := s.h.store.UpsertContactFields("buyer@store.test", aid, "", ""); err != nil {
		s.t.Fatal(err)
	}
	return fmt.Sprint(aid)
}

func mailFiles(t *testing.T, raw string) map[string]string {
	t.Helper()
	env, err := enmime.ReadEnvelope(strings.NewReader(strings.TrimSuffix(raw, ".\r\n")))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, a := range env.Attachments {
		out[a.FileName] = string(a.Content)
	}
	return out
}

func TestUploadAndDownloadAttachment(t *testing.T) {
	s, admin, _, dir := attachSite(t)
	code, id, msg := s.upload("价目表 2027.html", "<script>alert(1)</script>", admin)
	if code != 200 || id == 0 {
		t.Fatal(code, msg)
	}
	path := fmt.Sprintf("/attachments/%d", id)
	w := s.do("GET", path, "", with(admin))
	hd := w.Header()
	if w.Code != 200 || w.Body.String() != "<script>alert(1)</script>" || hd.Get("Content-Type") != "application/octet-stream" || hd.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.HasPrefix(hd.Get("Content-Disposition"), "attachment;") || !strings.Contains(hd.Get("Content-Disposition"), "filename*=UTF-8''"+url.PathEscape("价目表 2027.html")) {
		t.Fatalf("%d %v", w.Code, hd)
	}
	if w := s.do("GET", path, "", nil); w.Code == 200 {
		t.Fatal("没登录也能下载")
	}
	if code, _, _ := s.upload("a.pdf", "x", nil); code == 200 {
		t.Fatal("没登录也能上传")
	}
	other, _ := s.join(admin, "Bo", "bo@us.test", "member")
	if w := s.do("GET", path, "", with(other)); w.Code != 404 {
		t.Fatalf("别人没用上的附件：%d", w.Code)
	}
	for name, data := range map[string]string{"run.exe": "x", "a.pdf": "MZ\x90\x00", "b.pdf": "", "big.pdf": strings.Repeat("x", int(attach.MaxFile)+1), "huge.pdf": strings.Repeat("x", int(attach.MaxFile)+(2<<20))} {
		if code, _, msg := s.upload(name, data, admin); code < 400 || code >= 500 || msg == "" {
			t.Errorf("%s：%d %q", name, code, msg)
		}
	}
	list, _ := os.ReadDir(dir)
	if len(list) != 1 || strings.Contains(list[0].Name(), "html") {
		t.Fatalf("文件夹里是 %v", list)
	}
}

// 建轮次时带附件：先存草稿，复制、改、发送都对；自动跟进不带；删掉后文件清掉。
func TestCampaignWithAttachments(t *testing.T) {
	old := services.MinSendIntervalMs
	services.MinSendIntervalMs = 1
	defer func() { services.MinSendIntervalMs = old }()
	s, admin, mails, dir := attachSite(t)
	_, a, _ := s.upload("目录.pdf", "%PDF-a", admin)
	_, b, _ := s.upload("b.txt", "bbb", admin)
	base := []string{"name", "一轮", "subject", "Hi", "html_body", "<p>hello</p>", "account_ids", s.buyer(), "send_mode", "draft", "attachment", fmt.Sprint(a), "attachment", fmt.Sprint(b)}

	// 填错时附件还在。
	bad := append([]string{}, base...)
	bad[1] = ""
	if w := s.do("POST", "/campaigns", form(bad...), with(admin)); w.Code != 400 || !strings.Contains(w.Body.String(), "目录.pdf") {
		t.Fatalf("%d 附件没留住", w.Code)
	}
	w := s.do("POST", "/campaigns", form(base...), with(admin))
	if w.Code != 303 {
		t.Fatalf("%d %.300s", w.Code, w.Body)
	}
	page := w.Header().Get("Location")
	var cid int64
	fmt.Sscanf(page, "/campaigns/%d", &cid)
	if w := s.do("GET", "/campaigns/new?from="+fmt.Sprint(cid), "", with(admin)); !strings.Contains(w.Body.String(), "目录.pdf") {
		t.Fatal("复制成新一轮没带附件")
	}
	if w := s.do("GET", page+"/edit", "", with(admin)); !strings.Contains(w.Body.String(), "目录.pdf") || !strings.Contains(w.Body.String(), "b.txt") {
		t.Fatal("改这一轮里没有附件")
	}
	if w := s.do("POST", page, form("name", "一轮", "subject", "Hi", "html_body", "<p>hello</p>", "attachments_shown", "1", "attachment", fmt.Sprint(a)), with(admin)); w.Code != 303 {
		t.Fatalf("%d", w.Code)
	}
	if l, _ := os.ReadDir(dir); len(l) != 1 {
		t.Fatalf("去掉的附件没清：%d", len(l))
	}
	// 没有附件框的提交（比如老页面）不动附件。
	s.do("POST", page, form("name", "一轮", "subject", "Hi", "html_body", "<p>hello</p>"), with(admin))
	if l, _ := s.h.store.ListCampaignAttachments(cid); len(l) != 1 {
		t.Fatal("附件被清空了")
	}

	if err := s.h.store.SetCampaignSchedule(cid, time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	cs := services.NewCampaignScheduler(s.h.store, s.h.SendOptions)
	cs.Start()
	if got := mailFiles(t, waitMail(t, mails)); len(got) != 1 || got["目录.pdf"] != "%PDF-a" {
		t.Fatalf("定时发出的信附件不对：%v", got)
	}
	eventually(t, "没标成已发送", func() bool { l, _ := s.h.store.ListRecipients(cid); return l[0].Status == "sent" })

	if err := s.h.store.SaveCampaignFollowups(cid, true, []models.CampaignFollowup{{Step: 1, DelayDays: 1, Condition: "unreplied", Subject: "Re: Hi", HTMLBody: "<p>x</p>", Status: "active"}}); err != nil {
		t.Fatal(err)
	}
	_, _ = s.h.store.DB().Exec(`UPDATE recipients SET sent_at = datetime('now', '-3 days')`)
	o, _ := s.h.SendOptions(cid)
	sch := services.NewScheduler(s.h.store, o.Mailer, nil, o.BaseURL)
	sch.Resolve = s.h.SendOptions
	sch.Start()
	defer sch.Stop()
	if m := waitMail(t, mails); strings.Contains(m, "multipart/mixed") || len(mailFiles(t, m)) != 0 {
		t.Fatal("跟进信带了附件")
	}
	eventually(t, "删不掉", func() bool { return s.do("DELETE", page, "", with(admin)).Code == 200 })
	if l, _ := os.ReadDir(dir); len(l) != 0 {
		t.Fatalf("删了轮次还剩 %d 个文件", len(l))
	}
}

// 附件丢了：标成失败不发；重新添加后重试能发出去。
func TestMissingAttachmentThenRetry(t *testing.T) {
	old := services.MinSendIntervalMs
	services.MinSendIntervalMs = 1
	defer func() { services.MinSendIntervalMs = old }()
	s, admin, mails, dir := attachSite(t)
	_, a, _ := s.upload("目录.pdf", "%PDF-a", admin)
	w := s.do("POST", "/campaigns", form("name", "一轮", "subject", "Hi", "html_body", "<p>hello</p>", "account_ids", s.buyer(), "send_mode", "draft", "attachment", fmt.Sprint(a)), with(admin))
	page := w.Header().Get("Location")
	var cid int64
	fmt.Sscanf(page, "/campaigns/%d", &cid)
	l, _ := os.ReadDir(dir)
	_ = os.Remove(filepath.Join(dir, l[0].Name()))
	status := func() models.Recipient { l, _ := s.h.store.ListRecipients(cid); return l[0] }
	if w := s.do("POST", page+"/send", "", with(admin)); w.Code >= 400 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	eventually(t, "没标成失败", func() bool { return status().Status == "failed" })
	if b := s.do("GET", page+"?tab=people", "", with(admin)).Body.String(); !strings.Contains(b, "目录.pdf") || !strings.Contains(b, "这封没有发") {
		t.Fatal("页面没写原因")
	}
	if len(mails) != 0 {
		t.Fatal("少了附件还是发出去了")
	}
	_, b, _ := s.upload("目录.pdf", "%PDF-b", admin)
	eventually(t, "改不了附件", func() bool {
		return s.do("POST", page, form("name", "一轮", "subject", "Hi", "html_body", "<p>hello</p>", "attachments_shown", "1", "attachment", fmt.Sprint(b)), with(admin)).Code == 303
	})
	if w := s.do("POST", page+"/retry-failed", "", with(admin)); w.Code >= 400 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := s.do("POST", page+"/send", "", with(admin)); w.Code >= 400 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got := mailFiles(t, waitMail(t, mails)); got["目录.pdf"] != "%PDF-b" {
		t.Fatalf("%v", got)
	}
}

// 回复客户带几个附件；没发出去时写好的内容和附件都还在。
func TestReplyWithAttachments(t *testing.T) {
	s, admin, mails, _ := attachSite(t)
	st := s.h.store.As(1)
	cid, _ := st.CreateCampaign("一轮", "Hi", "<p>hello</p>", false, "manual")
	_ = st.AddRecipient(cid, "buyer@store.test", "Amy", "tok-a")
	list, _ := st.ListRecipients(cid)
	_ = st.MarkRecipientSent(list[0].ID)
	receive(t, st, services.IncomingMail{From: "buyer@store.test"}, "Content-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain\r\n\r\nPlease see\r\n--b\r\nContent-Disposition: attachment; filename=\"<b>order.pdf\"\r\n\r\n%PDF\r\n--b--\r\n")
	got, _ := st.ListInboundReplies(5)
	page := fmt.Sprintf("/replies/%d", got[0].ID)
	b := s.do("GET", page, "", with(admin)).Body.String()
	if !strings.Contains(b, "_b_order.pdf") || strings.Contains(b, "<b>order") {
		i := strings.Index(b, "Please see")
		t.Fatalf("来信的附件没列出来，或没清理：%.900s", b[max(i, 0):])
	}
	_, x, _ := s.upload("报价.pdf", "%PDF-x", admin)
	_, y, _ := s.upload("y.txt", "yyy", admin)
	body := form("body", "Here you <go>", "attachment", fmt.Sprint(x), "attachment", fmt.Sprint(y))

	mb, _ := st.GetMailbox(1)
	port := mb.SMTPPort
	setPort := func(p int) { _, _ = st.DB().Exec(`UPDATE mailboxes SET smtp_port = ?`, p) }
	setPort(1) // 连不上
	w := s.do("POST", page+"/send", body, with(admin))
	if h := w.Body.String(); w.Code != 400 || !strings.Contains(h, "发送失败") || !strings.Contains(h, "Here you &lt;go&gt;</textarea>") || !strings.Contains(h, "报价.pdf") || !strings.Contains(h, "y.txt") {
		t.Fatalf("%d 失败后内容没留住", w.Code)
	}
	setPort(port)
	if w := s.do("POST", page+"/send", body, with(admin)); w.Code != 303 {
		t.Fatalf("%d", w.Code)
	}
	if f := mailFiles(t, waitMail(t, mails)); f["报价.pdf"] != "%PDF-x" || f["y.txt"] != "yyy" {
		t.Fatalf("%v", f)
	}
	s.h.CleanAttachments()
	if b := s.do("GET", page, "", with(admin)).Body.String(); !strings.Contains(b, fmt.Sprintf(`href="/attachments/%d"`, x)) {
		t.Fatal("回复记录里没有附件")
	}
	if w := s.do("GET", fmt.Sprintf("/attachments/%d", x), "", with(admin)); w.Code != 200 {
		t.Fatal(w.Code)
	}
	other, _ := s.join(admin, "Bo", "bo@us.test", "member")
	if w := s.do("GET", fmt.Sprintf("/attachments/%d", x), "", with(other)); w.Code != 404 {
		t.Fatalf("别人回信的附件也能下：%d", w.Code)
	}
	// 附件编号不对时不发。
	if w := s.do("POST", page+"/send", form("body", "x", "attachment", "9999"), with(admin)); w.Code != 400 || len(mails) != 0 {
		t.Fatal(w.Code)
	}
}

// 客户详情里单独写信、写信页的测试信也带附件。
func TestSingleCustomerAndTestMailAttachments(t *testing.T) {
	old := services.MinSendIntervalMs
	services.MinSendIntervalMs = 1
	defer func() { services.MinSendIntervalMs = old }()
	s, admin, mails, _ := attachSite(t)
	aid := s.buyer()
	// 客户页的面板要能完整显示，里面有选附件的框。
	w := s.do("GET", "/customers/"+aid, "", with(admin))
	if b := w.Body.String(); w.Code != 200 || !strings.Contains(b, "js-att-input") || !strings.Contains(b[strings.Index(b, "js-att-input"):], "js-c-at") || strings.Contains(b, "is not a command") {
		t.Fatalf("%d 客户详情没显示完整", w.Code)
	}
	_, x, _ := s.upload("目录.pdf", "%PDF-x", admin)
	if code, d := s.json("POST", "/api/campaigns/test-send", fmt.Sprintf(`{"to":"me@us.test","subject":"Hi","html":"<p>x</p>","attachments":[%d]}`, x), admin); code != 200 {
		t.Fatal(code, d)
	}
	if f := mailFiles(t, waitMail(t, mails)); f["目录.pdf"] != "%PDF-x" {
		t.Fatal(f)
	}
	path := fmt.Sprintf("/api/customers/%s/send", aid)
	if code, _ := s.json("POST", path, `{"subject":"Hi","body":"x","mode":"now","attachments":[999]}`, admin); code != 400 {
		t.Fatal(code)
	}
	if code, d := s.json("POST", path, fmt.Sprintf(`{"subject":"Hi","body":"x","mode":"now","attachments":[%d]}`, x), admin); code != 200 {
		t.Fatal(code, d)
	}
	if f := mailFiles(t, waitMail(t, mails)); f["目录.pdf"] != "%PDF-x" {
		t.Fatal(f)
	}
}
