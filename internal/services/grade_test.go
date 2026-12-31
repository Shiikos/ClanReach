package services

import (
	"errors"
	"testing"

	"clanreach/internal/models"
)

func TestHasGradeEvidence(t *testing.T) {
	cust := models.Customer{StoreName: "Tov Jewelers", Website: "http://tovjewelers.test"}
	for name, c := range map[string]struct {
		in   CustomerResearchInput
		want bool
	}{
		"什么都没有":   {CustomerResearchInput{}, false},
		"官网打开了":   {CustomerResearchInput{WebsiteText: "rings"}, true},
		"有调研报告":   {CustomerResearchInput{SavedReport: "x"}, true},
		"搜到的是别家":  {CustomerResearchInput{SearchResults: []SearchResult{{Title: "Other shop"}}}, false},
		"搜到的提到店名": {CustomerResearchInput{SearchResults: []SearchResult{{Title: "TOV JEWELERS Miami"}}}, true},
		"搜到的是官网":  {CustomerResearchInput{SearchResults: []SearchResult{{Link: "https://tovjewelers.test/x"}}}, true},
	} {
		c.in.Customer = cust
		if got := hasGradeEvidence(c.in); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestGradeStoreFailsWithoutInfo(t *testing.T) {
	// 品牌官网也指到打不开的本机地址，测试不联网。
	opts := CustomerResearchOptions{BrandURL: "http://127.0.0.1:1/"}
	if _, err := GradeStore(models.Customer{StoreName: "X", Website: "http://127.0.0.1:1"}, "", opts, &DeepSeekClient{}, false); !errors.Is(err, ErrGradeSiteDown) {
		t.Fatal(err)
	}
	if _, err := GradeStore(models.Customer{StoreName: "X", Email: "x@gmail.com"}, "", opts, &DeepSeekClient{}, false); !errors.Is(err, ErrGradeNoInfo) {
		t.Fatal(err)
	}
}
