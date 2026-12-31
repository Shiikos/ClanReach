package handlers

import (
	"bytes"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"clanreach/internal/models"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
	"github.com/xuri/excelize/v2"
)

func seedFilterStores(t *testing.T, st *store.Store) {
	t.Helper()
	for _, s := range []struct {
		name, country, state, address, grade string
		dealer, contact                      bool
	}{
		{"OldMiami", "USA", "FL", "", "A", true, true},
		{"OldTampa", "US", "Florida", "", "B", true, true},
		{"NewFLR2", "United States", "FL-R2", "", "A", false, true},
		{"NewAddr", "USA", "", "1 Broadway, New York, NY 10004", "", false, true},
		{"OldNoState", "USA", "", "Philipsburg, Sint Maarten", "", true, true},
		{"NewLondon", "UK", "", "", "A", false, true},
		{"NewBlank", "", "", "", "", false, true},
		{"NewNoContact", "USA", "FL", "", "A", false, false},
	} {
		id, err := st.CreateAccount(&models.Account{DisplayName: s.name, Country: s.country, State: s.state, Address: s.address})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SetAccountDealer(id, s.dealer); err != nil {
			t.Fatal(err)
		}
		if s.grade != "" {
			if err := st.SetAccountGrade(id, s.grade); err != nil {
				t.Fatal(err)
			}
		}
		if s.contact {
			if _, _, err := st.UpsertContactFields(strings.ToLower(s.name)+"@example.com", id, "Pat", ""); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func filterRouter(t *testing.T) *gin.Engine {
	t.Helper()
	chdirToModuleRoot(t)
	h, st := testSTOHandler(t)
	tmpl, err := InitTemplates()
	if err != nil {
		t.Fatal(err)
	}
	seedFilterStores(t, st)
	makeHot(t, st, "OldTampa")
	r := gin.New()
	r.SetHTMLTemplate(tmpl)
	r.GET("/customers", h.ListCustomers)
	r.GET("/api/customers/export", h.ExportCustomers)
	return r
}

func getBody(t *testing.T, r *gin.Engine, u string) *bytes.Buffer {
	t.Helper()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, u, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("%s 返回 %d: %s", u, w.Code, w.Body.String())
	}
	return w.Body
}

var rowNameRe = regexp.MustCompile(`class="row-check"[^>]*data-name="([^"]+)"`)

func pageStores(t *testing.T, r *gin.Engine, u string) string {
	var names []string
	for _, m := range rowNameRe.FindAllStringSubmatch(getBody(t, r, u).String(), -1) {
		names = append(names, m[1])
	}
	sort.Strings(names)
	return strings.Join(names, " ")
}

func exportStores(t *testing.T, r *gin.Engine, u string) string {
	f, err := excelize.OpenReader(getBody(t, r, u))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows, err := f.GetRows("Sheet1")
	if err != nil || len(rows) == 0 {
		t.Fatalf("导出读不出来：%v", err)
	}
	var names []string
	for _, row := range rows[1:] {
		names = append(names, row[1])
	}
	sort.Strings(names)
	return strings.Join(names, " ")
}

func TestCustomerDealerAndRegionFilters(t *testing.T) {
	r := filterRouter(t)
	cases := []struct{ query, page, export string }{
		// 导出按联系人一行一个，没有联系人的店导不出来（原来就这样）。
		{"", "NewAddr NewBlank NewFLR2 NewLondon NewNoContact OldMiami OldNoState OldTampa", "NewAddr NewBlank NewFLR2 NewLondon OldMiami OldNoState OldTampa"},
		{"dealer=1", "OldMiami OldNoState OldTampa", "OldMiami OldNoState OldTampa"},
		{"dealer=0", "NewAddr NewBlank NewFLR2 NewLondon NewNoContact", "NewAddr NewBlank NewFLR2 NewLondon"},
		{"country=US", "NewAddr NewFLR2 NewNoContact OldMiami OldNoState OldTampa", "NewAddr NewFLR2 OldMiami OldNoState OldTampa"},
		{"country=usa", "NewAddr NewFLR2 NewNoContact OldMiami OldNoState OldTampa", "NewAddr NewFLR2 OldMiami OldNoState OldTampa"},
		{"country=GB", "NewLondon", "NewLondon"},
		{"country=-", "NewBlank", "NewBlank"},
		{"state=FL", "NewFLR2 NewNoContact OldMiami OldTampa", "NewFLR2 OldMiami OldTampa"},
		{"country=US&state=NY", "NewAddr", "NewAddr"},
		{"state=NY,Florida&dealer=0", "NewAddr NewFLR2 NewNoContact", "NewAddr NewFLR2"},
		{"country=US&state=-", "OldNoState", "OldNoState"},
		{"dealer=1&state=FL&g=B", "OldTampa", "OldTampa"},
		{"dealer=0&state=FL&g=A&f=new&q=flr", "NewFLR2", "NewFLR2"},
		{"dealer=1&country=GB", "", ""},
		{"dealer=x", "", ""},
		{"f=thin", "NewAddr NewBlank NewFLR2 NewLondon NewNoContact OldMiami OldNoState OldTampa", "NewAddr NewBlank NewFLR2 NewLondon OldMiami OldNoState OldTampa"},
		{"thin=1&f=new&g=B", "OldTampa", "OldTampa"},
		{"f=hot", "OldTampa", "OldTampa"},
		{"hot=1&thin=1&dealer=1&state=FL", "OldTampa", "OldTampa"},
		{"hot=1&g=A", "", ""},
		// 评级、进度可以选几个：同一行里是「或者」，不同行之间是「并且」。
		{"g=A,B", "NewFLR2 NewLondon NewNoContact OldMiami OldTampa", "NewFLR2 NewLondon OldMiami OldTampa"},
		{"g=a%2Cb,A", "NewFLR2 NewLondon NewNoContact OldMiami OldTampa", "NewFLR2 NewLondon OldMiami OldTampa"},
		{"g=-,B", "NewAddr NewBlank OldNoState OldTampa", "NewAddr NewBlank OldNoState OldTampa"},
		{"g=A,B&state=FL&dealer=1", "OldMiami OldTampa", "OldMiami OldTampa"},
		{"g=-,A&state=FL,NY&dealer=0", "NewAddr NewFLR2 NewNoContact", "NewAddr NewFLR2"},
		{"g=A,B&hot=1", "OldTampa", "OldTampa"},
		{"g=C,D", "", ""},
	}
	for _, c := range cases {
		if got := pageStores(t, r, "/customers?"+c.query); got != c.page {
			t.Errorf("列表 ?%s = %q，应为 %q", c.query, got, c.page)
		}
		if got := exportStores(t, r, "/api/customers/export?"+c.query); got != c.export {
			t.Errorf("导出 ?%s = %q，应为 %q", c.query, got, c.export)
		}
	}
}

func makeHot(t *testing.T, st *store.Store, name string) {
	t.Helper()
	accounts, err := st.ListAccountRowsFiltered("", name)
	if err != nil || len(accounts) != 1 {
		t.Fatalf("找不到 %s：%v", name, err)
	}
	if _, err := st.SetAccountsIntent([]int64{accounts[0].Account.ID}, 80); err != nil {
		t.Fatal(err)
	}
}

func options(list customerList, name string) string {
	for _, m := range list.Groups {
		if m.Name == name {
			return optionText(m.Options)
		}
	}
	return "（没有）"
}

func optionText(opts []filterOption) string {
	var out []string
	for _, o := range opts {
		s := fmt.Sprintf("%s:%d", o.Label, o.Count)
		if o.On {
			s += "*"
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

func TestCustomerFilterOptionCounts(t *testing.T) {
	h, st := testSTOHandler(t)
	seedFilterStores(t, st)
	makeHot(t, st, "OldTampa")
	get := func(f customerFilter) customerList {
		t.Helper()
		l, err := h.listFilteredCustomers(f)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	check := func(what, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s = %q，应为 %q", what, got, want)
		}
	}

	l := get(customerFilter{})
	check("标签", optionText(l.Tabs), "全部:8* 老客户:3 新店:5")
	check("国家", options(l, "国家"), "美国:6 英国:1 没填:1")
	check("州", options(l, "州"), "FL:4 NY:1 没填:1")
	check("评级", options(l, "评级"), "A:4 B:1 C:0 D:0 未评:3")
	check("进度", options(l, "进度"), "还没发过:8 没回复:0 回复了:0 已转销售:0 发不出去 / 退订:0")
	check("其他", options(l, "其他"), "意向高:1 信息不全:8")
	check("总数", l.totalText(customerFilter{}), "共 8 家")
	if l.NoContact != 1 || len(l.Active) != 0 {
		t.Errorf("没有联系人 %d、在用筛选 %d，应为 1、0", l.NoContact, len(l.Active))
	}

	// 选了一项，别的行按它重算，自己这一行不变；标签上的数字一直是总数。
	flt := customerFilter{Dealer: "1", State: "FL"}
	l = get(flt)
	check("标签", optionText(l.Tabs), "全部:8 老客户:3* 新店:5")
	check("州", options(l, "州"), "FL:2* 没填:1")
	check("评级", options(l, "评级"), "A:1 B:1 C:0 D:0")
	check("总数", l.totalText(flt), "共 3 家老客户，筛出 2 家")
	check("总数", get(customerFilter{Dealer: "0"}).totalText(customerFilter{Dealer: "0"}), "共 5 家新店")

	// 州可以选几个，去掉一个，另一个还在。
	l = get(customerFilter{State: "FL,NY"})
	if len(l.Rows) != 5 || len(l.Active) != 2 || l.Active[0].Label != "州：FL" || l.Active[0].Href != "/customers?state=NY" {
		t.Errorf("选两个州：%d 家，在用 %+v", len(l.Rows), l.Active)
	}
}

// 只有一个州、一个国家时不显示这两个下拉；已经选着的要留着。
func TestRegionMenusHideWhenUseless(t *testing.T) {
	h, st := testSTOHandler(t)
	for _, s := range []struct {
		name, state string
		dealer      bool
	}{{"N1", "FL", false}, {"N2", "FL-R2", false}, {"O1", "NY", true}, {"O2", "GA", true}} {
		id, err := st.CreateAccount(&models.Account{DisplayName: s.name, Country: "USA", State: s.state})
		if err != nil {
			t.Fatal(err)
		}
		_ = st.SetAccountDealer(id, s.dealer)
	}
	for _, c := range []struct {
		flt   customerFilter
		state string
	}{
		{customerFilter{}, "FL:2 GA:1 NY:1"},
		{customerFilter{Dealer: "0"}, "（没有）"},
		{customerFilter{Dealer: "0", State: "NY"}, "FL:2 NY:0*"},
	} {
		l, err := h.listFilteredCustomers(c.flt)
		if err != nil {
			t.Fatal(err)
		}
		if got := options(l, "州"); got != c.state {
			t.Errorf("%+v 州 = %q，应为 %q", c.flt, got, c.state)
		}
		if got := options(l, "国家"); got != "（没有）" {
			t.Errorf("只有一个国家时不该有国家下拉：%q", got)
		}
	}
}

// 换任何一项筛选，其他筛选都不能丢；搜索和导出也带着。
func TestCustomerFilterLinksKeepOthers(t *testing.T) {
	r := filterRouter(t)
	out := getBody(t, r, "/customers?dealer=1&country=US&state=FL&g=A,B&hot=1&thin=1&f=new,none&q=old").String()
	all := map[string]string{"dealer": "1", "country": "US", "state": "FL", "g": "A,B", "hot": "1", "thin": "1", "f": "new,none", "q": "old"}
	n := 0
	for _, m := range regexp.MustCompile(`href="/customers\?([^"]*)"`).FindAllStringSubmatch(out, -1) {
		v, err := url.ParseQuery(html.UnescapeString(m[1]))
		if err != nil {
			t.Fatal(err)
		}
		if len(v) == 2 && v.Get("dealer") == "1" && v.Get("q") == "old" { // 清空：标签和搜索词留着
			continue
		}
		n++
		changed := 0
		for k, want := range all {
			if v.Get(k) != want {
				changed++
				if k == "country" { // 换国家会把州一起清掉
					changed--
				}
			}
		}
		if changed > 1 {
			t.Errorf("链接丢了筛选：%s", m[1])
		}
	}
	if n < 15 {
		t.Errorf("只找到 %d 个筛选链接", n)
	}
	for k, v := range all {
		if k != "q" && !strings.Contains(out, `<input type="hidden" name="`+k+`" value="`+v+`">`) {
			t.Errorf("搜索表单丢了 %s", k)
		}
	}
	m := regexp.MustCompile(`href="/api/customers/export\?([^"]*)"`).FindStringSubmatch(out)
	if m == nil {
		t.Fatal("导出链接没带筛选")
	}
	v, _ := url.ParseQuery(html.UnescapeString(m[1]))
	for k, want := range all {
		if v.Get(k) != want {
			t.Errorf("导出链接丢了 %s：%s", k, m[1])
		}
	}
	if !strings.Contains(out, "共 3 家老客户，筛出 1 家") {
		t.Error("总数没跟着筛选变")
	}
	if out := getBody(t, r, "/customers").String(); !strings.Contains(out, `href="/api/customers/export"`) || strings.Contains(out, ">清空<") || strings.Contains(out, `id="fill-missing"`) {
		t.Error("没有筛选时：导出全部，不显示清空和补全")
	}
	if out := getBody(t, r, "/customers?thin=1").String(); !strings.Contains(out, `id="fill-missing"`) {
		t.Error("信息不全打开时要有补全按钮")
	}
}

// 评级、进度选了几个之后：数量、标签、每个链接都要对。
func TestCustomerMultiGradeAndProgress(t *testing.T) {
	h, st := testSTOHandler(t)
	seedFilterStores(t, st)
	// OldMiami、NewLondon 发过没回复，OldTampa 回复了，其他还没发过。
	cid, err := st.CreateCampaign("一轮", "s", "b", false, models.CampaignSourceManual)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"oldmiami", "newlondon", "oldtampa"} {
		if err := st.AddRecipient(cid, n+"@example.com", "Pat", "tok-"+n); err != nil {
			t.Fatal(err)
		}
	}
	recs, err := st.ListRecipients(cid)
	if err != nil || len(recs) != 3 {
		t.Fatalf("收件人 %d 个：%v", len(recs), err)
	}
	for _, x := range recs {
		if err := st.MarkRecipientSent(x.ID); err != nil {
			t.Fatal(err)
		}
		if x.Email == "oldtampa@example.com" {
			if _, err := st.SaveInboundReply(models.InboundReply{SourceID: 1, RecipientID: x.ID, CampaignID: cid, ContactEmail: x.Email, ReceivedAt: time.Now()}); err != nil {
				t.Fatal(err)
			}
		}
	}
	get := func(q string) (customerFilter, customerList) {
		t.Helper()
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodGet, "/customers?"+q, nil)
		flt := customerFilterFrom(c)
		l, err := h.listFilteredCustomers(flt)
		if err != nil {
			t.Fatal(err)
		}
		return flt, l
	}
	for _, c := range []struct{ query, total, progress, grade, active string }{
		{"", "共 8 家", "还没发过:5 没回复:2 回复了:1 已转销售:0 发不出去 / 退订:0", "A:4 B:1 C:0 D:0 未评:3", ""},
		{"g=B", "共 8 家，筛出 1 家", "还没发过:0 没回复:0 回复了:1 已转销售:0 发不出去 / 退订:0", "A:4 B:1* C:0 D:0 未评:3", "评级：B>"},
		{"g=A,B", "共 8 家，筛出 5 家", "还没发过:2 没回复:2 回复了:1 已转销售:0 发不出去 / 退订:0", "A:4* B:1* C:0 D:0 未评:3", "评级：A>g=B 评级：B>g=A"},
		{"g=-,A", "共 8 家，筛出 7 家", "还没发过:5 没回复:2 回复了:0 已转销售:0 发不出去 / 退订:0", "A:4* B:1 C:0 D:0 未评:3*", "评级：A>g=- 评级：未评>g=A"},
		{"f=new,none", "共 8 家，筛出 7 家", "还没发过:5* 没回复:2* 回复了:1 已转销售:0 发不出去 / 退订:0", "A:4 B:0 C:0 D:0 未评:3", "进度：还没发过>f=none 进度：没回复>f=new"},
		{"f=none,replied&g=A,B&state=FL&dealer=1", "共 3 家老客户，筛出 2 家", "还没发过:0 没回复:1* 回复了:1* 已转销售:0 发不出去 / 退订:0", "A:1* B:1* C:0 D:0",
			"州：FL>dealer=1&f=none,replied&g=A,B 进度：没回复>dealer=1&f=replied&g=A,B&state=FL 进度：回复了>dealer=1&f=none&g=A,B&state=FL 评级：A>dealer=1&f=none,replied&g=B&state=FL 评级：B>dealer=1&f=none,replied&g=A&state=FL"},
	} {
		flt, l := get(c.query)
		var tags []string
		for _, a := range l.Active {
			tags = append(tags, a.Label+">"+strings.TrimPrefix(strings.TrimPrefix(a.Href, "/customers"), "?"))
		}
		for _, x := range [][3]string{
			{"总数", l.totalText(flt), c.total}, {"进度", options(l, "进度"), c.progress},
			{"评级", options(l, "评级"), c.grade}, {"标签", strings.Join(tags, " "), c.active},
		} {
			if x[1] != x[2] {
				t.Errorf("?%s %s = %q，应为 %q", c.query, x[0], x[1], x[2])
			}
		}
		// 每个选项旁的数量，就是只选它一个（其他行不变）时真正筛出来的家数。
		for _, g := range []struct {
			name string
			dim  int
		}{{"进度", dimProgress}, {"评级", dimGrade}} {
			for _, grp := range l.Groups {
				if grp.Name != g.name {
					continue
				}
				for _, o := range grp.Options {
					_, v, _ := strings.Cut(o.Key, ":")
					one, err := h.listFilteredCustomers(flt.with(g.dim, v))
					if err != nil {
						t.Fatal(err)
					}
					if len(one.Rows) != o.Count {
						t.Errorf("?%s %s 旁边写 %d，实际 %d", c.query, o.Label, o.Count, len(one.Rows))
					}
				}
			}
		}
	}
	// 老链接里的 f=hot、f=thin 还是独立的开关。
	if flt, _ := get("f=thin"); flt != (customerFilter{Thin: "1"}) {
		t.Errorf("f=thin 变成了 %+v", flt)
	}
}
