package services

import (
	"clanreach/internal/models"

	"fmt"
	"strings"

	"github.com/xuri/excelize/v2"
)

type ContactRow struct {
	Email       string
	Name        string
	StoreName   string
	Website     string
	ManagerName string
	Address     string
	State       string
	ZipCode     string
	Country     string
	// CC 是同一家店要抄送的人（名单里分好的 CC 列）。
	CC []CCPerson
}

// CCPerson 是一个抄送人。
type CCPerson = models.CCPerson

func ParseExcel(path string) ([]ContactRow, error) {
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

	emailCol, nameCol := -1, -1
	storeNameCol, websiteCol, managerNameCol, addressCol, stateCol, zipCodeCol, countryCol := -1, -1, -1, -1, -1, -1, -1

	for i, h := range rows[0] {
		switch strings.ToLower(strings.TrimSpace(h)) {
		case "email", "邮箱", "e-mail":
			emailCol = i
		case "name", "姓名", "名字":
			nameCol = i
		case "store name", "店名", "店铺", "公司":
			storeNameCol = i
		case "website", "官网", "网站":
			websiteCol = i
		case "manager name", "负责人姓名", "负责人":
			managerNameCol = i
		case "address", "地址", "联系地址":
			addressCol = i
		case "state", "州", "省", "province":
			stateCol = i
		case "zip code", "zip", "邮编", "邮政编码":
			zipCodeCol = i
		case "country", "国家":
			countryCol = i
		}
	}
	if emailCol < 0 {
		return nil, fmt.Errorf("未找到 email 列，表头需包含 email 或 邮箱")
	}

	var contacts []ContactRow
	for rowIdx, row := range rows[1:] {
		if emailCol >= len(row) {
			continue
		}
		rawEmail := strings.TrimSpace(row[emailCol])
		if rawEmail == "" {
			continue
		}

		getColVal := func(colIdx int) string {
			if colIdx >= 0 && colIdx < len(row) {
				return strings.TrimSpace(row[colIdx])
			}
			return ""
		}

		name := getColVal(nameCol)
		storeName := getColVal(storeNameCol)
		website := getColVal(websiteCol)
		managerName := getColVal(managerNameCol)
		address := getColVal(addressCol)
		state := getColVal(stateCol)
		zipCode := getColVal(zipCodeCol)
		country := getColVal(countryCol)

		emails := SplitEmails(rawEmail)
		if len(emails) == 0 {
			return nil, fmt.Errorf("第 %d 行未解析到有效邮箱: %s", rowIdx+2, rawEmail)
		}

		for _, email := range emails {
			contacts = append(contacts, ContactRow{
				Email:       email,
				Name:        name,
				StoreName:   storeName,
				Website:     website,
				ManagerName: managerName,
				Address:     address,
				State:       state,
				ZipCode:     zipCode,
				Country:     country,
			})
		}
	}
	if len(contacts) == 0 {
		return nil, fmt.Errorf("未解析到有效收件人")
	}
	return contacts, nil
}
