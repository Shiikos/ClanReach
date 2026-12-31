package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clanreach/internal/models"
	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

type fakeGrader struct {
	calls  []models.Customer
	fit    int
	err    error
	looked int // 查了几次官网
	info   services.StoreInfo
	note   string
	during func() // 评到一半时发生的事
}

func gradingTest(t *testing.T) (*Handler, *store.Store, *fakeGrader) {
	t.Helper()
	h, st := testCustomerScoringHandler(t)
	h.cfg.DeepSeekAPIKey = "test"
	h.cfg.AutoGradeDaily = 20
	f := &fakeGrader{fit: 8}
	old := gradeStoreFunc
	gradeStoreFunc = func(c models.Customer, _ string, _ services.CustomerResearchOptions, _ *services.DeepSeekClient, _ bool) (models.ProspectScoreResult, error) {
		f.calls = append(f.calls, c)
		if f.during != nil {
			f.during()
		}
		return models.ProspectScoreResult{FitScore: f.fit, WorthScore: f.fit, SummaryMarkdown: "新看法", SearchNote: f.note}, f.err
	}
	oldInfo := findStoreInfoFunc
	findStoreInfoFunc = func(services.StoreClues, services.CustomerResearchOptions, bool) services.StoreInfo {
		f.looked++
		return f.info
	}
	t.Cleanup(func() { gradeStoreFunc, findStoreInfoFunc = old, oldInfo })
	return h, st, f
}

