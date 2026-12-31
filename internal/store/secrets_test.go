package store

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"clanreach/internal/db"
	"clanreach/internal/secret"
)

// 旧库里的明文密码，升级后库文件里再也找不到。
func TestSecretsEncryptedAtRest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.db")
	conn, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s := New(conn)
	const pw = "plain-smtp-password-123"
	if err := s.SetSetting(KeySMTPPass, pw); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSetting(KeyGeminiAPIKey, Cleared); err != nil {
		t.Fatal(err)
	}
	box, _ := secret.NewBox(bytes.Repeat([]byte{7}, 32))
	if err := s.UseSecrets(box); err != nil {
		t.Fatal(err)
	}
	if v, err := s.GetSetting(KeySMTPPass); err != nil || v != pw {
		t.Fatal(v, err)
	}
	if err := s.SetSetting(KeySerperAPIKey, "serper-key-456"); err != nil {
		t.Fatal(err)
	}
	if all, err := s.GetAllSettings(); err != nil || all[KeySerperAPIKey] != "serper-key-456" || all[KeyGeminiAPIKey] != Cleared {
		t.Fatal(all, err)
	}
	conn.Close()
	files, _ := filepath.Glob(path + "*")
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte(pw)) || bytes.Contains(raw, []byte("serper-key-456")) {
			t.Fatalf("%s 里还有明文", filepath.Base(f))
		}
	}
	conn, err = db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	wrong, _ := secret.NewBox(bytes.Repeat([]byte{8}, 32))
	if err := New(conn).UseSecrets(wrong); err == nil {
		t.Fatal("主密钥不对应该报错")
	}
}
