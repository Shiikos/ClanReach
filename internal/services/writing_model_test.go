package services

import "testing"

func TestForWritingUsesWritingModel(t *testing.T) {
	c := &DeepSeekClient{AIProvider: AIProviderGemini, Model: "gemini-2.5-flash-lite"}
	if got := c.ForWriting().modelName(); got != "gemini-2.5-flash-lite" {
		t.Fatalf("no writing model set: got %q", got)
	}
	c.WritingModel = "gemini-2.5-pro"
	if got := c.ForWriting().modelName(); got != "gemini-2.5-pro" {
		t.Fatalf("writing model: got %q", got)
	}
	if got := c.modelName(); got != "gemini-2.5-flash-lite" {
		t.Fatalf("analysis model changed: got %q", got)
	}
	az := &DeepSeekClient{AIProvider: AIProviderAzure, AzureDeploy: "mini", WritingModel: "big"}
	if got := az.ForWriting().AzureDeploy; got != "big" {
		t.Fatalf("azure writing deployment: got %q", got)
	}
	if az.AzureDeploy != "mini" {
		t.Fatal("original client modified")
	}
}
