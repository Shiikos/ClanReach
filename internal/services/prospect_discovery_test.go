package services

import (
	"testing"

	"clanreach/internal/models"
)

func TestBuildProspectSearchQueries(t *testing.T) {
	qs := BuildProspectSearchQueries("USA", "Texas")
	if len(qs) < 2 {
		t.Fatalf("expected queries, got %v", qs)
	}
	if qs[0] == "" {
		t.Fatal("empty query")
	}
}

func TestIsNoiseDomain(t *testing.T) {
	if !IsNoiseDomain("pinterest.com") {
		t.Fatal("pinterest should be noise")
	}
	if IsNoiseDomain("finejewelry.com") {
		t.Fatal("store domain should not be noise")
	}
}

func TestMergeProspectCandidates(t *testing.T) {
	places := []ProspectCandidate{{
		StoreName: "Gold Shop", Domain: "goldshop.com", Website: "https://goldshop.com", DiscoverySource: "places",
	}}
	serper := []ProspectCandidate{{
		StoreName: "Gold Shop TX", Domain: "goldshop.com", Website: "https://www.goldshop.com/contact", DiscoverySource: "serper",
	}}
	merged := MergeProspectCandidates(places, serper)
	if len(merged) != 1 {
		t.Fatalf("expected 1 merged, got %d", len(merged))
	}
	if merged[0].DiscoverySource != "both" {
		t.Fatalf("expected both source, got %s", merged[0].DiscoverySource)
	}
}

func TestMeetsProspectThreshold(t *testing.T) {
	if !MeetsProspectThreshold(7, 8, 7, 7) {
		t.Fatal("should meet threshold")
	}
	if MeetsProspectThreshold(6, 9, 7, 7) {
		t.Fatal("should not meet threshold")
	}
}

func TestProspectScoresToContactScore(t *testing.T) {
	if models.ProspectScoresToContactScore(8, 9) != 85 {
		t.Fatalf("unexpected score mapping")
	}
}
