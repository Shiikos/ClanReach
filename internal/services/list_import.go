package services

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"github.com/xuri/excelize/v2"
)

// 名单导入：认出哪列是邮箱、哪列是名字；没有表头时把猜测交给用户确认。

// 每一列可以是什么。
const (
	ColEmail   = "email"
	ColName    = "name"
	ColStore   = "store"
	ColCountry = "country"
	ColWebsite = "website"
	ColState   = "state"
	ColCCEmail = "cc_email"
	ColCCName  = "cc_name"
	ColSkip    = "skip"
)

type ImportColumn struct {
	Index  int    `json:"index"`
	Header string `json:"header"`
	Guess  string `json:"guess"`
	Note   string `json:"note"`
	Unsure bool   `json:"unsure"`
}

type ImportOptions struct {
	// Mapping 是用户确认过的每列含义，长度和列数一致；为空时自动认。
	Mapping []string
	// HasHeader 用户指定第一行是不是表头；nil 时自动判断。
	HasHeader *bool
}

type ImportResult struct {
	HasHeader bool           `json:"has_header"`
	Columns   []ImportColumn `json:"columns"`
	Sample    [][]string     `json:"sample"`
	RowCount  int            `json:"row_count"`
	// NeedsConfirm 为 true 时表示没有表头，前端要请用户确认列的含义。
	NeedsConfirm bool         `json:"needs_confirm"`
	Contacts     []ContactRow `json:"-"`
	Duplicates   int          `json:"duplicates"`
	Invalid      []string     `json:"invalid"`
	// NameAsStore 是名字列里看起来像店名、已改当店名用的行数。
	NameAsStore int `json:"name_as_store"`
	// CCCount 是名单里分好的抄送人数。
	CCCount int `json:"cc_count"`
}

var headerAliases = map[string]string{
	"email": ColEmail, "e-mail": ColEmail, "mail": ColEmail, "邮箱": ColEmail, "email address": ColEmail, "电子邮件": ColEmail, "邮件": ColEmail, "emails": ColEmail,
	"name": ColName, "first name": ColName, "firstname": ColName, "contact": ColName, "contact name": ColName, "姓名": ColName, "名字": ColName, "联系人": ColName,
	"manager name": ColName, "负责人": ColName, "负责人姓名": ColName, "owner": ColName,
	"store name": ColStore, "store": ColStore, "shop": ColStore, "company": ColStore, "company name": ColStore, "店名": ColStore, "店铺": ColStore, "公司": ColStore, "business": ColStore,
	"country": ColCountry, "国家": ColCountry,
	"website": ColWebsite, "web": ColWebsite, "url": ColWebsite, "site": ColWebsite, "官网": ColWebsite, "网站": ColWebsite, "domain": ColWebsite,
	"to email": ColEmail, "to": ColEmail, "to e-mail": ColEmail, "收件人": ColEmail, "收件人邮箱": ColEmail,
	"to name": ColName, "收件人名字": ColName, "收件人姓名": ColName,
	"cc email": ColCCEmail, "cc": ColCCEmail, "cc e-mail": ColCCEmail, "抄送": ColCCEmail, "抄送邮箱": ColCCEmail,
	"cc name": ColCCName, "抄送名字": ColCCName, "抄送人": ColCCName, "抄送姓名": ColCCName,
	"state": ColState, "city": ColState, "州": ColState, "省": ColState, "城市": ColState, "province": ColState,
}

// ColumnLabel 是每种列含义的中文名。
func ColumnLabel(k string) string {
	switch k {
	case ColEmail:
		return "邮箱 email"
	case ColName:
		return "名字 name"
	case ColStore:
		return "店名"
	case ColCountry:
		return "国家"
	case ColWebsite:
		return "网站"
	case ColState:
		return "城市 / 州"
	case ColCCEmail:
		return "抄送邮箱 CC Email"
	case ColCCName:
		return "抄送名字 CC Name"
	}
	return "不用这一列"
}

