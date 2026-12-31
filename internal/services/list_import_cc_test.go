package services

import "testing"

func TestAnalyzeTableTOAndCCColumns(t *testing.T) {
	rows := [][]string{
		{"Store", "TO Name", "TO Email", "CC Name", "CC Email", ""},
		{"Gold Shop", "Anna Lee", "anna@goldshop.com", "Bob", "bob@hotmail.com", "carl@goldshop.com"},
		{"Silver Co", "", "info@silverco.com", "", "", ""},
	}
	res, err := AnalyzeTable(rows, ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Contacts) != 2 {
		t.Fatalf("want 2 stores, got %d", len(res.Contacts))
	}
	g := res.Contacts[0]
	if g.Email != "anna@goldshop.com" || g.Name != "Anna Lee" {
		t.Fatalf("TO wrong: %+v", g)
	}
	if len(g.CC) != 2 || g.CC[0].Email != "bob@hotmail.com" || g.CC[0].Name != "Bob" || g.CC[1].Email != "carl@goldshop.com" || g.CC[1].Name != "" {
		t.Fatalf("CC wrong: %+v", g.CC)
	}
	if len(res.Contacts[1].CC) != 0 || res.CCCount != 2 {
		t.Fatalf("second store / count wrong: %+v %d", res.Contacts[1].CC, res.CCCount)
	}
}
