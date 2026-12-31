package handlers

import (
	"clanreach/internal/store"
	"fmt"
	"net/http"
	"strings"
	"time"

	"clanreach/internal/models"
	"clanreach/internal/services"

	"github.com/gin-gonic/gin"
)

type recipientPreviewRow struct {
	Email       string            `json:"email"`
	Matched     bool              `json:"matched"`
	StoreName   string            `json:"store_name"`
	ManagerName string            `json:"manager_name"`
	Greeting    string            `json:"greeting"`
	Country     string            `json:"country"`
	Tag         string            `json:"tag"`
	TagClass    string            `json:"tag_class"`
	STOHour     int               `json:"sto_hour"`
	SampleCount int               `json:"sample_count"`
	IsDefault   bool              `json:"is_default"`
	Dealer      bool              `json:"dealer"`
	CC          []models.CCPerson `json:"cc"`
	// Known 说明这家店已经在客户库里，以及以前的往来，例如「库里已有 · 回复过」。新店为空。
	Known string `json:"known"`
}

// listImport 是一次名单整理的结果：可以发的人，以及跳过了哪些、为什么。
type listImport struct {
	Analysis  *services.ImportResult
	Contacts  []models.Customer
	Matched   int
	Unsub     []string
	Bounced   []string
	Role      int
	Enriched  int
	CCSkipped int
	// Sorted 表示已按以前的回复率把更可能回复的店排在前面。
	Sorted bool
	// NoMX 是域名收不了信的地址；Promoted 是 TO 发不了、由抄送人顶上的店数。
	NoMX     []string
	Promoted int
	// Dealers 是老客户（已经在卖我们货的店）的 TO 邮箱。
	Dealers map[string]bool
	// StoreMatched 是邮箱库里没有、但按官网 / 电话 / 公司域名对上库里某家店的人数。
	StoreMatched int
	// Known 按 TO 邮箱记下库里已有的店的说明；KnownStores、KnownReplied、KnownRecent 是对应的店数。
	Known                                  map[string]string
	KnownStores, KnownReplied, KnownRecent int
}

// readImportTable 从上传的 Excel/CSV 或粘贴的文字里读出表格。
func readImportTable(c *gin.Context) ([][]string, string, error) {
	if txt := strings.TrimSpace(c.PostForm("pasted")); txt != "" {
		return services.TableFromText(txt), "粘贴的名单", nil
	}
	file, err := c.FormFile("excel")
	if err != nil {
		return nil, "", fmt.Errorf("请上传 Excel / CSV 名单，或粘贴邮箱")
	}
	tmpPath, cleanup, err := services.SaveFormFile(file, "list")
	if err != nil {
		return nil, "", err
	}
	defer cleanup()
	rows, err := services.ReadTable(tmpPath)
	return rows, file.Filename, err
}

func importOptions(c *gin.Context) services.ImportOptions {
	var opt services.ImportOptions
	if strings.TrimSpace(c.PostForm("pasted")) != "" {
		// 粘贴的名单已经拆成「邮箱、名字」两列，不用再请用户确认。
		f := false
		opt.HasHeader = &f
		opt.Mapping = []string{services.ColEmail, services.ColName}
		return opt
	}
	if m := strings.TrimSpace(c.PostForm("mapping")); m != "" {
		opt.Mapping = strings.Split(m, ",")
	}
	switch c.PostForm("has_header") {
	case "1":
		t := true
		opt.HasHeader = &t
	case "0":
		f := false
		opt.HasHeader = &f
	}
	return opt
}

