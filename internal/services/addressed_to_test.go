package services

import (
	"strings"
	"testing"

	"clanreach/internal/models"
)

type nameBook map[string]string

func (b nameBook) ContactNameForEmail(e string) string { return b[strings.ToLower(e)] }

func TestAddressedAsTOUsesTOName(t *testing.T) {
	book := nameBook{"doug@ringco.test": "Doug Miller", "nameless@ringco.test": ""}
	r := models.Recipient{ID: 1, Email: "lena@ringco.test", Name: "Lena", TrackingToken: "tok",
		HTMLBody: "<p>Hi Lena,</p><p>hello</p>", Subject: "For Lena"}

	// 这一行本身就是 TO：不变。
	if got := AddressedAsTO(book, r, "LENA@ringco.test"); got.Name != "Lena" || got.Email != r.Email {
		t.Fatalf("unchanged expected, got %+v", got)
	}

	got := AddressedAsTO(book, r, "doug@ringco.test")
	if got.Email != "doug@ringco.test" || got.Name != "Doug Miller" || got.TrackingToken != "tok" {
		t.Fatalf("bad: %+v", got)
	}
	if !strings.Contains(got.HTMLBody, "Hi Doug,") || strings.Contains(got.HTMLBody, "Lena") {
		t.Fatalf("greeting not fixed: %s", got.HTMLBody)
	}
	// 模板里的 {名字} 换成 TO 的名字。
	if out := MergeFields("<p>Hi {名字},</p>", RecipientProfile{Name: got.Name}, ""); !strings.Contains(out, "Hi Doug,") {
		t.Fatalf("merge: %s", out)
	}

	// TO 没名字：写 Hi there，不能用抄送人的名字。
	got = AddressedAsTO(book, r, "nameless@ringco.test")
	if got.Name != "" || !strings.Contains(got.HTMLBody, "Hi there,") {
		t.Fatalf("nameless TO: %+v", got)
	}
	if out := MergeFields("<p>Hi {名字},</p>", RecipientProfile{Name: got.Name}, ""); !strings.Contains(out, "Hi there,") {
		t.Fatalf("merge nameless: %s", out)
	}
}