// ReadTable 读出 Excel 或 CSV 的第一个工作表。
func ReadTable(path string) ([][]string, error) {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".csv", ".txt", ".tsv":
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
		delim := ','
		first := string(raw)
		if i := strings.IndexByte(first, '\n'); i > 0 {
			first = first[:i]
		}
		if strings.Count(first, "\t") > strings.Count(first, ",") {
			delim = '\t'
		} else if strings.Count(first, ";") > strings.Count(first, ",") {
			delim = ';'
		}
		r := csv.NewReader(bytes.NewReader(raw))
		r.Comma = delim
		r.FieldsPerRecord = -1
		r.LazyQuotes = true
		rows, err := r.ReadAll()
		if err != nil {
			return nil, fmt.Errorf("读取 CSV 失败: %w", err)
		}
		return trimRows(rows), nil
	default:
		f, err := excelize.OpenFile(path)
		if err != nil {
			return nil, fmt.Errorf("打不开这个文件，请用 .xlsx 或 .csv: %w", err)
		}
		defer f.Close()
		sheets := f.GetSheetList()
		if len(sheets) == 0 {
			return nil, fmt.Errorf("表格里没有工作表")
		}
		rows, err := f.GetRows(sheets[0])
		if err != nil {
			return nil, fmt.Errorf("读取工作表失败: %w", err)
		}
		return trimRows(rows), nil
	}
}

// TableFromText 把粘贴的一堆邮箱（可带名字）变成一列一行的表。
func TableFromText(text string) [][]string {
	var rows [][]string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		emails := emailInTextRegex.FindAllString(line, -1)
		if len(emails) == 0 {
			rows = append(rows, []string{line})
			continue
		}
		rest := line
		for _, e := range emails {
			rest = strings.ReplaceAll(rest, e, " ")
		}
		rest = strings.Trim(strings.TrimSpace(rest), "<>,;\"'()")
		for _, e := range emails {
			rows = append(rows, []string{e, strings.TrimSpace(rest)})
		}
	}
	return rows
}

func trimRows(rows [][]string) [][]string {
	out := rows[:0]
	for _, r := range rows {
		empty := true
		for i := range r {
			r[i] = strings.TrimSpace(r[i])
			if r[i] != "" {
				empty = false
			}
		}
		if !empty {
			out = append(out, r)
		}
	}
	return out
}

