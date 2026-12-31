package services

import (
	"strings"
	"testing"
)

// dsn 拼一封标准格式的退信。recipients 是每个收件地址那几段。
func dsn(messageID string, recipients ...string) string {
	return strings.ReplaceAll(`From: MAILER-DAEMON@mx.test
To: me@us.test
Subject: Undelivered Mail Returned to Sender
Content-Type: multipart/report; report-type=delivery-status; boundary="b1"
MIME-Version: 1.0

--b1
Content-Type: text/plain; charset=utf-8

This is the mail system at host mx.test.

--b1
Content-Type: message/delivery-status

Reporting-MTA: dns; mx.test

`+strings.Join(recipients, "\n\n")+`

--b1
Content-Type: text/rfc822-headers

From: me@us.test
To: buyer@shop.test
Message-ID: `+messageID+`
Subject: hello

--b1--
`, "\n", "\r\n")
}

func dsnRcpt(addr, action, status, diag string) string {
	return "Final-Recipient: rfc822; " + addr + "\nAction: " + action + "\nStatus: " + status + "\nDiagnostic-Code: smtp; " + diag
}

func plainBounce(body string, headers ...string) string {
	return strings.ReplaceAll("From: Mail Delivery Subsystem <mailer-daemon@mx.test>\n"+strings.Join(append(headers, ""), "\n")+
		"Subject: failure notice\nContent-Type: text/plain; charset=utf-8\n\n"+body, "\n", "\r\n")
}

func TestParseBounce(t *testing.T) {
	type want struct{ addr, kind string }
	for name, c := range map[string]struct {
		raw  string
		want []want
		id   string
	}{
		"标准永久失败":          {dsn("<A1@us.test>", dsnRcpt("Buyer@Shop.test", "failed", "5.1.1", "550 5.1.1 User unknown")), []want{{"buyer@shop.test", BouncePermanent}}, "<a1@us.test>"},
		"标准延迟":            {dsn("<a2@us.test>", dsnRcpt("buyer@shop.test", "delayed", "4.4.1", "connect timed out")), []want{{"buyer@shop.test", BounceTemporary}}, "<a2@us.test>"},
		"延迟但写了 5":         {dsn("<a2@us.test>", dsnRcpt("buyer@shop.test", "delayed", "5.0.0", "x")), []want{{"buyer@shop.test", BounceTemporary}}, ""},
		"放弃的临时失败":         {dsn("<a3@us.test>", dsnRcpt("buyer@shop.test", "failed", "4.4.7", "delivery time expired")), []want{{"buyer@shop.test", BounceTemporary}}, ""},
		"笼统的 5.0.0 其实是临时": {dsn("<a3@us.test>", dsnRcpt("buyer@shop.test", "failed", "5.0.0", "451 try again later")), []want{{"buyer@shop.test", BounceTemporary}}, ""},
		"两个地址一个送到了": {dsn("<a4@us.test>", dsnRcpt("buyer@shop.test", "delivered", "2.0.0", "250 ok"), dsnRcpt("cc@shop.test", "failed", "5.1.1", "550 no such user")),
			[]want{{"cc@shop.test", BouncePermanent}}, ""},
		"qmail": {plainBounce("Hi. This is the qmail-send program at mx.test.\n\n<buyer@shop.test>:\n192.0.2.1 does not like recipient.\nRemote host said: 550 5.1.1 no mailbox\nGiving up on 192.0.2.1.\n\n--- Below this line is a copy of the message.\n\nReturn-Path: <me@us.test>\nMessage-ID: <q1@us.test>\nTo: other@shop.test\n"),
			[]want{{"buyer@shop.test", BouncePermanent}}, "<q1@us.test>"},
		"qmail 两个地址结果不同": {plainBounce("<buyer@shop.test>:\n451 4.3.0 greylisted\n\n<cc@shop.test>:\n550 5.1.1 no mailbox\n"),
			[]want{{"buyer@shop.test", BounceTemporary}, {"cc@shop.test", BouncePermanent}}, ""},
		"Gmail 信头": {plainBounce("Address not found\nYour message wasn't delivered to buyer@shop.test because the address couldn't be found.\nThe response was: 550 5.1.1 The email account does not exist.", "X-Failed-Recipients: buyer@shop.test"),
			[]want{{"buyer@shop.test", BouncePermanent}}, ""},
		"还在重试": {plainBounce("Your message to buyer@shop.test has been delayed. You do not need to resend your message.\nLast error: 550 5.7.1 blocked"),
			[]want{{"buyer@shop.test", BounceTemporary}}, ""},
		"中文退信":       {plainBounce("很抱歉，您发给 buyer@shop.test 的邮件被退回。原因：收件人不存在。"), []want{{"buyer@shop.test", BouncePermanent}}, ""},
		"IP 不是状态码":   {plainBounce("Could not deliver to buyer@shop.test via 5.1.1.20, reason unclear."), nil, ""},
		"邮件管理员本人写的信": {plainBounce("Hi, please send your catalog to buyer@shop.test. Thanks, Bob"), nil, ""},
		"已读回执":       {strings.Replace(dsn("<a5@us.test>"), "report-type=delivery-status", "report-type=disposition-notification", 1), nil, ""},
		"乱七八糟的 MIME": {"From: mailer-daemon@x.test\r\nContent-Type: multipart/report; boundary=\r\n\r\n--\x00\xff", nil, ""},
	} {
		n, ok := ParseBounce([]byte(c.raw))
		if ok != (len(c.want) > 0) || len(n.Failures) != len(c.want) {
			t.Errorf("%s: ok=%v %+v", name, ok, n.Failures)
			continue
		}
		for i, w := range c.want {
			f := n.Failures[i]
			if len(f.Addresses) != 1 || f.Addresses[0] != w.addr || f.Kind != w.kind {
				t.Errorf("%s: %+v，应为 %+v", name, f, w)
			}
			if strings.ContainsAny(f.Reason, "\r\n") || len([]rune(f.Reason)) > 301 {
				t.Errorf("%s: 原因没整理好 %q", name, f.Reason)
			}
		}
		if c.id != "" && (len(n.MessageIDs) == 0 || n.MessageIDs[0] != c.id) {
			t.Errorf("%s: 编号 %v，应为 %s", name, n.MessageIDs, c.id)
		}
	}
}

func TestBouncedRecipient(t *testing.T) {
	alone := SentMail{To: "buyer@shop.test"}
	withCC := SentMail{To: "buyer@shop.test", CC: []string{"cc@shop.test"}}
	f := func(weak bool, a ...string) BounceFailure { return BounceFailure{Addresses: a, Weak: weak} }
	for _, c := range []struct {
		m    SentMail
		f    BounceFailure
		want string
	}{
		{alone, f(false, "buyer@shop.test"), "buyer@shop.test"},
		{alone, f(false), "buyer@shop.test"},
		{alone, f(false, "real.name@shop.test"), "buyer@shop.test"}, // 别名
		{alone, f(false, "someone@elsewhere.test"), ""},             // 对方自己设的转发
		{withCC, f(false, "cc@shop.test"), "cc@shop.test"},
		{withCC, f(false, "real.name@shop.test"), ""},
		{withCC, f(false), ""},
		{withCC, f(true, "buyer@shop.test"), ""},
	} {
		if got := bouncedRecipient(c.m, c.f); got != c.want {
			t.Errorf("%+v %+v: %q，应为 %q", c.m, c.f, got, c.want)
		}
	}
}
