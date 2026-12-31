package store

import (
	"database/sql"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"clanreach/internal/attach"
	"clanreach/internal/services"
)

func attStore(t *testing.T) (*Store, string) {
	t.Helper()
	s := newTestStore(t)
	dir := filepath.Join(t.TempDir(), "attachments")
	s.UseAttachments(attach.New(dir))
	return mailUser(t, s), dir
}

func upload(t *testing.T, s *Store, name, data string) int64 {
	t.Helper()
	a, err := s.SaveAttachment(name, strings.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return a.ID
}

func fileCount(dir string) int { l, _ := os.ReadDir(dir); return len(l) }

func clean(t *testing.T, s *Store, now time.Time) int {
	t.Helper()
	n, err := s.CleanAttachments(now)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// 两轮共用一个附件：删掉一轮不影响另一轮，都删了才删文件；没用上的留 7 天。
func TestAttachmentCleanup(t *testing.T) {
	s, dir := attStore(t)
	a, b := newRound(t, s, "甲"), newRound(t, s, "乙")
	shared, loose := upload(t, s, "目录.pdf", "%PDF"), upload(t, s, "草稿.pdf", "%PDF")
	stranger := filepath.Join(dir, "我自己放的.txt")
	if err := os.WriteFile(stranger, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []int64{a, b} {
		if err := s.SetCampaignAttachments(c, []int64{shared}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DeleteCampaign(a); err != nil {
		t.Fatal(err)
	}
	if n := clean(t, s, time.Now()); n != 0 {
		t.Fatalf("还在用的被删了 %d 个", n)
	}
	if got, err := s.CampaignAttachments(b); err != nil || len(got) != 1 || string(got[0].Data) != "%PDF" || got[0].Name != "目录.pdf" {
		t.Fatalf("%v %v", got, err)
	}
	if err := s.DeleteCampaign(b); err != nil {
		t.Fatal(err)
	}
	if n := clean(t, s, time.Now()); n != 1 || fileCount(dir) != 2 {
		t.Fatalf("删了 %d 个，剩 %d 个文件", n, fileCount(dir))
	}
	if n := clean(t, s, time.Now().AddDate(0, 0, 8)); n != 1 {
		t.Fatalf("放了 8 天没用的应删掉：%d", n)
	}
	if _, err := s.LoadAttachments([]int64{loose}); !IsAttachmentInput(err) {
		t.Fatal(err)
	}
	if _, err := os.Stat(stranger); err != nil {
		t.Fatal("不认识的文件不能碰")
	}
}

// 删文件前先标记；标记以后断电，下次接着删，这期间谁也连不上它。
func TestAttachmentDeletionResumes(t *testing.T) {
	s, dir := attStore(t)
	id := upload(t, s, "a.pdf", "x")
	if _, err := s.db.Exec(`UPDATE attachments SET state = 'deleting' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCampaignAttachments(newRound(t, s, "甲"), []int64{id}); !IsAttachmentInput(err) {
		t.Fatal(err)
	}
	if n := clean(t, s, time.Now()); n != 1 || fileCount(dir) != 0 {
		t.Fatal(n, fileCount(dir))
	}
}

func TestAttachmentLimitsAndErrors(t *testing.T) {
	s, dir := attStore(t)
	oldFile, oldTotal := attach.MaxFile, attach.MaxTotal
	attach.MaxFile, attach.MaxTotal = 10, 15
	defer func() { attach.MaxFile, attach.MaxTotal = oldFile, oldTotal }()
	for name, data := range map[string]string{"a.exe": "x", "photo.jpg": "MZ\x90", "empty.pdf": "", "big.pdf": strings.Repeat("x", 11)} {
		if _, err := s.SaveAttachment(name, strings.NewReader(data)); !IsAttachmentInput(err) {
			t.Errorf("%s：%v", name, err)
		}
	}
	if n := fileCount(dir); n != 0 {
		t.Fatalf("被拒的文件留下了 %d 个", n)
	}
	a, b := upload(t, s, "a.pdf", "1234567890"), upload(t, s, "b.pdf", "123456")
	cid := newRound(t, s, "甲")
	if err := s.SetCampaignAttachments(cid, []int64{a, b}); !IsAttachmentInput(err) {
		t.Fatalf("合计超了应报错：%v", err)
	}
	if list, _ := s.ListCampaignAttachments(cid); len(list) != 0 {
		t.Fatal("报错后不该连上一部分")
	}
	if err := s.SetCampaignAttachments(cid, []int64{b, b}); err != nil {
		t.Fatal(err)
	}
	// 别人传的、还没用上的不能拿来用；已经在轮次里的可以（复制成新一轮）。
	other := s.As(2)
	if _, err := other.CheckAttachments([]int64{a}); !IsAttachmentInput(err) {
		t.Fatal(err)
	}
	if _, err := other.CheckAttachments([]int64{b}); err != nil {
		t.Fatal(err)
	}
	// 正在发送时不能改。
	if _, err := s.db.Exec(`UPDATE campaigns SET status = 'sending' WHERE id = ?`, cid); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCampaignAttachments(cid, nil); !IsAttachmentInput(err) {
		t.Fatal(err)
	}
}

// 文件丢了或被改了，发信时要报错；重启（重新建 Store）后附件还在。
func TestCampaignAttachmentMissing(t *testing.T) {
	s, dir := attStore(t)
	cid := newRound(t, s, "甲")
	if err := s.SetCampaignAttachments(cid, []int64{upload(t, s, "目录.pdf", "%PDF")}); err != nil {
		t.Fatal(err)
	}
	again := New(s.db)
	again.UseAttachments(attach.New(dir))
	if got, err := again.CampaignAttachments(cid); err != nil || len(got) != 1 {
		t.Fatal(got, err)
	}
	list, _ := os.ReadDir(dir)
	path := filepath.Join(dir, list[0].Name())
	var ae *services.AttachmentError
	_ = os.WriteFile(path, []byte("other"), 0o600)
	if _, err := again.CampaignAttachments(cid); !errors.As(err, &ae) || ae.Name != "目录.pdf" {
		t.Fatal(err)
	}
	_ = os.Remove(path)
	if _, err := again.CampaignAttachments(cid); !errors.As(err, &ae) {
		t.Fatal(err)
	}
}

func mailWithFile(from, inReplyTo, body, name, data string) boxMail {
	m := textMail(from, inReplyTo, body)
	m.raw = "Content-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain\r\n\r\n" + body + "\r\n--b\r\nContent-Type: application/pdf\r\nContent-Disposition: attachment; filename=\"" + name +
		"\"\r\nContent-Transfer-Encoding: base64\r\n\r\n" + base64.StdEncoding.EncodeToString([]byte(data)) + "\r\n--b--\r\n"
	return m
}

// 回信的附件：能下载，只有邮箱主人能下；删了轮次还在；否认的来信连附件一起删。
func TestInboundAttachments(t *testing.T) {
	s, dir := attStore(t)
	cid := newRound(t, s, "甲")
	sentRow(t, s, cid, "buyer@store.test")
	box := &rawBox{mails: []boxMail{mailWithFile("buyer@store.test", "<buyer@us.test>", "Order attached", "order.pdf", "%PDF-1"), mailWithFile("desk@store.test", "", "Hello team", "x.pdf", "%PDF-2")}}
	if n := pollBox(t, s, box); n != 1 {
		t.Fatal(n)
	}
	replies, _ := s.ListInboundReplies(5)
	files, err := s.InboundAttachments(replies[0].SourceID)
	if err != nil || len(files) != 1 || files[0].Name != "order.pdf" || files[0].Size != 6 || files[0].Note != "" {
		t.Fatalf("%+v %v", files, err)
	}
	read := func(st *Store, id int64) (string, error) {
		_, f, err := st.OpenAttachment(id)
		if err != nil {
			return "", err
		}
		defer f.Close()
		b, err := io.ReadAll(f)
		return string(b), err
	}
	if b, err := read(s, files[0].ID); err != nil || b != "%PDF-1" {
		t.Fatal(b, err)
	}
	if _, err := read(s.As(2), files[0].ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("别人也能下：%v", err)
	}
	p, _ := s.ListPossibleReplies()
	if len(p) != 1 {
		t.Fatal(p)
	}
	if err := s.FinishPossibleReply(p[0].ID, false); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteCampaign(cid); err != nil {
		t.Fatal(err)
	}
	if n := clean(t, s, time.Now().AddDate(0, 0, 30)); n != 1 || fileCount(dir) != 1 {
		t.Fatalf("删了 %d 个，剩 %d 个", n, fileCount(dir))
	}
	if b, err := read(s, files[0].ID); err != nil || b != "%PDF-1" {
		t.Fatal("回信还在，附件不能删", err)
	}
}

// 附件写不进磁盘：回信照收，列出名字并写明没存下来。
func TestInboundAttachmentDiskFailure(t *testing.T) {
	s, _ := attStore(t)
	blocked := filepath.Join(t.TempDir(), "file")
	_ = os.WriteFile(blocked, nil, 0o600)
	s.UseAttachments(attach.New(blocked))
	sentRow(t, s, newRound(t, s, "甲"), "buyer@store.test")
	if n := pollBox(t, s, &rawBox{mails: []boxMail{mailWithFile("buyer@store.test", "<buyer@us.test>", "Order attached", "order.pdf", "%PDF-1")}}); n != 1 {
		t.Fatal(n)
	}
	replies, _ := s.ListInboundReplies(5)
	files, err := s.InboundAttachments(replies[0].SourceID)
	if err != nil || len(files) != 1 || files[0].ID != 0 || !strings.Contains(files[0].Note, "没能存下来") {
		t.Fatalf("%+v %v", files, err)
	}
}
