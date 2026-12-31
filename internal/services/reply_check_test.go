package services

import (
	"strings"
	"testing"
)

func TestCheckReplyReadiness(t *testing.T) {
	good := CheckReplyReadiness("quick question, [Name]",
		`<p>Hi [Name],</p><p>Saw that your Austin store carries a lot of layered necklaces, and your Instagram leans toward gifting.</p>`+
			`<p>We make sterling silver pieces in that style for independent boutiques, with small minimums so you can test a few designs before committing.</p>`+
			`<p>Would it be worth sending you a few samples?</p><p>Kate</p>`)
	if good.Score < 85 {
		t.Fatalf("好的邮件分数应该高: %+v", good)
	}

	bad := CheckReplyReadiness("HUGE DISCOUNT!!! 50% OFF ALL JEWELRY THIS WEEK ONLY FOR YOU",
		`<p>Dear Sir, I hope this email finds you well.</p><p>`+strings.Repeat("Our company is a leading manufacturer with many products. ", 25)+
			`</p><p><a href="https://shop.example.com">Click here</a> for a free catalog.</p><img src="/uploads/a.png"><p>Let me know if you would like to schedule a call for 15 minutes.</p>`)
	if bad.Score > 30 {
		t.Fatalf("差的邮件分数应该低: %+v", bad)
	}
	joined := strings.Join(bad.Issues, "\n")
	for _, want := range []string{"主题太长", "正文太长", "链接", "图片", "结尾没有提问", "套话"} {
		if !strings.Contains(joined, want) {
			t.Errorf("应提示 %q, issues=%s", want, joined)
		}
	}
}

func TestPromptsUseReplyRules(t *testing.T) {
	if p := buildColdEmailPrompt("site", "product", "Kate", "US"); !strings.Contains(p, replyFocusedRules) {
		t.Fatal("开发信提示词应包含易回复规则")
	}
	if p := buildPersonalizedCampaignEmailPrompt(PersonalizedCampaignEmailOpts{ProductContext: "p", SenderName: "Kate", CampaignBrief: "b"}); !strings.Contains(p, replyFocusedRules) {
		t.Fatal("千人千面提示词应包含易回复规则")
	}
}
