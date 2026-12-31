package services

import (
	"net/url"
	"strings"
	"testing"
)

func TestRewriteLinksForTracking(t *testing.T) {
	SetClickSecret("test-secret")
	defer SetClickSecret("")

	in := `<p>See <a href="https://shop.example.com/a?x=1&amp;y=2">our catalog</a>, ` +
		`<a href='mailto:me@example.com'>mail</a> and <a href="https://track.example.com/track/t.png">self</a></p>`
	out := RewriteLinksForTracking(in, "https://track.example.com", "tok1")

	if strings.Contains(out, `href="https://shop.example.com`) {
		t.Fatalf("外部链接应被改写: %s", out)
	}
	if !strings.Contains(out, "mailto:me@example.com") || !strings.Contains(out, `href="https://track.example.com/track/t.png"`) {
		t.Fatalf("mailto 和本系统地址不应改写: %s", out)
	}

	start := strings.Index(out, `href="`) + len(`href="`)
	href := strings.ReplaceAll(out[start:start+strings.Index(out[start:], `"`)], "&amp;", "&")
	u, err := url.Parse(href)
	if err != nil {
		t.Fatal(err)
	}
	target := u.Query().Get("u")
	if target != "https://shop.example.com/a?x=1&y=2" {
		t.Fatalf("跳转目标不对: %q", target)
	}
	if !VerifyClickSignature("tok1", target, u.Query().Get("s")) {
		t.Fatal("签名应能验证通过")
	}
	if VerifyClickSignature("tok1", "https://evil.example.com", u.Query().Get("s")) {
		t.Fatal("换了目标地址签名应失效")
	}
}

func TestNoRewriteWithoutSecret(t *testing.T) {
	SetClickSecret("")
	in := `<a href="https://shop.example.com">x</a>`
	if out := RewriteLinksForTracking(in, "https://track.example.com", "tok"); out != in {
		t.Fatalf("没有密钥时不应改写: %s", out)
	}
}
