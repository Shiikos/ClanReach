package services

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"fmt"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	fakeKey = "FAKE-MASTER-KEY-FOR-TEST"
	imgID   = "11111111-2222-4333-8444-555555555555"
	imgID2  = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
)

var fakePNG = []byte("\x89PNG\r\n\x1a\nfake-image-data")

// setupUploads 在临时目录里搭出 uploads 和假的 data/master.key，并切过去。
func setupUploads(t *testing.T) {
	t.Helper()
	t.Chdir(t.TempDir())
	writeTestFile(t, "data/master.key", []byte(fakeKey))
	writeTestFile(t, "uploads/"+imgID+".png", fakePNG)
}

func writeTestFile(t *testing.T, name string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, data, 0644); err != nil {
		t.Fatal(err)
	}
}

// 正文里的图片地址不能把 uploads 以外的文件、或 uploads 里不是图片的文件带进信里。
func TestInlineImagesRejectUnsafeSrc(t *testing.T) {
	setupUploads(t)
	abs, err := filepath.Abs("data/master.key")
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, "uploads/sub/"+imgID+".png", []byte(fakeKey))
	writeTestFile(t, "uploads/sub/deep/x", nil)
	for _, name := range []string{"notes.png", imgID + ".key", imgID + ".html", imgID, imgID2 + ".bin", "list-1.csv", ".env"} {
		writeTestFile(t, "uploads/"+name, []byte(fakeKey))
	}
	if err := os.Mkdir("uploads/"+imgID2+".png", 0755); err != nil {
		t.Fatal(err)
	}

	for name, src := range map[string]string{
		"上级目录":        "/uploads/../data/master.key",
		"多层上级":        "/uploads/sub/deep/../../../data/master.key",
		"过多的上级":       "/uploads/../../../../../../../../etc/passwd",
		"图片名后面接上级":    "/uploads/" + imgID + ".png/../../data/master.key",
		"反斜杠":         `/uploads/..\data\master.key`,
		"多层反斜杠":       `/uploads/sub\deep\..\..\..\data\master.key`,
		"盘符":          "/uploads/" + abs,
		"双斜杠":         "/uploads//" + abs,
		"网址编码":        "/uploads/%2e%2e%2fdata%2fmaster.key",
		"实体编码":        "/uploads/&#46;&#46;&#47;data&#47;master.key",
		"大写前缀":        "/UPLOADS/../data/master.key",
		"子目录":         "/uploads/sub/" + imgID + ".png",
		"反斜杠子目录":      `/uploads/sub\` + imgID + ".png",
		"不是上传生成的名字":   "/uploads/notes.png",
		"非图片扩展名":      "/uploads/" + imgID + ".key",
		"网页扩展名":       "/uploads/" + imgID + ".html",
		"没有扩展名":       "/uploads/" + imgID,
		"内容不是图片的 bin": "/uploads/" + imgID2 + ".bin",
		"临时名单":        "/uploads/list-1.csv",
		"点文件":         "/uploads/.env",
		"附加数据流":       "/uploads/" + imgID + ".png::$DATA",
		"末尾换行":        "/uploads/" + imgID + ".png\n",
		"是个目录":        "/uploads/" + imgID2 + ".png",
		"文件不存在":       "/uploads/99999999-2222-4333-8444-555555555555.png",
	} {
		t.Run(name, func(t *testing.T) {
			out, images := extractInlineImages(`<p>你好</p><img alt="x" src="` + src + `" width="10"><p>再见</p>`)
			for _, img := range images {
				t.Errorf("不该附上 %s，内容 %q", img.filename, img.data)
			}
			if out != "<p>你好</p><p>再见</p>" {
				t.Errorf("不合格的图片应从正文去掉，实际 %q", out)
			}
		})
	}
}

func TestInlineImagesRejectSymlink(t *testing.T) {
	setupUploads(t)
	link := "uploads/" + imgID2 + ".png"
	for _, target := range []string{"../data/master.key", imgID + ".png"} {
		_ = os.Remove(link)
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("系统不支持符号链接: %v", err)
		}
		if _, images := extractInlineImages(`<img src="/` + link + `">`); len(images) != 0 {
			t.Errorf("不该跟着符号链接读 %s", target)
		}
	}
}

func TestInlineImagesSizeLimit(t *testing.T) {
	setupUploads(t)
	name := "uploads/" + imgID + ".png"
	html := `<img src="/` + name + `">`
	if err := os.Truncate(name, 10<<20); err != nil {
		t.Fatal(err)
	}
	if _, images := extractInlineImages(html); len(images) != 1 {
		t.Error("刚好 10MB 的图片应能附上")
	}
	if err := os.Truncate(name, 10<<20+1); err != nil {
		t.Fatal(err)
	}
	if _, images := extractInlineImages(html); len(images) != 0 {
		t.Error("超过 10MB 的图片不该附上")
	}
}

// 正常图片照常附上；同一封信里不合格的图片不影响它。
func TestInlineImagesKeepUploaded(t *testing.T) {
	setupUploads(t)
	for ext, want := range map[string]string{".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".PNG": "image/png", ".gif": "image/gif", ".webp": "image/webp"} {
		url, id, err := SaveUploadedImage(bytes.NewReader(fakePNG), "照片"+ext)
		if err != nil {
			t.Fatal(err)
		}
		out, images := extractInlineImages(`<img src="` + url + `/../../data/master.key"><img alt="a" src='` + url + `'><img src="` + url + `">`)
		if len(images) != 1 || images[0].contentType != want || !bytes.Equal(images[0].data, fakePNG) {
			t.Fatalf("%s 没有正常附上: %+v", ext, images)
		}
		if out != `<img alt="a" src='cid:img-`+id+`'><img src="cid:img-`+id+`">` {
			t.Errorf("%s 正文不对: %s", ext, out)
		}
	}
}

func TestSaveUploadedImageRejectsOtherTypes(t *testing.T) {
	setupUploads(t)
	for _, name := range []string{"a.html", "a.svg", "a", "a.png:x"} {
		if _, _, err := SaveUploadedImage(strings.NewReader("x"), name); err == nil {
			t.Errorf("%s 不该存成图片", name)
		}
	}
}

// 临时文件的扩展名来自用户，不能让特殊字符进到路径里。
func TestSaveFormFileCleansExt(t *testing.T) {
	setupUploads(t)
	for name, want := range map[string]string{"名单.CSV": ".CSV", "a.xlsx": ".xlsx", "a.csv:x": "", "a.c v": "", `a.x\..\..\b`: ""} {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		if _, err := w.CreateFormFile("f", "x"); err != nil {
			t.Fatal(err)
		}
		w.Close()
		form, err := multipart.NewReader(&buf, w.Boundary()).ReadForm(1 << 20)
		if err != nil {
			t.Fatal(err)
		}
		fh := form.File["f"][0]
		fh.Filename = name
		path, cleanup, err := SaveFormFile(fh, "list")
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Ext(path) != want || filepath.Dir(path) != "uploads" {
			t.Errorf("%s 存成了 %s", name, path)
		}
		cleanup()
	}
}

// EML 里的图片导入后仍能附上，包括类型写成 octet-stream 的和 bmp；正文里夹带的路径不行。
func TestEMLInlineImagesStillSent(t *testing.T) {
	setupUploads(t)
	bmp := []byte("BM fake-bmp-data")
	part := func(ct, cid string, data []byte) string {
		return fmt.Sprintf("--b\r\nContent-Type: %s\r\nContent-Transfer-Encoding: base64\r\nContent-ID: <%s>\r\nContent-Disposition: inline\r\n\r\n%s\r\n",
			ct, cid, base64.StdEncoding.EncodeToString(data))
	}
	eml := "From: a@example.com\r\nTo: b@example.com\r\nSubject: s\r\nMIME-Version: 1.0\r\nContent-Type: multipart/related; boundary=b\r\n\r\n" +
		"--b\r\nContent-Type: text/html; charset=UTF-8\r\n\r\n" +
		`<img src="cid:one"><img src="cid:two"><img src="cid:three"><img src="cid:four"><img src="/uploads/../data/master.key">` + "\r\n" +
		part("image/png", "one", fakePNG) + part("application/octet-stream", "two", fakePNG) +
		part("image/bmp", "three", bmp) + part("application/octet-stream", "four", []byte(fakeKey)) + "--b--\r\n"
	writeTestFile(t, "in.eml", []byte(eml))
	res, err := ParseEML("in.eml")
	if err != nil {
		t.Fatal(err)
	}
	out, images := extractInlineImages(res.HTML)
	got := map[string]int{}
	for _, img := range images {
		got[img.contentType]++
		if bytes.Contains(img.data, []byte(fakeKey)) {
			t.Errorf("附上了不是图片的内容: %s", img.filename)
		}
		if ct := http.DetectContentType(img.data); ct != img.contentType {
			t.Errorf("类型 %s 和内容 %s 不一致", img.contentType, ct)
		}
	}
	if got["image/png"] != 2 || got["image/bmp"] != 1 || len(images) != 3 {
		t.Errorf("应附上 2 张 png 和 1 张 bmp，实际 %v", got)
	}
	if strings.Count(out, `src="cid:img-`) != 3 || strings.Contains(out, "/uploads/") {
		t.Errorf("正文不对: %s", out)
	}
}

