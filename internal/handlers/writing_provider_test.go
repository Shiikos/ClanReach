package handlers

import (
	"testing"

	"clanreach/internal/services"
	"clanreach/internal/store"
)

func TestWritingProviderSeparateFromAnalysis(t *testing.T) {
	rs := &store.RuntimeSettings{
		AIProvider:      "deepseek",
		DeepSeekAPIKey:  "ds-key",
		DeepSeekModel:   "deepseek-chat",
		AIWritingModel:  "gpt-4.1",
		WritingProvider: "openai",
		WritingAPIKey:   "oa-key",
		WritingBaseURL:  "https://example.test/v1",
	}
	c := AIClientFromSettings(rs)
	if c.AIProvider != "deepseek" || c.APIKey != "ds-key" {
		t.Fatalf("analysis client changed: %+v", c)
	}
	w := c.ForWriting()
	if w.AIProvider != services.AIProviderOpenAI || w.APIKey != "oa-key" || w.Model != "gpt-4.1" || w.BaseURL != "https://example.test/v1" {
		t.Fatalf("writing client wrong: %+v", w)
	}

	rs.WritingProvider = ""
	w = AIClientFromSettings(rs).ForWriting()
	if w.AIProvider != "deepseek" || w.APIKey != "ds-key" || w.Model != "gpt-4.1" {
		t.Fatalf("same-provider writing client wrong: %+v", w)
	}
}
