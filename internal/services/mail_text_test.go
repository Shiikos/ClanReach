package services

import "testing"

func TestMailText(t *testing.T) {
	got := MailText("<html><head><title>t</title><style>p{color:red}</style></head><body><!-- c --><p>Hi&nbsp;Ann,</p>\n<p>a &lt;b&gt;<br>c <a href=\"https://x.test/u/1\">link</a></p><img src=\"x\"><div>end</div></body></html>")
	if want := "Hi Ann,\n\na <b>\nc link\n\nend"; got != want {
		t.Fatalf("%q", got)
	}
}