// buildListImport 认列、去重，再去掉退订过和以前退过信的地址，并用客户库补全店名。
func (h *Handler) buildListImport(rows [][]string, opt services.ImportOptions) (*listImport, error) {
	an, err := services.AnalyzeTable(rows, opt)
	out := &listImport{Analysis: an}
	if err != nil {
		return out, err
	}
	dnc, _ := h.store.DoNotContactSet()
	bounced, _ := h.store.BouncedEmailSet()
	dealers, _ := h.store.DealerEmailSet()
	out.Dealers = map[string]bool{}
	var all []string
	for _, row := range an.Contacts {
		all = append(all, row.Email)
		for _, p := range row.CC {
			all = append(all, p.Email)
		}
	}
	noMX := services.UndeliverableDomains(all, 15*time.Second)
	// why 说明这个地址为什么不能发；空表示能发。
	why := func(e string) string {
		switch {
		case dnc[e]:
			return "unsub"
		case bounced[e]:
			return "bounced"
		case noMX[services.EmailDomain(e)]:
			return "nomx"
		}
		return ""
	}
	for _, row := range an.Contacts {
		e := strings.ToLower(row.Email)
		var cc []models.CCPerson
		for _, p := range row.CC {
			pe := strings.ToLower(p.Email)
			if r := why(pe); r != "" {
				out.CCSkipped++
				if r == "nomx" {
					out.NoMX = append(out.NoMX, pe)
				}
				continue
			}
			cc = append(cc, p)
		}
		if r := why(e); r != "" {
			switch r {
			case "unsub":
				out.Unsub = append(out.Unsub, e)
			case "bounced":
				out.Bounced = append(out.Bounced, e)
			default:
				out.NoMX = append(out.NoMX, e)
			}
			if len(cc) == 0 {
				continue
			}
			// TO 发不了：第一个抄送人顶上当 TO。
			row.Email, row.Name, row.ManagerName = strings.ToLower(cc[0].Email), cc[0].Name, cc[0].Name
			cc = cc[1:]
			e = row.Email
			out.Promoted++
		}
		row.CC = nil
		cust, matched := enrichRecipientFromCRM(h.store, row)
		if !matched {
			// 邮箱库里没有：再看是不是库里某家店的新联系人。对上了就用库里的店铺信息补空缺，发信时也归到这家店，不新建。
			if acc, ok := h.store.FindStoreForCustomer(cust); ok {
				cust.AccountID = acc.ID
				cust.StoreName = pickNonEmpty(cust.StoreName, acc.DisplayName)
				cust.Website = pickNonEmpty(cust.Website, acc.Website)
				cust.Country = pickNonEmpty(cust.Country, acc.Country)
				cust.State = pickNonEmpty(cust.State, acc.State)
				cust.Address = pickNonEmpty(cust.Address, acc.Address)
				cust.ZipCode = pickNonEmpty(cust.ZipCode, acc.ZipCode)
				out.StoreMatched++
			}
		}
		cust.CC = cc
		if dealers[e] {
			out.Dealers[e] = true
		}
		if matched {
			out.Matched++
			if row.StoreName == "" && cust.StoreName != "" {
				out.Enriched++
			}
		}
		if services.IsRoleAddress(e) {
			out.Role++
		}
		out.Contacts = append(out.Contacts, cust)
	}
	out.Contacts = dedupeCustomersByEmail(out.Contacts)
	out.markKnown(h.store)
	out.Sorted, _ = h.sortByLikelyReply(out.Contacts)
	return out, nil
}