func addShops(t *testing.T, st *store.Store, n int) []int64 {
	t.Helper()
	var ids []int64
	for i := 0; i < n; i++ {
		id, err := st.CreateAccount(&models.Account{DisplayName: fmt.Sprintf("Shop %d", i)})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

// runAll 不等间隔，把排着的都跑完；用假时钟。
func runAll(h *Handler) (n int) {
	now := h.pace.now()
	h.pace.now = func() time.Time { return now }
	for {
		wait := h.gradeStep()
		switch {
		case wait == 0:
			n++
		case wait == gradeIdle && !h.pace.until.After(now): // 不是限流在等，是没有店要跑了
			return n
		default:
			now = now.Add(wait)
		}
	}
}

func wantGrade(t *testing.T, st *store.Store, id int64, grade string, ai bool) {
	t.Helper()
	if g := st.AccountGradeInfo(id); g.Grade != grade || g.AI != ai {
		t.Fatalf("店 %d 评级 %+v，应为 %q AI=%v", id, g, grade, ai)
	}
}

func TestGradeBulkSkipsGradedAndNeverRepeats(t *testing.T) {
	h, st, f := gradingTest(t)
	ids := addShops(t, st, 3)
	_ = st.SetAccountGrade(ids[0], "D")
	if n, err := st.QueueFillAndGrade(true, false); err != nil || n != 2 {
		t.Fatalf("queued %d %v", n, err)
	}
	if n, _ := st.QueueFillAndGrade(true, false); n != 0 {
		t.Fatalf("重复点又排了 %d 家", n)
	}
	if b := st.CurrentGradeBatch(); b.Total != 2 || b.Active != 2 {
		t.Fatalf("batch %+v", b)
	}
	// 排队时自己选了一家：不评，也不盖掉。
	_ = st.SetAccountGrade(ids[1], "C")
	runAll(h)
	if len(f.calls) != 1 {
		t.Fatalf("AI 调了 %d 次", len(f.calls))
	}
	wantGrade(t, st, ids[0], "D", false)
	wantGrade(t, st, ids[1], "C", false)
	wantGrade(t, st, ids[2], "A", true) // 没有联系人也能评
	if b := st.CurrentGradeBatch(); b.Active != 0 || b.Done() != 2 {
		t.Fatalf("batch %+v", b)
	}
}

func TestManualGradePickedDuringAIWins(t *testing.T) {
	for _, kind := range []string{"bulk", "one"} {
		h, st, f := gradingTest(t)
		id := addShops(t, st, 1)[0]
		if kind == "one" {
			_ = st.QueueGradeOne(id)
		} else {
			_, _ = st.QueueFillAndGrade(true, false)
		}
		f.during = func() { _ = st.SetAccountGrade(id, "D") }
		runAll(h)
		wantGrade(t, st, id, "D", false)
	}
}

func TestAIGradeReplacesFixedAndKeepsOldOnFailure(t *testing.T) {
	h, st, f := gradingTest(t)
	id := addShops(t, st, 1)[0]
	ct, err := st.CreateContact(&models.Contact{AccountID: id, Email: "a@shop.test", Score: 80})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.SetAccountGrade(id, "C")
	f.err = services.ErrGradeSiteDown
	_ = st.QueueGradeOne(id)
	_ = st.QueueGradeOne(id)
	if n := runAll(h); n != 1 {
		t.Fatalf("连点两次跑了 %d 次", n)
	}
	wantGrade(t, st, id, "C", false)
	if j := st.GradeJob(id); j.Status != "failed" || j.Error != "官网打不开" {
		t.Fatalf("job %+v", j)
	}
	f.err = nil
	_ = st.QueueGradeOne(id)
	runAll(h)
	wantGrade(t, st, id, "A", true)
	c, _ := st.GetContactByID(ct)
	if c.Score != 80 || c.AISummary != "新看法" {
		t.Fatalf("意向分不该动，看法该更新：%d %q", c.Score, c.AISummary)
	}
	// 再手动选同一级，也变成固定的。
	_ = st.SetAccountGrade(id, "A")
	wantGrade(t, st, id, "A", false)
}

func TestAutoGradeDailyLimitAndRetries(t *testing.T) {
	h, st, f := gradingTest(t)
	addShops(t, st, 25)
	now := time.Now()
	for i := 0; i < 3; i++ {
		h.autoGrade(now)
	}
	runAll(h)
	h.autoGrade(now)
	runAll(h)
	if len(f.calls) != 20 {
		t.Fatalf("一天自动评了 %d 家", len(f.calls))
	}
	// 用户自己点的不受每天上限限制。
	if n, _ := st.QueueFillAndGrade(true, false); n != 5 {
		t.Fatalf("一键补评排了 %d 家", n)
	}
	runAll(h)
	if len(st.UngradedIDs()) != 0 {
		t.Fatal("还有没评的")
	}

	h, st, f = gradingTest(t)
	addShops(t, st, 1)
	f.err = services.ErrGradeNoInfo
	h.autoGrade(now)
	runAll(h)
	h.autoGrade(now) // 刚失败，不马上重试
	if n := runAll(h); n != 0 {
		t.Fatal("失败后马上又试了")
	}
	for i := 1; i < 8; i++ {
		h.autoGrade(now.Add(time.Duration(i) * 2 * time.Hour))
		runAll(h)
	}
	if len(f.calls) != 3 {
		t.Fatalf("一共试了 %d 次，应为 1 次加 2 次重试", len(f.calls))
	}
	if n, _ := st.QueueFillAndGrade(true, false); n != 1 {
		t.Fatal("自动试完后，手动一键补评应该还能评")
	}
}

func TestAutoGradeWaitsForAIKey(t *testing.T) {
	h, st, _ := gradingTest(t)
	h.cfg.DeepSeekAPIKey = ""
	id := addShops(t, st, 1)[0]
	h.autoGrade(time.Now())
	if j := st.GradeJob(id); j.Status != "" {
		t.Fatalf("没有秘钥还排了 %+v", j)
	}
}

func TestInterruptedGradeRunsAgain(t *testing.T) {
	h, st, _ := gradingTest(t)
	id := addShops(t, st, 1)[0]
	_ = st.QueueGradeOne(id)
	old, ok, err := st.ClaimGradeJob(time.Now())
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	_ = st.RequeueInterruptedGrades()
	runAll(h)
	wantGrade(t, st, id, "A", true)
	if saved, _ := st.FinishGrade(old, "D"); saved {
		t.Fatal("旧的一次不该再写入")
	}
}

func TestGradePagesShowStates(t *testing.T) {
	chdirToModuleRoot(t)
	h, st, f := gradingTest(t)
	tmpl, err := InitTemplates()
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.SetHTMLTemplate(tmpl)
	r.GET("/customers", h.ListCustomers)
	r.GET("/customers/:id", h.ShowCustomer)
	r.POST("/api/customers/:id/ai-grade", h.GradeCustomerByAI)
	r.POST("/api/fill-missing", h.FillMissing)
	do := func(method, url string) string {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, url, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s %s: %d %s", method, url, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	has := func(where, html string, want ...string) {
		t.Helper()
		for _, s := range want {
			if neg := strings.TrimPrefix(s, "!"); (neg != s) == strings.Contains(html, neg) {
				t.Fatalf("%s：%q 不对", where, s)
			}
		}
	}
	id := addShops(t, st, 1)[0]
	panel := fmt.Sprintf("/customers/%d?partial=1", id)
	has("没评级", do("GET", panel), "未评级 ▾", "AI 评级", "自己选的会固定住", "!清空评级")
	has("平时不出现补全", do("GET", "/customers"), `!id="fill-missing"`)
	has("信息不全", do("GET", "/customers?thin=1"), "全部客户里有 1 家没评级。", "补全这 1 家", "!资料没查全", `data-fill="0" data-grade="1"`)
	has("未评", do("GET", "/customers?g=-"), "全部客户里有 1 家没评级。", "补全这 1 家")
	// 又缺信息又没评级的只算一家。
	if _, err := st.CreateContact(&models.Contact{AccountID: id, Email: "a@shop.test"}); err != nil {
		t.Fatal(err)
	}
	has("两样都缺", do("GET", "/customers?thin=1"), "1 家资料没查全、1 家没评级，其中 1 家两样都缺。", "补全这 1 家", `data-fill="1" data-grade="1"`)

	do("POST", fmt.Sprintf("/api/customers/%d/ai-grade", id))
	has("正在评", do("GET", panel), "AI 评级中", "!未评级")
	has("列表正在评", do("GET", "/customers"), "评级中")
	f.err = errors.Join(services.ErrGradeAI, errors.New("secret detail"))
	runAll(h)
	has("失败", do("GET", panel), "AI 没评出来：AI 暂时没有回应。可以再点", "!secret detail", "未评级 ▾")

	f.err = nil
	do("POST", "/api/fill-missing")
	has("进度", do("GET", "/customers"), "补全中 0/1", `!id="fill-missing"`)
	runAll(h)
	has("AI 评的", do("GET", panel), "A 级 · AI ▾", "!AI 没评出来")
	has("列表 AI 评的", do("GET", "/customers"), `title="AI 评的"`)
	_ = st.SetAccountGrade(id, "B")
	has("手动", do("GET", panel), "B 级 ▾")
	has("列表手动", do("GET", "/customers"), `!title="AI 评的"`, "tag-grade-B")
}

// 「补全」一次做两件事：两样都缺的先补信息再评级，有评级的只补信息，补过信息的只评级。
func TestFillMissingFillsThenGrades(t *testing.T) {
	h, st, f := gradingTest(t)
	f.info = services.StoreInfo{Website: "https://found.test", Country: "USA"}
	ids := addShops(t, st, 4)
	for i, id := range ids[:3] {
		if _, err := st.CreateContact(&models.Contact{AccountID: id, Email: fmt.Sprintf("a%d@shop%d.test", i, i)}); err != nil {
			t.Fatal(err)
		}
	}
	both, graded, picked, onlyGrade := ids[0], ids[1], ids[2], ids[3] // 最后一家没有联系人，不补信息
	_ = st.SetAccountGrade(graded, "D")
	if n, err := st.QueueFillAndGrade(true, false); err != nil || n != 4 {
		t.Fatalf("排了 %d 家 %v", n, err)
	}
	if n, _ := st.QueueFillAndGrade(true, false); n != 0 {
		t.Fatalf("重复点又排了 %d 家", n)
	}
	if st.BusyGradeJobs()[graded] {
		t.Fatal("只补信息的店不该显示评级中")
	}
	_ = st.SetAccountGrade(picked, "C") // 排队时自己选了：信息照补，评级不动
	runAll(h)
	if f.looked != 3 || len(f.calls) != 2 {
		t.Fatalf("查了 %d 家官网，评了 %d 家", f.looked, len(f.calls))
	}
	for _, c := range f.calls {
		if c.AccountID == both && c.Website != "https://found.test" {
			t.Fatalf("评级没用上刚查到的官网：%+v", c)
		}
	}
	wantGrade(t, st, both, "A", true)
	wantGrade(t, st, graded, "D", false)
	wantGrade(t, st, picked, "C", false)
	wantGrade(t, st, onlyGrade, "A", true)
	if a, _ := st.GetAccountByID(picked); a.Country != "USA" {
		t.Fatal("自己选了评级的店，信息也要补上")
	}
	if b := st.CurrentGradeBatch(); b != (store.GradeBatch{Total: 4, Filled: 3, Graded: 2}) {
		t.Fatalf("batch %+v", b)
	}
	if n, _ := st.QueueFillAndGrade(true, false); n != 0 {
		t.Fatalf("都补过了还排了 %d 家", n)
	}
}

// 补信息出错也照样评级；补信息时用户自己选了评级，就不再评。
func TestFillFailureStillGrades(t *testing.T) {
	h, st, f := gradingTest(t)
	ids := addShops(t, st, 2)
	for i, id := range ids {
		if _, err := st.CreateContact(&models.Contact{AccountID: id, Email: fmt.Sprintf("b%d@shop.test", i)}); err != nil {
			t.Fatal(err)
		}
	}
	findStoreInfoFunc = func(services.StoreClues, services.CustomerResearchOptions, bool) services.StoreInfo {
		if f.looked++; f.looked == 1 {
			panic("site exploded")
		}
		_ = st.SetAccountGrade(ids[0], "B") // 后排的先跑，第二家是 ids[0]
		return services.StoreInfo{}
	}
	_, _ = st.QueueFillAndGrade(true, false)
	runAll(h)
	wantGrade(t, st, ids[1], "A", true)
	wantGrade(t, st, ids[0], "B", false)
	if len(f.calls) != 1 {
		t.Fatalf("评了 %d 家", len(f.calls))
	}
}

// 哪个搜索服务坏了，店铺详情和补全那一行都写清楚；修好后提示消失，没评出来的店重新排。
func TestSearchTroubleIsShown(t *testing.T) {
	chdirToModuleRoot(t)
	h, st, f := gradingTest(t)
	id := addShops(t, st, 1)[0]
	bad := &services.CallError{Kind: services.CallStop, Service: services.PlacesService, Reason: "秘钥无效", Advice: "到设置页换一个", Err: errors.New("HTTP 400")}
	const text = "Google 地图秘钥无效，到设置页换一个"
	h.health.Report(services.PlacesService, bad)

	tmpl, err := InitTemplates()
	if err != nil {
		t.Fatal(err)
	}
	page := func(h *Handler, url string) string {
		r := gin.New()
		r.SetHTMLTemplate(tmpl)
		r.GET("/customers", h.ListCustomers)
		r.GET("/customers/:id", h.ShowCustomer)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, url, nil))
		return w.Body.String()
	}
	detail := fmt.Sprintf("/customers/%d", id)

	f.err = &services.GradeError{Why: services.ErrGradeNoInfo, Notes: []string{text}}
	_, _ = st.QueueGradeAuto(time.Now(), 20)
	runAll(h)
	if s := page(h, detail); !strings.Contains(s, "AI 没评出来：没有官网，也没查到这家店的资料；"+text+"。") {
		t.Fatal("没评出来时没写是哪个服务")
	}
	f.err, f.note = nil, text
	_ = st.QueueGradeOne(id)
	runAll(h)
	if s := page(h, detail); !strings.Contains(s, "这次评级没用上："+text+"。") {
		t.Fatal("评出来了，但没说哪个服务没用上")
	}
	// 都评完了、没有要补的，那一行也要在；重启后还在。
	if s := page(New(h.cfg, st), "/customers"); !strings.Contains(s, "<span>"+text+"。") || strings.Contains(s, `id="fill-missing"`) {
		t.Fatal("客户页没写哪个服务坏了")
	}
	if h.fillProgress()["trouble"] != text {
		t.Fatal(h.fillProgress())
	}
	h.health.Report(services.PlacesService, nil)
	if s := page(h, "/customers"); strings.Contains(s, text+"。") {
		t.Fatal("修好了提示还在")
	}
	_ = st.SetAccountGrade(id, "B")
	if s := page(h, detail); strings.Contains(s, "没用上") {
		t.Fatal("手动选了评级，不该再提这次 AI 评级")
	}
}
