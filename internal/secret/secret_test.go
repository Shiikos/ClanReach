package secret

import (
	"bytes"
	"path/filepath"
	"testing"
)

func TestSealOpen(t *testing.T) {
	b, _ := NewBox(bytes.Repeat([]byte{1}, 32))
	x, err := b.Seal("smtp_pass", "hunter2")
	if err != nil || !IsSealed(x) {
		t.Fatal(x, err)
	}
	if v, err := b.Open("smtp_pass", x); err != nil || v != "hunter2" {
		t.Fatal(v, err)
	}
	if _, err := b.Open("imap_pass", x); err == nil {
		t.Fatal("挪到别的名字下也能解开")
	}
	other, _ := NewBox(bytes.Repeat([]byte{2}, 32))
	if _, err := other.Open("smtp_pass", x); err == nil {
		t.Fatal("别的主密钥也能解开")
	}
}

func TestLoadKey(t *testing.T) {
	p := filepath.Join(t.TempDir(), "master.key")
	if _, err := LoadKey("", p, false); err == nil {
		t.Fatal("库里有密文时不能悄悄换新密钥")
	}
	a, err := LoadKey("", p, true)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := LoadKey("", p, false); err != nil || !bytes.Equal(a, b) {
		t.Fatal("第二次读到的不一样", err)
	}
	if _, err := LoadKey("short", p, true); err == nil {
		t.Fatal("环境变量里的密钥不对也通过了")
	}
}
