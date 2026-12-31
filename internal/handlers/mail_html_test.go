package handlers

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"clanreach/config"
)

// webSources 读出自己写的页面和脚本（不含 vendor）。
func webSources(t *testing.T) map[string]string {
	t.Helper()
	chdirToModuleRoot(t)
	out := map[string]string{}
	for _, p := range []string{"web/templates/*.html", "web/static/*.js"} {
		files, err := filepath.Glob(p)
		if err != nil || len(files) == 0 {
			t.Fatalf("没找到 %s: %v", p, err)
		}
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			out[filepath.ToSlash(f)] = string(b)
		}
	}
	return out
}

// 模板和活动是大家共用的，里面的 HTML 不可信：放进编辑器或页面前都要走 sanitizeHTML。
func TestMailHTMLIsSanitized(t *testing.T) {
	setEditor := regexp.MustCompile(`\.root\.innerHTML\s*=[^=].*`)
	paste := regexp.MustCompile(`dangerouslyPasteHTML\(.*`)
	preview := regexp.MustCompile(`#pv-body'\)\.innerHTML\s*=.*`)
	iframe := regexp.MustCompile(`<iframe[^>]*>`)
	inlineEvent := regexp.MustCompile(`\son[a-z]+\s*=\s*["'].*`)
	for name, src := range webSources(t) {
		for _, m := range setEditor.FindAllString(src, -1) {
			if name != "web/static/editor.js" || !strings.Contains(m, "= sanitizeHTML(") {
				t.Errorf("%s 没用 setMailHTML 就写进编辑器：%s", name, m)
			}
		}
		for _, m := range append(paste.FindAllString(src, -1), preview.FindAllString(src, -1)...) {
			if !strings.Contains(m, "sanitizeHTML(") {
				t.Errorf("%s 没清洗就放进页面：%s", name, m)
			}
		}
		if name != "web/static/ai-markdown.js" && strings.Contains(src, "DOMPurify.sanitize(") {
			t.Errorf("%s 绕过了 sanitizeHTML，清洗规则会不一致", name)
		}
		for _, m := range iframe.FindAllString(src, -1) {
			if !strings.Contains(m, `sandbox="`) || strings.Contains(m, "allow-scripts") {
				t.Errorf("%s 看信的 iframe 要禁止脚本：%s", name, m)
			}
		}
		// CSP 禁止了内联事件属性，写了也不会执行。
		if strings.HasSuffix(name, ".html") {
			for _, m := range inlineEvent.FindAllString(src, -1) {
				t.Errorf("%s 用了内联事件，改成 addEventListener：%s", name, m)
			}
		}
	}
}

// 写信的两个页面要真的加载清洗用的脚本，并且禁止内联事件属性。
func TestEditorPagesLoadSanitizer(t *testing.T) {
	s := newSite(t, &config.Config{})
	ck := s.setup()
	_ = s.h.store.SetSetting("onboarding_done", "1")
	evil := `<p>Hi</p><img src=x onerror="alert(1)">`
	if _, err := s.h.store.CreateCampaign("n", "s", evil, false, "manual"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/campaigns/new", "/campaigns/1/edit", "/campaigns/1"} {
		w := s.do("GET", p, "", with(ck))
		body := w.Body.String()
		if w.Code != 200 {
			t.Fatalf("%s 返回 %d", p, w.Code)
		}
		// ai-markdown.js 加载时就要用 DOMPurify，顺序不能反。
		purify, clean := strings.Index(body, "/vendor/dompurify/purify.min.js"), strings.Index(body, "/static/ai-markdown.js")
		if purify < 0 || clean < purify {
			t.Errorf("%s 没加载清洗脚本，或顺序不对", p)
		}
		if strings.Contains(body, "<img src=x onerror") {
			t.Errorf("%s 把信件 HTML 直接写进了页面", p)
		}
		csp := w.Header().Get("Content-Security-Policy")
		for _, want := range []string{"script-src-attr 'none'", "object-src 'none'", "base-uri 'none'", "form-action 'self'", "frame-ancestors 'none'"} {
			if !strings.Contains(csp, want) {
				t.Errorf("%s 的 CSP 少了 %s：%s", p, want, csp)
			}
		}
	}
}
