package services

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/xuri/excelize/v2"
)

func TestParseCustomerExcelStateCountry(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "customers.xlsx")

	f := excelize.NewFile()
	sheet := "Sheet1"
	headers := []string{"email", "store_name", "address", "state", "zip_code", "country", "score"}
	for i, h := range headers {
		cell, _ := excelize.CoordinatesToCellName(i+1, 1)
		_ = f.SetCellValue(sheet, cell, h)
	}
	row := []interface{}{"user@test.com", "Shop", "1 Road", "California", "90001", "US", "75"}
	for i, v := range row {
		cell, _ := excelize.CoordinatesToCellName(i+1, 2)
		_ = f.SetCellValue(sheet, cell, v)
	}
	if err := f.SaveAs(path); err != nil {
		t.Fatal(err)
	}
	f.Close()

	rows, err := ParseCustomerExcel(path)
	if err != nil {
		t.Fatalf("ParseCustomerExcel: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}
	c := rows[0].Customer
	if c.State != "California" || c.Country != "US" || c.ZipCode != "90001" {
		t.Fatalf("unexpected customer: %+v", c)
	}
	if !rows[0].ScoreSet || rows[0].ScoreValue != 75 {
		t.Fatalf("expected score 75 set, got %+v", rows[0])
	}
}

func TestExportCustomersExcel(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.xlsx")

	data, err := ExportCustomersExcel(nil)
	if err != nil {
		t.Fatalf("ExportCustomersExcel: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("expected non-empty xlsx")
	}

	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	f, err := excelize.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	val, _ := f.GetCellValue("Sheet1", "A1")
	if val != "email" {
		t.Fatalf("expected header email, got %q", val)
	}
}

func TestParseCustomerExcelMultipleEmails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "multi.xlsx")

	f := excelize.NewFile()
	sheet := "Sheet1"
	headers := []string{"email", "store_name", "website"}
	for i, h := range headers {
		cell, _ := excelize.CoordinatesToCellName(i+1, 1)
		_ = f.SetCellValue(sheet, cell, h)
	}
	_ = f.SetCellValue(sheet, "A2", "a@shop.com, b@shop.com")
	_ = f.SetCellValue(sheet, "B2", "Multi Shop")
	_ = f.SetCellValue(sheet, "C2", "https://multi-shop.com")
	if err := f.SaveAs(path); err != nil {
		t.Fatal(err)
	}
	f.Close()

	rows, err := ParseCustomerExcel(path)
	if err != nil {
		t.Fatalf("ParseCustomerExcel: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(rows))
	}
	if rows[0].AccountKey != "__import_row_2" || rows[1].AccountKey != "__import_row_2" {
		t.Fatalf("expected shared import row key, got %q and %q", rows[0].AccountKey, rows[1].AccountKey)
	}
	if rows[0].Customer.StoreName != "Multi Shop" || rows[1].Customer.StoreName != "Multi Shop" {
		t.Fatalf("unexpected store names: %+v, %+v", rows[0].Customer, rows[1].Customer)
	}
	emails := map[string]bool{rows[0].Customer.Email: true, rows[1].Customer.Email: true}
	if !emails["a@shop.com"] || !emails["b@shop.com"] {
		t.Fatalf("unexpected emails: %v", emails)
	}
}
