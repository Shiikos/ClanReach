package services

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"

	"clanreach/internal/models"

	"github.com/xuri/excelize/v2"
)

type CustomerImportRow struct {
	Customer   models.Customer
	ScoreSet   bool
	ScoreValue int
	AccountKey string
	RowNum     int
}

// ParseCustomerExcel parses a customer import spreadsheet.
func ParseCustomerExcel(path string) ([]CustomerImportRow, error) {
	f, err := excelize.OpenFile(path)
	if err != nil {
		return nil, fmt.Errorf("打开 Excel 失败: %w", err)
	}
	defer f.Close()

	sheets := f.GetSheetList()
	if len(sheets) == 0 {
		return nil, fmt.Errorf("Excel 文件没有工作表")
	}

	rows, err := f.GetRows(sheets[0])
	if err != nil {
		return nil, fmt.Errorf("读取工作表失败: %w", err)
	}
	if len(rows) < 2 {
		return nil, fmt.Errorf("Excel 至少需要表头行和一行数据")
	}

	cols := map[string]int{}
	for i, h := range rows[0] {
		key := strings.ToLower(strings.TrimSpace(h))
		cols[key] = i
	}

	colIndex := func(keys ...string) int {
		for _, k := range keys {
			if idx, ok := cols[k]; ok {
				return idx
			}
		}
		return -1
	}

	emailCol := colIndex("email", "邮箱", "e-mail")
	if emailCol < 0 {
		return nil, fmt.Errorf("未找到 email 列，表头需包含 email 或 邮箱")
	}

	storeNameCol := colIndex("store_name", "store name", "店名", "店铺", "公司")
	websiteCol := colIndex("website", "官网", "网站")
	phoneCol := colIndex("phone", "电话")
	managerCol := colIndex("manager_name", "manager name", "负责人", "负责人姓名")
	addressCol := colIndex("address", "地址", "联系地址")
	stateCol := colIndex("state", "州", "省", "province")
	zipCol := colIndex("zip_code", "zip code", "zip", "邮编", "邮政编码")
	countryCol := colIndex("country", "国家")
	scoreCol := colIndex("score", "意向分", "分数")
	accountKeyCol := colIndex("account_key", "店铺编号", "account key", "店铺id")

	getVal := func(row []string, col int) string {
		if col >= 0 && col < len(row) {
			return strings.TrimSpace(row[col])
		}
		return ""
	}

	var result []CustomerImportRow
	for rowIdx, row := range rows[1:] {
		rawEmail := getVal(row, emailCol)
		if rawEmail == "" {
			continue
		}
		emails := SplitEmails(rawEmail)
		if len(emails) == 0 {
			return nil, fmt.Errorf("第 %d 行未解析到有效邮箱: %s", rowIdx+2, rawEmail)
		}

		accountKey := getVal(row, accountKeyCol)
		if accountKey == "" && len(emails) > 1 {
			accountKey = fmt.Sprintf("__import_row_%d", rowIdx+2)
		}

		for _, email := range emails {
			importRow := CustomerImportRow{
				RowNum: rowIdx + 2,
				Customer: models.Customer{
					Email:       email,
					StoreName:   getVal(row, storeNameCol),
					Website:     getVal(row, websiteCol),
					Phone:       getVal(row, phoneCol),
					ManagerName: getVal(row, managerCol),
					Address:     getVal(row, addressCol),
					State:       getVal(row, stateCol),
					ZipCode:     getVal(row, zipCol),
					Country:     getVal(row, countryCol),
				},
				AccountKey: accountKey,
			}

			if scoreCol >= 0 {
				scoreStr := getVal(row, scoreCol)
				if scoreStr != "" {
					score, err := strconv.Atoi(scoreStr)
					if err != nil {
						return nil, fmt.Errorf("第 %d 行意向分无效: %s", rowIdx+2, scoreStr)
					}
					importRow.ScoreSet = true
					importRow.ScoreValue = score
				}
			}

			result = append(result, importRow)
		}
	}
	if len(result) == 0 {
		return nil, fmt.Errorf("未解析到有效客户")
	}
	return result, nil
}

// ExportCustomersExcel builds an xlsx file for download.
func ExportCustomersExcel(customers []models.Customer) ([]byte, error) {
	f := excelize.NewFile()
	defer f.Close()

	sheet := "Sheet1"
	headers := []string{
		"email", "store_name", "website", "phone", "manager_name",
		"address", "state", "zip_code", "country", "account_key", "score", "created_at", "updated_at",
	}
	for i, h := range headers {
		cell, _ := excelize.CoordinatesToCellName(i+1, 1)
		_ = f.SetCellValue(sheet, cell, h)
	}

	loc := ScheduleLocation()
	for i, c := range customers {
		row := i + 2
		vals := []interface{}{
			c.Email, c.StoreName, c.Website, c.Phone, c.ManagerName,
			c.Address, c.State, c.ZipCode, c.Country, c.AccountKey, c.Score,
			c.CreatedAt.In(loc).Format("2006-01-02 15:04:05"),
			c.UpdatedAt.In(loc).Format("2006-01-02 15:04:05"),
		}
		for j, v := range vals {
			cell, _ := excelize.CoordinatesToCellName(j+1, row)
			_ = f.SetCellValue(sheet, cell, v)
		}
	}

	var buf bytes.Buffer
	if err := f.Write(&buf); err != nil {
		return nil, fmt.Errorf("生成 Excel 失败: %w", err)
	}
	return buf.Bytes(), nil
}
