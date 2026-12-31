package store

import "testing"

func TestTemplatesAndDealerVersion(t *testing.T) {
	s := newTestStore(t)
	id, err := s.SaveTemplate("展会邀请", "Meet us", "<p>Hi</p>")
	if err != nil || id == 0 {
		t.Fatal(err)
	}
	if id2, _ := s.SaveTemplate("展会邀请", "Meet us 2", "<p>Hi 2</p>"); id2 != id {
		t.Fatalf("same name should overwrite, got new id %d", id2)
	}
	list, _ := s.ListTemplates()
	if len(list) != 1 || list[0].Subject != "Meet us 2" {
		t.Fatalf("list %+v", list)
	}
	cid, _ := s.CreateCampaign("C", "New subject", "<p>new</p>", false, "manual")
	_ = s.AddRecipient(cid, "old@dealer-test.com", "Old", "tok-v1")
	_ = s.AddRecipient(cid, "new@shop-test.com", "New", "tok-v2")
	if err := s.SetRecipientVersion(cid, "old@dealer-test.com", "Dealer subject", "<p>dealer</p>"); err != nil {
		t.Fatal(err)
	}
	rs, _ := s.ListRecipients(cid)
	for _, r := range rs {
		if r.Email == "old@dealer-test.com" && (r.Subject != "Dealer subject" || r.HTMLBody != "<p>dealer</p>") {
			t.Fatalf("dealer version not set: %+v", r)
		}
		if r.Email == "new@shop-test.com" && r.HTMLBody != "" {
			t.Fatalf("new store should keep default body: %+v", r)
		}
	}
}