// PreviewRecipients 是写新一轮第 2 步：上传或粘贴名单后先整理一遍给用户看。
func (h *Handler) PreviewRecipients(c *gin.Context) {
	rows, fileName, err := readImportTable(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	li, err := h.buildListImport(rows, importOptions(c))
	an := li.Analysis
	resp := gin.H{"file": fileName}
	if an != nil {
		cols := make([]gin.H, 0, len(an.Columns))
		for _, col := range an.Columns {
			cols = append(cols, gin.H{"index": col.Index, "header": col.Header, "guess": col.Guess, "label": services.ColumnLabel(col.Guess), "note": col.Note, "unsure": col.Unsure})
		}
		resp["columns"] = cols
		resp["sample"] = an.Sample
		resp["has_header"] = an.HasHeader
		resp["row_count"] = an.RowCount
		resp["needs_confirm"] = an.NeedsConfirm
	}
	if err != nil {
		resp["error"] = err.Error()
		resp["needs_confirm"] = true
		c.JSON(http.StatusOK, resp)
		return
	}
	if an.NeedsConfirm {
		c.JSON(http.StatusOK, resp)
		return
	}

	list := make([]recipientPreviewRow, 0, len(li.Contacts))
	personalized := 0
	for i, cust := range li.Contacts {
		hour, samples, _ := h.store.GetSTOHourForEmail(cust.Email)
		if samples > 0 {
			personalized++
		}
		if i >= 300 {
			continue
		}
		greet := "Hi there,"
		if fn := services.FirstName(cust.ManagerName); fn != "" {
			greet = "Hi " + fn + ","
		}
		tag, cls := "可发送", "tag-ok"
		if services.IsRoleAddress(cust.Email) {
			tag, cls = "公共邮箱", "tag-warn"
		}
		list = append(list, recipientPreviewRow{
			Email: cust.Email, Matched: cust.ID > 0, StoreName: cust.StoreName, ManagerName: cust.ManagerName,
			Greeting: greet, Country: cust.Country, Tag: tag, TagClass: cls,
			STOHour: hour, SampleCount: samples, IsDefault: samples < services.STOMinOpens, CC: cust.CC,
			Dealer: li.Dealers[strings.ToLower(cust.Email)],
			Known:  li.Known[strings.ToLower(cust.Email)],
		})
	}
	// 同一个公司域名出现好几个邮箱，可能是同一家店：提醒一下，照发。
	byDomain := map[string]int{}
	for _, cust := range li.Contacts {
		if at := strings.LastIndex(cust.Email, "@"); at >= 0 {
			if d := strings.ToLower(cust.Email[at+1:]); !services.IsFreeMailDomain(d) {
				byDomain[d]++
			}
		}
	}
	sameStore := 0
	for _, n := range byDomain {
		if n > 1 {
			sameStore += n
		}
	}
	resp["same_store"] = sameStore
	invalid := append([]string{}, an.Invalid...)
	resp["recipients"] = list
	resp["total"] = len(li.Contacts)
	resp["matched_count"] = li.Matched
	resp["personalized_count"] = personalized
	resp["duplicates"] = an.Duplicates
	resp["invalid"] = append(invalid, li.Bounced...)
	resp["invalid_format"] = len(an.Invalid)
	resp["bounced"] = len(li.Bounced)
	resp["unsubscribed"] = len(li.Unsub)
	resp["no_mx"] = len(li.NoMX)
	resp["sorted"] = li.Sorted
	resp["promoted"] = li.Promoted
	resp["invalid"] = append(resp["invalid"].([]string), li.NoMX...)
	dealerN := 0
	for _, cust := range li.Contacts {
		if li.Dealers[strings.ToLower(cust.Email)] {
			dealerN++
		}
	}
	resp["dealers"] = dealerN
	resp["known_stores"] = li.KnownStores
	resp["known_replied"] = li.KnownReplied
	resp["known_recent"] = li.KnownRecent
	resp["store_matched"] = li.StoreMatched
	resp["fresh_stores"] = len(li.Contacts) - len(li.Known)
	resp["new_stores"] = len(li.Contacts) - dealerN
	resp["role"] = li.Role
	resp["enriched"] = li.Enriched
	resp["name_as_store"] = an.NameAsStore
	ccPeople := 0
	for _, cust := range li.Contacts {
		ccPeople += len(cust.CC)
	}
	resp["cc_count"] = ccPeople
	resp["cc_skipped"] = li.CCSkipped
	resp["people_total"] = len(li.Contacts) + ccPeople
	if len(li.Contacts) == 0 {
		resp["error"] = "整理后没有可以发的地址"
	}
	c.JSON(http.StatusOK, resp)
}

// markKnown 给库里已有的店写上说明，并数出回复过、最近 30 天发过的店。
func (li *listImport) markKnown(st *store.Store) {
	li.Known = map[string]string{}
	seen := map[int64]store.AccountHistory{}
	cutoff := time.Now().AddDate(0, 0, -30)
	for _, cust := range li.Contacts {
		if cust.AccountID == 0 {
			continue
		}
		h, ok := seen[cust.AccountID]
		if !ok {
			h = st.AccountHistoryFor(cust.AccountID)
			seen[cust.AccountID] = h
			li.KnownStores++
			if h.Replied {
				li.KnownReplied++
			}
			if !h.LastSent.IsZero() && h.LastSent.After(cutoff) {
				li.KnownRecent++
			}
		}
		label := "库里已有"
		switch {
		case h.Replied:
			label += " · 回复过"
		case !h.LastSent.IsZero() && h.LastSent.After(cutoff):
			label += " · " + h.LastSent.In(zone()).Format("1-2") + " 发过"
		case !h.LastSent.IsZero():
			label += " · 发过没回"
		}
		li.Known[strings.ToLower(cust.Email)] = label
	}
}