// AnalyzeTable 认列、去重、挑出格式错的邮箱。
func AnalyzeTable(rows [][]string, opt ImportOptions) (*ImportResult, error) {
	if len(rows) == 0 {
		return nil, fmt.Errorf("表格是空的")
	}
	ncol := 0
	for _, r := range rows {
		if len(r) > ncol {
			ncol = len(r)
		}
	}
	res := &ImportResult{}

	// 表头：第一行有认识的列名，或者第一行没有邮箱而第二行有。
	headerMap := make([]string, ncol)
	known := 0
	for i := 0; i < ncol && i < len(rows[0]); i++ {
		if k, ok := headerAliases[strings.ToLower(strings.TrimSpace(rows[0][i]))]; ok {
			headerMap[i] = k
			known++
		}
	}
	hasHeader := known > 0
	if !hasHeader && len(rows) > 1 && countEmails(rows[0]) == 0 && countEmails(rows[1]) > 0 {
		hasHeader = true
	}
	if opt.HasHeader != nil {
		hasHeader = *opt.HasHeader
	}
	res.HasHeader = hasHeader
	data := rows
	if hasHeader {
		data = rows[1:]
	}
	res.RowCount = len(data)

	// 按内容猜每一列。
	cols := make([]ImportColumn, ncol)
	for i := 0; i < ncol; i++ {
		col := ImportColumn{Index: i}
		if hasHeader && i < len(rows[0]) {
			col.Header = rows[0][i]
		}
		g, note, unsure := guessColumn(data, i)
		if hasHeader && headerMap[i] != "" {
			g, note, unsure = headerMap[i], "按表头", false
		}
		col.Guess, col.Note, col.Unsure = g, note, unsure
		cols[i] = col
	}
	// 表头是 CC Email 后面紧跟着的、没有表头但装着邮箱的列，也算抄送。
	if hasHeader {
		for i := 1; i < ncol; i++ {
			if strings.TrimSpace(cols[i].Header) == "" && cols[i].Guess == ColEmail && (cols[i-1].Guess == ColCCEmail) {
				cols[i].Guess, cols[i].Note, cols[i].Unsure = ColCCEmail, "跟在抄送后面", false
			}
		}
	}
	// 只留一列 TO 邮箱、一列名字：取最像的那列；多出来的邮箱列当抄送，请用户确认。
	dedupeEmailCols(cols)
	dedupeGuess(cols, ColName)
	if len(opt.Mapping) > 0 {
		for i := range cols {
			if i < len(opt.Mapping) && opt.Mapping[i] != "" {
				cols[i].Guess = opt.Mapping[i]
				cols[i].Unsure = false
				cols[i].Note = "你选的"
			}
		}
	}
	res.Columns = cols
	for i := 0; i < len(data) && i < 5; i++ {
		res.Sample = append(res.Sample, padRow(data[i], ncol))
	}
	res.NeedsConfirm = !hasHeader && len(opt.Mapping) == 0

	idx := func(k string) int {
		for _, c := range cols {
			if c.Guess == k {
				return c.Index
			}
		}
		return -1
	}
	emailCol := idx(ColEmail)
	if emailCol < 0 {
		return res, fmt.Errorf("没认出哪一列是邮箱，请在下拉框里选一下")
	}
	get := func(r []string, k string) string {
		i := idx(k)
		if i < 0 || i >= len(r) {
			return ""
		}
		return strings.TrimSpace(r[i])
	}
	var ccEmailCols, ccNameCols []int
	for _, c := range cols {
		switch c.Guess {
		case ColCCEmail:
			ccEmailCols = append(ccEmailCols, c.Index)
		case ColCCName:
			ccNameCols = append(ccNameCols, c.Index)
		}
	}
	cell := func(r []string, i int) string {
		if i < 0 || i >= len(r) {
			return ""
		}
		return strings.TrimSpace(r[i])
	}
	seen := map[string]bool{}
	for _, r := range data {
		raw := get(r, ColEmail)
		if raw == "" {
			continue
		}
		emails := SplitEmails(raw)
		if len(emails) == 0 {
			res.Invalid = append(res.Invalid, raw)
			continue
		}
		name := get(r, ColName)
		store := get(r, ColStore)
		if name != "" && LooksLikeStoreName(name) {
			if store == "" {
				store = name
			}
			name = ""
			res.NameAsStore++
		}
		ccAttached := false
		for _, e := range emails {
			if !IsPlausibleEmail(e) {
				res.Invalid = append(res.Invalid, e)
				continue
			}
			if seen[e] {
				res.Duplicates++
				continue
			}
			seen[e] = true
			row := ContactRow{
				Email: e, Name: name, ManagerName: name, StoreName: store,
				Country: get(r, ColCountry), Website: get(r, ColWebsite), State: get(r, ColState),
			}
			// 抄送：第 k 个抄送邮箱列配第 k 个抄送名字列；名字可以空。只挂在这一行第一个 TO 上。
			if !ccAttached {
				ccAttached = true
				for k, ci := range ccEmailCols {
					ccName := ""
					if k < len(ccNameCols) {
						ccName = cell(r, ccNameCols[k])
					}
					raw := cell(r, ci)
					ces := SplitEmails(raw)
					if raw != "" && len(ces) == 0 {
						res.Invalid = append(res.Invalid, raw)
					}
					for j, ce := range ces {
						if !IsPlausibleEmail(ce) {
							res.Invalid = append(res.Invalid, ce)
							continue
						}
						if seen[ce] {
							res.Duplicates++
							continue
						}
						seen[ce] = true
						n := ccName
						if j > 0 {
							n = ""
						}
						row.CC = append(row.CC, CCPerson{Email: ce, Name: n})
						res.CCCount++
					}
				}
			}
			res.Contacts = append(res.Contacts, row)
		}
	}
	return res, nil
}

// dedupeEmailCols 只留第一列当 TO 邮箱，后面的邮箱列当抄送（没有表头时请用户确认）。
func dedupeEmailCols(cols []ImportColumn) {
	first := true
	for i := range cols {
		if cols[i].Guess != ColEmail {
			continue
		}
		if first {
			first = false
			continue
		}
		cols[i].Guess = ColCCEmail
		cols[i].Note = "第二个邮箱列，当抄送"
		cols[i].Unsure = true
	}
}

func padRow(r []string, n int) []string {
	out := make([]string, n)
	copy(out, r)
	return out
}

func countEmails(r []string) int {
	n := 0
	for _, c := range r {
		if emailInTextRegex.MatchString(c) {
			n++
		}
	}
	return n
}

func dedupeGuess(cols []ImportColumn, k string) {
	first := true
	for i := range cols {
		if cols[i].Guess != k {
			continue
		}
		if first {
			first = false
			continue
		}
		cols[i].Guess = ColSkip
		cols[i].Note = "和前面一列重复"
	}
}