// 走完整的发信流程，看假服务器实际收到了什么。
func TestSendDoesNotLeakLocalFile(t *testing.T) {
	setupUploads(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		fmt.Fprint(c, "220 x\r\n")
		r := bufio.NewReader(c)
		var msg strings.Builder
		data := false
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			cmd := strings.ToUpper(strings.TrimSpace(line))
			switch {
			case data && cmd == ".":
				data = false
				got <- msg.String()
				fmt.Fprint(c, "250 ok\r\n")
			case data:
				msg.WriteString(line)
			case cmd == "DATA":
				data = true
				fmt.Fprint(c, "354 go\r\n")
			case cmd == "QUIT":
				fmt.Fprint(c, "221 bye\r\n")
				return
			default:
				fmt.Fprint(c, "250 ok\r\n")
			}
		}
	}()

	m := &Mailer{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, From: "a@example.com", Security: SecurityNone}
	if _, err := m.SendHTMLWithResult("b@example.com", "s", `<img src="/uploads/../data/master.key"><img src="/uploads/`+imgID+`.png">`); err != nil {
		t.Fatal(err)
	}
	msg := <-got
	if strings.Contains(msg, base64.StdEncoding.EncodeToString([]byte(fakeKey))) || strings.Contains(msg, "master.key") {
		t.Error("信里带出了 master.key")
	}
	if !strings.Contains(msg, "Content-ID: <img-"+imgID+">") || !strings.Contains(msg, base64.StdEncoding.EncodeToString(fakePNG)) {
		t.Error("正常图片没有附上")
	}
}
