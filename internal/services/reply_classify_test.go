package services

import (
	"context"
	"testing"
	"time"

	"clanreach/internal/models"
)

func TestRuleClassifyReply(t *testing.T) {
	recv := time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)
	cases := []struct {
		subject, body, want string
		sure                bool
	}{
		{"Automatic reply: Christmas restock", "I am out of the office until January 5th with limited access to email.", ReplyOutOfOffice, true},
		{"Re: quick question", "Please remove me from your mailing list.", ReplyUnsubscribe, true},
		{"Re: quick question", "No thanks, we are not interested.", ReplyNotInterested, true},
		{"Re: quick question", "Could you send your wholesale price list and MOQ?", ReplyPricing, false},
		{"Re: quick question", "Maybe next season, reach out again in March.", ReplyLater, false},
		{"Re: quick question", "Sounds good, tell me more!", ReplyInterested, false},
		{"Re: quick question", "Who is this?", ReplyOther, false},
	}
	for _, c := range cases {
		got, sure := RuleClassifyReply(c.subject, c.body, recv)
		if got.Category != c.want || sure != c.sure {
			t.Errorf("%q: got %s/%v, want %s/%v", c.body, got.Category, sure, c.want, c.sure)
		}
	}
	got, _ := RuleClassifyReply("Out of office", "I am out of the office until January 5th.", recv)
	if got.BackOn == nil || got.BackOn.Month() != time.January || got.BackOn.Day() != 5 || got.BackOn.Year() != 2027 {
		t.Errorf("回来日期应是 2027-01-05，实际 %v", got.BackOn)
	}
	got, _ = RuleClassifyReply("Abwesenheit", "Ich bin bis 22.12.2026 nicht im Büro.", recv)
	if got.Category != ReplyOutOfOffice || got.BackOn == nil || got.BackOn.Day() != 22 {
		t.Errorf("德语外出回复: %+v", got)
	}
}

func TestReplyPollerHandlesAutoRepliesAndUnsubscribes(t *testing.T) {
	now := time.Now().UTC()
	box := &fakeBox{validity: 1, mails: []fakeMail{
		{IncomingMail{UID: 1, Date: now, From: "a@shop.com", Subject: "Automatic reply: hello"}, "I'm on holiday, back soon.", ""},
		{IncomingMail{UID: 2, Date: now, From: "b@shop.com", Subject: "Re: hello"}, "Unsubscribe please.", ""},
		{IncomingMail{UID: 3, Date: now, From: "c@shop.com", Subject: "Re: hello"}, "Please send your catalogue.", ""},
	}}
	st := &fakeReplyStore{validity: 1, known: map[string]int64{"a@shop.com": 1, "b@shop.com": 2, "c@shop.com": 3}, saved: map[int64]models.InboundReply{}}
	p := testPoller(st, box, "me@brand.com")
	if _, err := p.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(st.replied) != 1 || st.replied[0] != "c@shop.com" {
		t.Errorf("只有要目录的那封算回复，实际 %v", st.replied)
	}
	if _, ok := st.postponed["a@shop.com"]; !ok {
		t.Error("外出回复应推迟跟进")
	}
	if len(st.dnc) != 1 || st.dnc[0] != "b@shop.com" {
		t.Errorf("退订应进永久不发名单，实际 %v", st.dnc)
	}
	if st.saved[sourceID("", 1, 3)].Category != ReplyPricing || st.saved[sourceID("", 1, 1)].Category != ReplyOutOfOffice {
		t.Errorf("分类没存对: %+v", st.saved)
	}
	if len(st.readIDs) != 2 {
		t.Errorf("外出和退订应自动标成已读，实际 %v", st.readIDs)
	}
}
