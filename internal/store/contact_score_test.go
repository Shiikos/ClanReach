package store

import (
	"testing"

	"clanreach/internal/models"
)

func TestSetContactAIScoresPersistsFitWorthSummary(t *testing.T) {
	st := newCustomerTestStore(t)
	aid, err := st.CreateAccount(&models.Account{DisplayName: "AI Score Shop"})
	if err != nil {
		t.Fatal(err)
	}
	cid, err := st.CreateContact(&models.Contact{AccountID: aid, Email: "ai-score@test.com", Score: 50})
	if err != nil {
		t.Fatal(err)
	}

	if err := st.SetContactAIScores(cid, 75, 8, 7, "独立站珠宝零售，调性匹配"); err != nil {
		t.Fatal(err)
	}

	got, err := st.GetContactByID(cid)
	if err != nil {
		t.Fatal(err)
	}
	if got.Score != 75 || got.FitScore != 8 || got.WorthScore != 7 {
		t.Fatalf("unexpected scores: %+v", got)
	}
	if got.AISummary != "独立站珠宝零售，调性匹配" {
		t.Fatalf("unexpected summary: %q", got.AISummary)
	}

	cust, err := st.GetCustomerByID(cid)
	if err != nil {
		t.Fatal(err)
	}
	if cust.FitScore != 8 || cust.WorthScore != 7 || cust.AISummary != got.AISummary {
		t.Fatalf("customer view missing AI scores: %+v", cust)
	}
}

func TestListAccountRowsExposesPrimaryAIScores(t *testing.T) {
	st := newCustomerTestStore(t)
	aid, err := st.CreateAccount(&models.Account{DisplayName: "List Score Shop"})
	if err != nil {
		t.Fatal(err)
	}
	cid, err := st.CreateContact(&models.Contact{AccountID: aid, Email: "list-score@test.com", Score: 50})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetContactAIScores(cid, 80, 9, 7, "摘要"); err != nil {
		t.Fatal(err)
	}

	rows, err := st.ListAccountRowsFiltered("", "List Score")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}
	if rows[0].FitScore != 9 || rows[0].WorthScore != 7 || rows[0].AISummary != "摘要" {
		t.Fatalf("list row missing AI scores: %+v", rows[0])
	}
	if rows[0].TopScore != 80 {
		t.Fatalf("expected top score 80, got %d", rows[0].TopScore)
	}
}
