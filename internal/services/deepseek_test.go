package services

import (
	"strings"
	"testing"

	"clanreach/internal/models"
)

func TestInferEnglishVariant(t *testing.T) {
	tests := []struct {
		country string
		want    string
	}{
		{"", "international"},
		{"US", "us"},
		{"USA", "us"},
		{"United States", "us"},
		{"America", "us"},
		{"UK", "uk"},
		{"United Kingdom", "uk"},
		{"England", "uk"},
		{"Canada", "uk"},
		{"Australia", "uk"},
		{"Germany", "international"},
		{"France", "international"},
	}
	for _, tt := range tests {
		if got := inferEnglishVariant(tt.country); got != tt.want {
			t.Errorf("inferEnglishVariant(%q) = %q, want %q", tt.country, got, tt.want)
		}
	}
}

func TestBuildColdEmailPrompt(t *testing.T) {
	prompt := buildColdEmailPrompt("shop info", "our products", "Alex Chen", "United Kingdom")

	for _, want := range []string{
		"一律使用英文",
		"United Kingdom",
		"英式英语",
		"colour",
		"不得罪客户",
		"You're missing out",
		"Alex Chen",
		"shop info",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt missing %q", want)
		}
	}

	usPrompt := buildColdEmailPrompt("site", "products", "Jane Doe", "USA")
	if !strings.Contains(usPrompt, "美式英语") || !strings.Contains(usPrompt, "color") {
		t.Fatalf("US prompt should include American English guidance")
	}

	intlPrompt := buildColdEmailPrompt("site", "products", "Jane Doe", "")
	if !strings.Contains(intlPrompt, "Unknown") || !strings.Contains(intlPrompt, "国际中性英语") {
		t.Fatalf("international prompt should handle empty country")
	}
}

func TestGenerateColdEmailRequiresSenderName(t *testing.T) {
	c := &DeepSeekClient{APIKey: "test-key"}

	_, err := c.GenerateColdEmail("website text", "product info", "", "US")
	if err == nil {
		t.Fatal("expected error for empty sender name")
	}
	if !strings.Contains(err.Error(), "发信人姓名") {
		t.Fatalf("unexpected error: %v", err)
	}

	_, err = c.GenerateColdEmail("website text", "product info", "   ", "US")
	if err == nil {
		t.Fatal("expected error for whitespace sender name")
	}
}

func TestGenerateColdEmailRequiresProductContext(t *testing.T) {
	c := &DeepSeekClient{APIKey: "test-key"}

	_, err := c.GenerateColdEmail("website text", "", "Alex Chen", "UK")
	if err == nil {
		t.Fatal("expected error for empty product context")
	}
}

func TestBuildPersonalizedCampaignEmailPrompt(t *testing.T) {
	prompt := buildPersonalizedCampaignEmailPrompt(PersonalizedCampaignEmailOpts{
		WebsiteText:     "retail jewelry shop",
		ProductContext:  "demi-fine jewelry",
		BrandProfile:    "modern london brand",
		CampaignBrief:   "spring launch with 15% trade discount",
		SenderName:      "Alex Chen",
		CustomerCountry: "United Kingdom",
		Length:          models.EmailLengthConcise,
		Style:           models.EmailStyleConsultative,
	})

	for _, want := range []string{
		`Subject: xxx`,
		"80–120",
		"顾问洞察",
		"spring launch with 15% trade discount",
		"modern london brand",
		"demi-fine jewelry",
		"retail jewelry shop",
		"Alex Chen",
		"英式英语",
		"回复率",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt missing %q", want)
		}
	}
	if strings.Contains(prompt, "请勿改写或输出主题行") || strings.Contains(prompt, "不要输出 Subject 行") {
		t.Fatal("prompt should require Subject line output")
	}

	standard := buildPersonalizedCampaignEmailPrompt(PersonalizedCampaignEmailOpts{
		WebsiteText:    "site",
		ProductContext: "products",
		CampaignBrief:  "brief",
		SenderName:     "Jane",
		Length:         models.EmailLengthStandard,
		Style:          models.EmailStyleWarm,
	})
	if !strings.Contains(standard, "120–160") || !strings.Contains(standard, "友好轻松") {
		t.Fatalf("standard/warm prompt missing expected guidance")
	}
}

func TestGeneratePersonalizedCampaignEmailRequiresBrief(t *testing.T) {
	c := &DeepSeekClient{APIKey: "test-key"}
	_, err := c.GeneratePersonalizedCampaignEmail(PersonalizedCampaignEmailOpts{
		WebsiteText:    "site",
		ProductContext: "products",
		SenderName:     "Alex",
	})
	if err == nil || !strings.Contains(err.Error(), "活动卖点") {
		t.Fatalf("expected brief error, got %v", err)
	}
}

func TestParseColdEmailSubjectBody(t *testing.T) {
	subj, body := ParseColdEmailSubjectBody("Subject: Hello there\n\n<p>Body</p>", "Introduction")
	if subj != "Hello there" || body != "<p>Body</p>" {
		t.Fatalf("got subject=%q body=%q", subj, body)
	}

	subj, body = ParseColdEmailSubjectBody("<p>Only body</p>", "Introduction")
	if subj != "Introduction" || body != "<p>Only body</p>" {
		t.Fatalf("fallback got subject=%q body=%q", subj, body)
	}
}
