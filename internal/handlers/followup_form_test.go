package handlers

import "testing"

func TestFollowupBodyRoundTrip(t *testing.T) {
	text := "Hi there,\n\nJust checking in <again> & again.\nThanks"
	html := plainTextToHTML(text)
	if html != "<p>Hi there,</p><p>Just checking in &lt;again&gt; &amp; again.<br>Thanks</p>" {
		t.Fatalf("plainTextToHTML = %q", html)
	}
	if got := followupBodyForEdit(html); got != text {
		t.Fatalf("followupBodyForEdit = %q", got)
	}
	custom := `<p>Hi</p><table><tr><td>x</td></tr></table>`
	if got := followupBodyForEdit(custom); got != custom {
		t.Fatalf("其他 HTML 应原样显示, got %q", got)
	}
}
