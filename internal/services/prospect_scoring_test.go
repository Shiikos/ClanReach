package services

import (
	"testing"

	"clanreach/internal/models"
)

func TestParseProspectScoreJSON(t *testing.T) {
	raw := `{"fit_score":8,"worth_score":7,"recommendation":"worth","summary_markdown":"测试摘要","detected_channel":"email"}`
	got, err := parseProspectScoreJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.FitScore != 8 || got.WorthScore != 7 || got.Recommendation != "worth" {
		t.Fatalf("unexpected: %+v", got)
	}
}

func TestParseProspectScoreJSONWithMarkdownFence(t *testing.T) {
	raw := "Here is result:\n```json\n{\"fit_score\":9,\"worth_score\":6,\"recommendation\":\"maybe\",\"summary_markdown\":\"ok\",\"detected_channel\":\"social\"}\n```"
	got, err := parseProspectScoreJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.FitScore != 9 {
		t.Fatalf("got %+v", got)
	}
}

func TestScoreCustomerRequiresAPIKey(t *testing.T) {
	_, _, err := ScoreCustomer(models.Customer{Email: "a@b.com"}, CustomerResearchOptions{}, &DeepSeekClient{})
	if err == nil {
		t.Fatal("expected error when API key is empty")
	}
}
