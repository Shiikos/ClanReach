package handlers

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clanreach/config"
	"clanreach/internal/services"
	"clanreach/internal/store"
)

// 几个功能合在一起才会碰到的情况。

// zipFiles 读出最近一份备份里 attachments/ 下的文件。
func zipFiles(t *testing.T, h *Handler) map[string]string {
	t.Helper()
	list, err := h.backups.List()
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	z, err := zip.OpenReader(filepath.Join(h.backups.Dir, list[0].Name))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	out := map[string]string{}
	for _, f := range z.File {
		if !strings.HasPrefix(f.Name, "attachments/") {
			continue
		}
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[strings.TrimPrefix(f.Name, "attachments/")] = string(b)
	}
	return out
}

// 用 ATTACHMENTS_DIR 把附件放到别处时，自动备份打包的是那里，不是数据库旁边的 attachments。
func TestBackupUsesAttachmentsDir(t *testing.T) {
	root := t.TempDir()
	data, files := filepath.Join(root, "data"), filepath.Join(root, "elsewhere", "files")
	if err := os.MkdirAll(filepath.Join(data, "attachments"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "attachments", "stale.bin"), []byte("旧的"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DATABASE_PATH", filepath.Join(data, "data.db"))
	t.Setenv("ATTACHMENTS_DIR", files)
	t.Setenv("BACKUP_DIR", filepath.Join(root, "backups"))
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	s := newSite(t, cfg)
	s.h.backups.Uploads = filepath.Join(root, "uploads")
	admin := s.setup()
	code, id, msg := s.upload("价目表.pdf", "%PDF-1.4 prices", admin)
	if code != 200 {
		t.Fatal(code, msg)
	}
	var stored string
	if err := s.conn.QueryRow(`SELECT stored FROM attachments WHERE id = ?`, id).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	s.h.backupTick() // 每天自动备份走的就是这里
	if got := zipFiles(t, s.h); len(got) != 1 || got[stored] != "%PDF-1.4 prices" {
		t.Fatalf("备份里的附件是 %q，应只有 %s", got, stored)
	}
}

// 没设附件目录时退回到数据库旁边的 attachments。
func TestBackupAttachmentsFallback(t *testing.T) {
	s, _ := backupSite(t)
	dir := filepath.Join(filepath.Dir(s.h.cfg.DatabasePath), "attachments")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.bin"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.h.backupTick()
	if got := zipFiles(t, s.h); len(got) != 1 || got["a.bin"] != "x" {
		t.Fatal(got)
	}
}

// 转给销售和回复客户一样：算进今天的用量，但到了上限也能转；确定没发出去的不算。
func TestForwardCountsButIsNotLimited(t *testing.T) {
	s := newForwardSite(t)
	st := s.h.store.As(1)
	if err := s.h.store.SetSendLimit(1, store.SendLimit{Limit: 1}); err != nil {
		t.Fatal(err)
	}
	used := func() int {
		t.Helper()
		q, err := st.MySendQuota()
		if err != nil {
			t.Fatal(err)
		}
		return q.Used
	}
	if _, err := st.ReserveSend("alex@us.test", services.SendOutreach); err != nil {
		t.Fatal(err)
	}
	if q, _ := st.MySendQuota(); !q.Full() {
		t.Fatalf("应该已经到上限：%+v", q)
	}
	before := used()
	s.must("POST", s.path, fwdBody("sam@us.test", "", 1, false), s.admin, 200)
	if n, _, _ := s.smtp.got(); n != 1 || used() != before+1 {
		t.Fatalf("发了 %d 封，用量 %d → %d", n, before, used())
	}
	var kind string
	if err := s.conn.QueryRow(`SELECT kind FROM mailbox_sends ORDER BY id DESC LIMIT 1`).Scan(&kind); err != nil || kind != services.SendReply {
		t.Fatal(kind, err) // 算成开发信的话，预热天数会算错
	}

	// 连不上服务器，信肯定没发出去。
	if _, err := s.conn.Exec(`UPDATE mailboxes SET smtp_port = 1`); err != nil {
		t.Fatal(err)
	}
	s.must("POST", s.path, fwdBody("sam@us.test", "", 2, true), s.admin, 502)
	if used() != before+1 {
		t.Fatalf("没发出去的也算了：%d", used())
	}
}

// 事后退过信的地址也不能转。
func TestForwardRefusesBouncedAddress(t *testing.T) {
	s := newForwardSite(t)
	if _, err := s.conn.Exec(`INSERT INTO bounced_addresses (email, reason) VALUES ('old@us.test', 'no such user')`); err != nil {
		t.Fatal(err)
	}
	if msg := s.must("POST", s.path, fwdBody("old@us.test", "", 1, false), s.admin, 400); !strings.Contains(msg, "退过信") {
		t.Fatal(msg)
	}
	if n, _, _ := s.smtp.got(); n != 0 {
		t.Fatal("不该发的发了")
	}
}

// 客户换了邮箱回信：转给销售以后，往来记录和统计都算原来那家店的。
func TestForwardReplyFromAnotherAddress(t *testing.T) {
	s := newForwardSite(t)
	if _, err := s.conn.Exec(`UPDATE inbound_replies SET contact_email = 'ivy@gmail.test' WHERE id = ?`, s.reply); err != nil {
		t.Fatal(err)
	}
	if _, err := s.conn.Exec(`INSERT INTO inbound_reply_info (source_id, as_email) SELECT source_id, 'ivy@shop.test' FROM inbound_replies WHERE id = ?`, s.reply); err != nil {
		t.Fatal(err)
	}
	s.must("POST", s.path, fwdBody("ivy@shop.test", "", 1, false), s.admin, 400) // 还是客户自己
	s.must("POST", s.path, fwdBody("sam@us.test", "", 1, false), s.admin, 200)
	if s.status() != store.AccountStatusSales {
		t.Error(s.status())
	}
	for path, want := range map[string]string{
		fmt.Sprintf("/customers/%d?partial=1", s.shop): "Alex把回信转给了销售",
		"/customers?f=sales":                           "Ivy &lt;i&gt;Shop",
		"/analytics":                                   "<dt>已转销售</dt><dd>1 家</dd>",
		"/replies?f=all":                               "用另一个邮箱回的",
	} {
		if !strings.Contains(s.page(path, s.admin), want) {
			t.Errorf("%s 里没有 %q", path, want)
		}
	}
	// 同一家店另一个人也被转过，还是算一家。
	other := s.site.reply(1, "ivy@shop.test", services.ReplyPricing, "again")
	if _, err := s.conn.Exec(`UPDATE inbound_replies SET campaign_id = ?, forwarded_at = received_at WHERE id = ?`, s.cid, other); err != nil {
		t.Fatal(err)
	}
	if n, err := s.h.store.ForwardedStoreCount([]int64{s.cid}); err != nil || n != 1 {
		t.Errorf("算成了 %d 家 %v", n, err)
	}
}