var (
	websiteRe   = regexp.MustCompile(`(?i)^(https?://)?(www\.)?[a-z0-9-]+(\.[a-z0-9-]+)+(/\S*)?$`)
	storeWordRe = regexp.MustCompile(`(?i)\b(jewel\w*|jewelry|jewellery|gems?|diamonds?|gold|silver|boutique|store|shop|co\.?|company|inc\.?|llc|ltd\.?|gmbh|srl|s\.r\.l\.|corp\w*|group|studio|gallery|designs?|collection|wholesale|trading|juwelier\w*|gioiell\w*|bijout\w*|joyer\w*|& sons)\b`)
)

// LooksLikeStoreName 判断一个「名字」其实是店名（比如 "Sample Jewels"）。
func LooksLikeStoreName(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	if storeWordRe.MatchString(s) {
		return true
	}
	return len(strings.Fields(s)) > 3
}

func looksLikePersonName(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || strings.ContainsAny(s, "@/:0123456789") || LooksLikeStoreName(s) {
		return false
	}
	w := strings.Fields(s)
	if len(w) == 0 || len(w) > 3 {
		return false
	}
	for _, r := range s {
		if !(unicode.IsLetter(r) || r == ' ' || r == '-' || r == '\'' || r == '.') {
			return false
		}
	}
	return true
}

func guessColumn(data [][]string, i int) (string, string, bool) {
	var total, email, web, person, store, country int
	for j, r := range data {
		if j >= 200 {
			break
		}
		if i >= len(r) || r[i] == "" {
			continue
		}
		v := r[i]
		total++
		switch {
		case emailInTextRegex.MatchString(v):
			email++
		case websiteRe.MatchString(v):
			web++
		case isCountry(v):
			country++
		case looksLikePersonName(v):
			person++
		case LooksLikeStoreName(v):
			store++
		}
	}
	if total == 0 {
		return ColSkip, "这一列是空的", false
	}
	pct := func(n int) int { return n * 100 / total }
	switch {
	case pct(email) >= 60:
		return ColEmail, fmt.Sprintf("%d%% 像邮箱", pct(email)), false
	case pct(web) >= 60:
		return ColWebsite, "像网址", false
	case pct(country) >= 60:
		return ColCountry, "像国家名", false
	case pct(person) >= 70 && store == 0:
		return ColName, "像人名", false
	case pct(person)+pct(store) >= 60 && person >= store:
		return ColName, "大多像人名，有些像店名，请确认", true
	case pct(store) >= 50:
		return ColStore, "像店名", true
	}
	return ColSkip, "看不出是什么", false
}

var countryNames = map[string]bool{}

func init() {
	for _, c := range strings.Split("us,usa,united states,america,uk,united kingdom,england,gb,great britain,canada,ca,australia,au,new zealand,nz,germany,de,deutschland,france,fr,italy,it,italia,spain,es,españa,netherlands,nl,belgium,be,switzerland,ch,austria,at,sweden,se,norway,no,denmark,dk,finland,fi,ireland,ie,portugal,pt,poland,pl,greece,gr,japan,jp,singapore,sg,hong kong,hk,uae,united arab emirates,south africa,za,mexico,mx,brazil,br,israel,il,美国,英国,加拿大,澳大利亚,澳洲,新西兰,德国,法国,意大利,西班牙,荷兰,比利时,瑞士,奥地利,瑞典,挪威,丹麦,芬兰,爱尔兰,葡萄牙,波兰,希腊,日本,新加坡,香港,阿联酋,南非,墨西哥,巴西,以色列", ",") {
		countryNames[c] = true
	}
}

func isCountry(v string) bool { return countryNames[strings.ToLower(strings.TrimSpace(v))] }

var roleLocals = map[string]bool{
	"info": true, "sales": true, "contact": true, "hello": true, "office": true, "admin": true, "support": true, "service": true,
	"customerservice": true, "enquiries": true, "inquiries": true, "enquiry": true, "orders": true, "shop": true, "store": true, "team": true, "mail": true, "general": true,
}

// IsRoleAddress 判断是不是 info@、sales@ 这类公共邮箱（老板可能看不到）。
func IsRoleAddress(email string) bool {
	at := strings.IndexByte(email, '@')
	if at <= 0 {
		return false
	}
	return roleLocals[strings.ToLower(email[:at])]
}
