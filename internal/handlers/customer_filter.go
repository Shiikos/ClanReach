package handlers

import (
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"clanreach/internal/models"
	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

// customerFilter 是客户页和导出共用的筛选，各项之间是「并且」。
// 进度、评级、州可以选几个，用逗号隔开，选中的几个之间是「或者」。
type customerFilter struct {
	Query   string // q：搜索词
	F       string // f：进度，见 customerProgress，可以几个
	G       string // g：评级 A–D，- 是未评，可以几个
	Dealer  string // dealer：1 老客户，0 新店
	Country string // country：两位国家代码（US / USA 等写法都认），- 是没填
	State   string // state：州代码，可以几个用逗号隔开，- 是没填；没带 country 时只看美国的店
	Hot     string // hot=1：意向高
	Thin    string // thin=1：信息不全
	Owner   string // owner：负责人的用户编号，me 是自己，- 是没有负责人
}

func customerFilterFrom(c *gin.Context) customerFilter {
	get := func(k string) string { return strings.TrimSpace(c.Query(k)) }
	flt := customerFilter{
		Query:   get("q"),
		F:       get("f"),
		G:       strings.ToUpper(get("g")),
		Dealer:  get("dealer"),
		Country: get("country"),
		State:   strings.ToUpper(get("state")),
		Hot:     get("hot"),
		Thin:    get("thin"),
		Owner:   get("owner"),
	}
	if flt.Owner == "me" {
		flt.Owner = ""
		if u := currentUser(c); u != nil {
			flt.Owner = strconv.FormatInt(u.ID, 10)
		}
	}
	// 以前意向高、信息不全也写在 f 里，老链接照样能用。
	var progress []string
	for _, v := range splitValues(flt.F) {
		switch v {
		case "hot":
			flt.Hot = "1"
		case "thin":
			flt.Thin = "1"
		default:
			progress = append(progress, v)
		}
	}
	flt.F, flt.G = joinValues(progress), joinValues(splitValues(flt.G))
	if flt.Country != services.RegionBlank {
		flt.Country = services.CountryKey(flt.Country)
	}
	if flt.Country == "" || flt.Country == "US" {
		var states []string
		for _, s := range splitValues(flt.State) {
			if code := services.USStateKey(s); code != "" {
				s = code
			}
			states = append(states, s)
		}
		flt.State = joinValues(states)
	}
	return flt
}

func splitValues(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' })
}

// joinValues 去掉重复的，再用逗号连起来。
func joinValues(list []string) string {
	var out []string
	for _, v := range list {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return strings.Join(out, ",")
}

// toggleValue 选上或去掉一项，其他选着的不变。
func toggleValue(values, v string) string {
	list := splitValues(values)
	if i := slices.Index(list, v); i >= 0 {
		list = slices.Delete(list, i, i+1)
	} else {
		list = append(list, v)
	}
	return strings.Join(list, ",")
}

// multiDim 是可以同时选几个的维度。
func multiDim(dim int) bool { return dim == dimProgress || dim == dimGrade || dim == dimState }

// has 看某个维度选没选着 v。
func (f customerFilter) has(dim int, v string) bool {
	if multiDim(dim) {
		return slices.Contains(splitValues(f.value(dim)), v)
	}
	return f.value(dim) == v
}

func (f customerFilter) active() bool { return f != customerFilter{} }

// params 是当前筛选的全部参数，空的不算。
func (f customerFilter) params() [][2]string {
	var out [][2]string
	for _, p := range [][2]string{{"q", f.Query}, {"f", f.F}, {"g", f.G}, {"dealer", f.Dealer},
		{"country", f.Country}, {"state", f.State}, {"hot", f.Hot}, {"thin", f.Thin}, {"owner", f.Owner}} {
		if p[1] != "" {
			out = append(out, p)
		}
	}
	return out
}

// query 是带着当前筛选的参数串，没有筛选时为空，否则以 ? 开头。
func (f customerFilter) query() string {
	v := url.Values{}
	for _, p := range f.params() {
		v.Set(p[0], p[1])
	}
	if len(v) == 0 {
		return ""
	}
	return "?" + strings.ReplaceAll(v.Encode(), "%2C", ",")
}

// 筛选的各个维度。选项旁的数量 = 其他维度都不变、只换这一项时会剩多少家。
const (
	dimProgress = iota
	dimGrade
	dimDealer
	dimCountry
	dimState
	dimHot
	dimThin
	dimOwner
	dimCount
)

// with 返回把某一个维度换成 v 之后的筛选。
func (f customerFilter) with(dim int, v string) customerFilter {
	switch dim {
	case dimProgress:
		f.F = v
	case dimGrade:
		f.G = v
	case dimDealer:
		f.Dealer = v
	case dimCountry:
		f.Country = v
		f.State = "" // 州跟着国家走
	case dimState:
		f.State = v
	case dimHot:
		f.Hot = v
	case dimThin:
		f.Thin = v
	case dimOwner:
		f.Owner = v
	}
	return f
}

func (f customerFilter) value(dim int) string {
	return [dimCount]string{f.F, f.G, f.Dealer, f.Country, f.State, f.Hot, f.Thin, f.Owner}[dim]
}

var customerProgress = [][2]string{
	{store.AccountStatusNew, "还没发过"}, {store.AccountStatusNone, "没回复"}, {"replied", "回复了"}, {"sales", "已转销售"}, {"bad", "发不出去 / 退订"},
}

func progressOf(status string) string {
	switch status {
	case store.AccountStatusReplied:
		return "replied"
	case store.AccountStatusSales:
		return "sales"
	case store.AccountStatusBounce, store.AccountStatusUnsub:
		return "bad"
	}
	return status
}

// filterOption 是一个能点的筛选项。
type filterOption struct {
	Key   string // 页面重新载入后，靠它把焦点放回原来那一项
	Label string
	Count int
	Href  string
	On    bool
	More  bool // 平时收在「更多」里
}

// filterGroup 是筛选面板里的一行。
type filterGroup struct {
	Name      string
	Options   []filterOption
	MoreCount int
}

type customerList struct {
	Rows      []customerRow
	Total     int // 库里一共多少家，不管筛选
	Dealers   int // 其中老客户多少家
	NoContact int // 筛出来的店里没有联系人的，导出时不会出现
	Tabs      []filterOption
	Groups    []filterGroup
	Owners    owners
	Active    []filterOption // 正在用的筛选，Href 是去掉它之后的链接
}

func (l customerList) totalText(flt customerFilter) string {
	s := fmt.Sprintf("共 %d 家", l.Total)
	switch flt.Dealer {
	case "1":
		s = fmt.Sprintf("共 %d 家老客户", l.Dealers)
	case "0":
		s = fmt.Sprintf("共 %d 家新店", l.Total-l.Dealers)
	}
	flt.Dealer = ""
	if flt.active() {
		s += fmt.Sprintf("，筛出 %d 家", len(l.Rows))
	}
	return s
}

func (l customerList) ids() []int64 {
	out := make([]int64, 0, len(l.Rows))
	for _, r := range l.Rows {
		out = append(out, r.ID)
	}
	return out
}

func flag(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

func orBlank(s string) string {
	if s == "" {
		return services.RegionBlank
	}
	return s
}

func (h *Handler) listFilteredCustomers(flt customerFilter) (customerList, error) {
	var list customerList
	accounts, err := h.store.ListAccountRowsFiltered("", flt.Query)
	if err != nil {
		return list, err
	}
	dealers, err := h.store.DealerAccountIDs()
	if err != nil {
		return list, err
	}
	if list.Total, err = h.store.CountAccounts(); err != nil {
		return list, err
	}
	list.Dealers = len(dealers)
	own, err := h.loadOwners()
	if err != nil {
		return list, err
	}
	list.Owners = own
	grades := h.store.AccountGrades()
	grading := h.store.BusyGradeJobs()
	acts, _ := h.store.AccountActivities()

	var counts [dimCount]map[string]int
	for i := range counts {
		counts[i] = map[string]int{}
	}
	countries, tabStates := map[string]bool{}, map[string]bool{}
	for _, a := range accounts {
		r := newCustomerRow(a, acts[a.Account.ID], grades[a.Account.ID])
		r.Grading = grading[a.Account.ID]
		r.Owner = own.name[own.of[r.ID]]
		country, state := services.RegionOf(a.Account.Country, a.Account.State, a.Account.Address)
		r.Region = "—"
		switch {
		case country == "US" && state != "":
			r.Region = state
		case country != "US" && country != "":
			r.Region = services.CountryLabel(country)
		}
		values := [dimCount]string{
			progressOf(r.Status), orBlank(r.Grade), flag(dealers[r.ID]), orBlank(country), orBlank(state),
			flag(a.TopScore >= 70 && r.Status != store.AccountStatusUnsub), flag(r.Thin), own.key(r.ID),
		}
		countries[values[dimCountry]] = true
		if country == "US" && (flt.Dealer == "" || flt.Dealer == values[dimDealer]) {
			tabStates[values[dimState]] = true
		}
		misses, missed := 0, -1
		for d, v := range values {
			ok := flt.value(d) == "" || flt.has(d, v)
			if d == dimState && flt.State != "" && flt.Country == "" && country != "US" {
				ok = false
			}
			if !ok {
				misses, missed = misses+1, d
			}
		}
		for d, v := range values {
			if d == dimState && country != "US" {
				continue
			}
			if misses == 0 || (misses == 1 && missed == d) {
				counts[d][v]++
			}
		}
		if misses == 0 {
			if r.Email == "" {
				list.NoContact++
			}
			list.Rows = append(list.Rows, r)
		}
	}

	link := func(f customerFilter) string { return "/customers" + f.query() }
	for _, t := range []filterOption{{Label: "全部", Count: list.Total}, {Key: "1", Label: "老客户", Count: list.Dealers}, {Key: "0", Label: "新店", Count: list.Total - list.Dealers}} {
		t.On, t.Href = flt.Dealer == t.Key, link(flt.with(dimDealer, t.Key))
		list.Tabs = append(list.Tabs, t)
	}

	// 点一下选上，再点一下去掉；Active 里的链接也就是「去掉」。
	add := func(dim int, tag string, options [][2]string, show int) []filterOption {
		var out []filterOption
		for i, p := range options {
			v, label := p[0], p[1]
			o := filterOption{Key: fmt.Sprintf("%d:%s", dim, v), Label: label, Count: counts[dim][v], On: flt.has(dim, v)}
			next := v
			if o.On {
				next = ""
			}
			if multiDim(dim) {
				next = toggleValue(flt.value(dim), v)
			}
			o.Href = link(flt.with(dim, next))
			o.More = show > 0 && i >= show && !o.On
			if o.On {
				list.Active = append(list.Active, filterOption{Label: tag + label, Href: o.Href})
			}
			out = append(out, o)
		}
		return out
	}
	group := func(name string, options []filterOption) {
		g := filterGroup{Name: name, Options: options}
		for _, o := range options {
			if o.More {
				g.MoreCount++
			}
		}
		list.Groups = append(list.Groups, g)
	}
	region := func(dim int, seen map[string]bool, label func(string) string) [][2]string {
		for _, v := range splitValues(flt.value(dim)) {
			seen[v] = true
		}
		var ks []string
		for k := range seen {
			ks = append(ks, k)
		}
		sort.Slice(ks, func(i, j int) bool {
			a, b := ks[i], ks[j]
			if (a == services.RegionBlank) != (b == services.RegionBlank) {
				return b == services.RegionBlank
			}
			if counts[dim][a] != counts[dim][b] {
				return counts[dim][a] > counts[dim][b]
			}
			return a < b
		})
		var out [][2]string
		for _, k := range ks {
			l := "没填"
			if k != services.RegionBlank {
				l = label(k)
			}
			out = append(out, [2]string{k, l})
		}
		return out
	}
	// 只有一个国家、只有一个州时，选了也没用，就不显示；已经选着的要留着，不然取消不了。
	if len(countries) > 1 || flt.Country != "" {
		group("国家", add(dimCountry, "国家：", region(dimCountry, countries, services.CountryLabel), 0))
	}
	if (len(tabStates) > 1 && (flt.Country == "" || flt.Country == "US")) || flt.State != "" {
		group("州", add(dimState, "州：", region(dimState, tabStates, func(k string) string { return k }), 7))
	}
	group("进度", add(dimProgress, "进度：", customerProgress, 0))
	gradeOptions := [][2]string{{"A", "A"}, {"B", "B"}, {"C", "C"}, {"D", "D"}}
	if counts[dimGrade]["-"] > 0 || flt.has(dimGrade, services.RegionBlank) {
		gradeOptions = append(gradeOptions, [2]string{"-", "未评"})
	}
	group("评级", add(dimGrade, "评级：", gradeOptions, 0))
	if own.On || flt.Owner != "" {
		group("负责人", add(dimOwner, "负责人：", own.options(counts[dimOwner], flt.Owner), 0))
	}
	group("其他", append(add(dimHot, "", [][2]string{{"1", "意向高"}}, 0), add(dimThin, "", [][2]string{{"1", "信息不全"}}, 0)...))
	return list, nil
}

func newCustomerRow(a models.AccountListRow, act store.AccountActivity, grade store.GradeInfo) customerRow {
	if act.Status == "" {
		act.Status = store.AccountStatusNew
	}
	r := customerRow{ID: a.Account.ID, Store: a.Account.DisplayName, Name: a.PrimaryManager, Email: a.PrimaryEmail, Status: act.Status, Grade: grade.Grade, GradeAI: grade.AI}
	if r.Store == "" || r.Store == "未命名店铺" {
		r.Store = firstNonBlank(a.Account.Domain, a.PrimaryEmail, "未命名店铺")
	}
	r.Intent, r.IntentCl = intentLevel(a.TopScore, act.Status)
	r.Last = "—"
	if act.LastText != "" {
		r.Last = act.LastText
		if !act.LastAt.IsZero() {
			r.Last += " · " + monthDayCN(act.LastAt)
		}
	}
	r.Thin = strings.TrimSpace(a.PrimaryManager) == "" || (a.Account.Website == "" && a.Account.Domain == "") || a.Account.Country == ""
	return r
}
