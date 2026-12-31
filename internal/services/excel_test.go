package services

import (
	"path/filepath"
	"testing"

	"github.com/xuri/excelize/v2"
)

func TestParseExcelMultipleEmails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "recipients.xlsx")

	f := excelize.NewFile()
	sheet := "Sheet1"
	headers := []string{"email", "name", "store name"}
	for i, h := range headers {
		cell, _ := excelize.CoordinatesToCellName(i+1, 1)
		_ = f.SetCellValue(sheet, cell, h)
	}
	_ = f.SetCellValue(sheet, "A2", "one@test.com; two@test.com")
	_ = f.SetCellValue(sheet, "B2", "Team")
	_ = f.SetCellValue(sheet, "C2", "Acme")
	if err := f.SaveAs(path); err != nil {
		t.Fatal(err)
	}
	f.Close()

	contacts, err := ParseExcel(path)
	if err != nil {
		t.Fatalf("ParseExcel: %v", err)
	}
	if len(contacts) != 2 {
		t.Fatalf("expected 2 contacts, got %d", len(contacts))
	}
	emails := map[string]bool{contacts[0].Email: true, contacts[1].Email: true}
	if !emails["one@test.com"] || !emails["two@test.com"] {
		t.Fatalf("unexpected emails: %v", emails)
	}
	if contacts[0].StoreName != "Acme" || contacts[1].StoreName != "Acme" {
		t.Fatalf("expected shared store name Acme, got %q and %q", contacts[0].StoreName, contacts[1].StoreName)
	}
}
