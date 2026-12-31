package attach

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCleanName(t *testing.T) {
	for in, want := range map[string]string{
		"价目表 2027.pdf":              "价目表 2027.pdf",
		`C:\Users\me\报价.xlsx`:       "报价.xlsx",
		"../../etc/passwd":          "passwd",
		"a\r\nBcc: x@evil.test.pdf": "aBcc_ x@evil.test.pdf",
		"invoice\u202efdp.exe":      "invoicefdp.exe",
		"run.exe. . ":               "run.exe",
		"  ":                        "未命名附件",
		"..":                        "未命名附件",
		"\xff\xfe.txt":              ".txt",
	} {
		if got := CleanName(in); got != want {
			t.Errorf("%q → %q，应为 %q", in, got, want)
		}
	}
	long := CleanName(strings.Repeat("长", 300) + ".pdf")
	if len(long) > maxNameBytes || !strings.HasSuffix(long, "长.pdf") || !utf8.ValidString(long) {
		t.Fatalf("%d %q", len(long), long)
	}
}

func TestDangerous(t *testing.T) {
	for _, n := range []string{"a.exe", "A.ExE", "报价.pdf.exe", "a.exe.", "a.js", "a.lnk", "a.ps1", "a.vbs", "a.hta", "a.iso", "x.scr "} {
		if !Dangerous(n, []byte("hello")) {
			t.Errorf("%q 应该挡住", n)
		}
	}
	for _, head := range []string{"MZ\x90\x00", "\x7fELF\x02", "#!/bin/sh"} {
		if !Dangerous("photo.jpg", []byte(head)) {
			t.Errorf("改了名字的可执行文件 %q 应该挡住", head)
		}
	}
	for _, n := range []string{"a.pdf", "价目表.xlsx", "photo.jpg", "a.zip", "noext"} {
		if Dangerous(n, []byte("%PDF-1.7")) {
			t.Errorf("%q 不该挡", n)
		}
	}
}

func TestDirWriteReadRemove(t *testing.T) {
	path := filepath.Join(t.TempDir(), "att")
	d := New(path)
	name := NewStoredName()
	size, sha, err := d.Write(name, strings.NewReader("hello"), 5)
	if err != nil || size != 5 {
		t.Fatal(size, err)
	}
	if b, err := d.Read(name, size, sha); err != nil || string(b) != "hello" {
		t.Fatalf("%q %v", b, err)
	}
	if _, _, err := d.Write(NewStoredName(), strings.NewReader("hello!"), 5); !errors.Is(err, ErrTooLarge) {
		t.Fatal(err)
	}
	if list, _ := os.ReadDir(path); len(list) != 1 {
		t.Fatalf("太大的文件留下了：%v", list)
	}
	// 内容被改过就不认。
	if err := os.WriteFile(filepath.Join(path, name), []byte("hacks"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Read(name, size, sha); err == nil {
		t.Fatal("内容变了应该报错")
	}
	for _, bad := range []string{"../x", "a", "", strings.Repeat("A", 32)} {
		if _, err := d.Open(bad); err == nil {
			t.Fatalf("%q 不该打得开", bad)
		}
		if err := d.Remove(bad); err == nil {
			t.Fatalf("%q 不该能删", bad)
		}
	}
	for range 2 {
		if err := d.Remove(name); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := (*Dir)(nil).Write(name, strings.NewReader("x"), 5); !errors.Is(err, ErrNoDir) {
		t.Fatal(err)
	}
}
