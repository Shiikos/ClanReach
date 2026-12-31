package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"clanreach/config"
	"clanreach/internal/models"
	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

// fakeDiscovery 代替 Google 地图、网页搜索、查资料和 AI，不连任何外部服务。
type fakeDiscovery struct {
	mu                   sync.Mutex
	now                  time.Time
	placeCalls, webCalls int
	researched, scored   map[string]int
	placeErr, webErr     error
	places               []services.PlaceResult
	web                  []services.SearchResult
	score                func(name string, call int) (int, error) // 分数或错误
	running, maxRunning  int
	block, entered       chan struct{}
}

func (f *fakeDiscovery) install(h *Handler) {
	f.mu.Lock()
	f.now = time.Now()
	f.mu.Unlock()
	h.pace.now = func() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.now }
	h.pace.jitter = func() float64 { return 0 }
	d := h.discovery
	d.sleep = func(ctx context.Context, w time.Duration) { f.mu.Lock(); f.now = f.now.Add(w); f.mu.Unlock() }
	d.places = func(services.CustomerResearchOptions, string, string, int) ([]services.PlaceResult, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.placeCalls++
		return f.places, f.placeErr
	}
	d.web = func(services.CustomerResearchOptions, services.WebSearchProvider, string) ([]services.SearchResult, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.webCalls++
		return f.web, f.webErr
	}
	d.research = func(l models.ProspectLead, _ services.CustomerResearchOptions) (services.CustomerResearchInput, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.researched[l.StoreName]++
		r := services.CustomerResearchInput{Customer: l.ToCustomer()}
		r.Extracted.Emails = []string{"info@" + strings.ToLower(strings.ReplaceAll(l.StoreName, " ", "")) + ".test"}
		return r, nil
	}
	d.score = func(r services.CustomerResearchInput, _ *services.DeepSeekClient) (models.ProspectScoreResult, error) {
		name := r.Customer.StoreName
		f.mu.Lock()
		f.scored[name]++
		call, block, entered := f.scored[name], f.block, f.entered
		f.running++
		f.maxRunning = max(f.maxRunning, f.running)
		f.mu.Unlock()
		if block != nil {
			entered <- struct{}{}
			<-block
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.running--
		n, err := 9, error(nil)
		if f.score != nil {
			n, err = f.score(name, call)
		}
		return models.ProspectScoreResult{FitScore: n, WorthScore: n, SummaryMarkdown: "看法"}, err
	}
}

func shops(n int) []services.PlaceResult {
	var out []services.PlaceResult
	for i := 1; i <= n; i++ {
		out = append(out, services.PlaceResult{Name: fmt.Sprintf("Shop %d", i), Website: fmt.Sprintf("https://shop%d.test", i), Address: fmt.Sprintf("%d Main St", i)})
	}
	return out
}

func discoveryTest(t *testing.T) (*Handler, *store.Store, *fakeDiscovery) {
	h, st := testProspectingHandler(t)
	for k, v := range map[string]string{store.KeyGooglePlacesAPIKey: "fake", store.KeyTavilyAPIKey: "fake", store.KeySearchProvider: "tavily", store.KeyDeepSeekAPIKey: "fake"} {
		if err := st.SetSetting(k, v); err != nil {
			t.Fatal(err)
		}
	}
	f := &fakeDiscovery{researched: map[string]int{}, scored: map[string]int{}}
	f.install(h)
	t.Cleanup(func() { waitIdle(t, h) })
	return h, st, f
}

func waitIdle(t *testing.T, h *Handler) {
	t.Helper()
	for range 1000 {
		h.discovery.mu.Lock()
		n := len(h.discovery.m)
		h.discovery.mu.Unlock()
		if n == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("任务一直没停")
}

func discoveryAPI(h *Handler, path, body string) (int, string) {
	r := gin.New()
	r.POST("/jobs", h.CreateDiscoveryJob)
	r.POST("/jobs/:id/cancel", h.CancelDiscoveryJob)
	r.POST("/jobs/:id/resume", h.ResumeDiscoveryJob)
	r.POST("/jobs/:id/retry", h.RetryDiscoveryLeads)
	r.POST("/import", h.ImportProspectLeadsToCRM)
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w.Code, w.Body.String()
}

func do(t *testing.T, h *Handler, path string, want int) string {
	t.Helper()
	code, body := discoveryAPI(h, path, `{"country":"USA","region":"Texas"}`)
	if code != want {
		t.Fatalf("%s 返回 %d %s，应为 %d", path, code, body, want)
	}
	return body
}

func viewOf(t *testing.T, h *Handler, id int64) discoveryView {
	t.Helper()
	job, err := h.store.GetDiscoveryJob(id)
	if err != nil {
		t.Fatal(err)
	}
	v, err := h.discoveryView(job)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestDiscoveryPartFailedIsSaid(t *testing.T) {
	h, st, f := discoveryTest(t)
	f.places = shops(2)
	f.webErr = &services.CallError{Kind: services.CallStop, Service: "Tavily 搜索", Reason: "额度用完了", Err: errors.New("432")}
	do(t, h, "/jobs", 200)
	waitIdle(t, h)
	v := viewOf(t, h, 1)
	if v.Status != store.DiscoveryCompleted || v.FoundCount != 2 || v.QueuedCount != 2 || v.ScoredCount != 2 {
		t.Fatalf("%+v", v)
	}
	if !strings.Contains(v.Note, "Tavily 搜索额度用完了") || v.ResumeLabel != "重查没查成的部分" {
		t.Fatalf("没说清哪部分没查成：%q %q", v.Note, v.ResumeLabel)
	}
	// 重查只查没查成的，评过的不再评；来源是真正用的搜索服务。
	f.webErr = nil
	f.web = []services.SearchResult{{Title: "Shop 1", Link: "https://shop1.test/a"}, {Title: "Web Shop", Link: "https://webshop.test"}}
	do(t, h, "/jobs/1/resume", 200)
	waitIdle(t, h)
	if v = viewOf(t, h, 1); v.Status != store.DiscoveryCompleted || v.FoundCount != 3 || v.Note != "" || v.ResumeLabel != "" {
		t.Fatalf("%+v", v)
	}
	if f.placeCalls != 1 || f.webCalls != 6 || f.scored["Shop 1"] != 1 || f.scored["Web Shop"] != 1 {
		t.Fatalf("重复花钱了：地图 %d 次，网页 %d 次，评分 %v", f.placeCalls, f.webCalls, f.scored)
	}
	leads, _ := st.ListProspectLeads("", 1)
	h.showSources(leads)
	for _, l := range leads {
		if want := map[string]string{"Web Shop": "Tavily 搜索"}[l.StoreName]; l.DiscoverySource != firstNonBlank(want, "Google 地图") {
			t.Errorf("%s 的来源是 %q", l.StoreName, l.DiscoverySource)
		}
	}
	do(t, h, "/jobs/1/resume", 409)
}

func TestDiscoverySourceBoth(t *testing.T) {
	h, st, f := discoveryTest(t)
	f.places, f.web = shops(1), []services.SearchResult{{Title: "Shop 1", Link: "https://shop1.test"}}
	do(t, h, "/jobs", 200)
	waitIdle(t, h)
	leads, _ := st.ListProspectLeads("", 1)
	h.showSources(leads)
	if len(leads) != 1 || leads[0].DiscoverySource != "Google 地图、Tavily 搜索" {
		t.Fatalf("%+v", leads)
	}
	if sourceLabel("serper", true) != "网页搜索" || sourceLabel("serper", false) != "Serper 搜索" || sourceLabel("both", true) != "Google 地图、网页搜索" {
		t.Fatal("旧任务分不清用的哪家，不能说是 Serper")
	}
}

// 都没查成是失败，不是「发现 0 家」；真的没有店、都已经是客户，说法也不一样。
func TestDiscoveryFailedOrReallyNothing(t *testing.T) {
	h, st, f := discoveryTest(t)
	f.placeErr = &services.CallError{Kind: services.CallBusy, Limited: true, Service: "Google 地图", Err: errors.New("429")}
	f.webErr = errors.New("看不懂")
	do(t, h, "/jobs", 200)
	waitIdle(t, h)
	v := viewOf(t, h, 1)
	if v.Status != store.DiscoveryFailed || !strings.Contains(v.Note, "Google 地图太忙了") || !strings.Contains(v.Note, "Tavily 搜索这次没查成") {
		t.Fatalf("%+v", v)
	}
	if f.placeCalls != searchTries {
		t.Fatalf("太忙时试了 %d 次", f.placeCalls)
	}
	f.placeErr, f.webErr = nil, nil
	do(t, h, "/jobs/1/resume", 200)
	waitIdle(t, h)
	if v = viewOf(t, h, 1); v.Status != store.DiscoveryCompleted || !strings.Contains(v.Progress, "没有找到店") || v.Note != "" {
		t.Fatalf("%+v", v)
	}
	if _, err := st.CreateAccount(&models.Account{DisplayName: "Shop 1", Website: "https://shop1.test"}); err != nil {
		t.Fatal(err)
	}
	f.places = shops(1)
	do(t, h, "/jobs", 200)
	waitIdle(t, h)
	if v = viewOf(t, h, 2); v.Progress != "找到的 1 家都已经在客户里了" || len(f.scored) != 0 {
		t.Fatalf("%+v %v", v, f.scored)
	}
}

// 重启：查过的不再查，评过的不再评，只做剩下的。
func TestDiscoveryResumesAfterRestart(t *testing.T) {
	h, st, f := discoveryTest(t)
	f.places = shops(4)
	id, _ := st.CreateDiscoveryJob("USA", "Texas", 20, 7, 7)
	_ = st.AddDiscoverySearches(id, []string{"q1", "q2"})
	job, _ := st.GetDiscoveryJob(id)
	// 第一次运行：查完地图和 q1，存下线索，评了两家时断电。
	ctx, crash := context.WithCancel(t.Context())
	f.score = func(name string, _ int) (int, error) {
		if name == "Shop 2" {
			crash()
		}
		return 9, nil
	}
	_ = st.SetDiscoveryStatus(id, store.DiscoveryRunning, "")
	h.discoveryPass(ctx, id)
	if len(f.scored) != 2 || job.ID != id {
		t.Fatalf("%v", f.scored)
	}
	if _, err := st.DB().Exec(`UPDATE discovery_searches SET status = 'todo', found = '' WHERE step = 2`); err != nil {
		t.Fatal(err)
	}
	f.score = nil
	again := New(h.cfg, st)
	f.install(again)
	if v := viewOf(t, again, id); v.Status != store.DiscoveryInterrupted {
		t.Fatalf("没人在做却显示 %s", v.Status)
	}
	again.ResumeDiscoveryJobs()
	waitIdle(t, again)
	v := viewOf(t, again, id)
	if v.Status != store.DiscoveryCompleted || v.FoundCount != 4 || v.QueuedCount != 4 {
		t.Fatalf("%+v", v)
	}
	if f.placeCalls != 1 || f.webCalls != 3 || len(f.scored) != 4 {
		t.Fatalf("地图 %d，网页 %d，%v", f.placeCalls, f.webCalls, f.scored)
	}
	for name, n := range f.scored {
		if n != 1 {
			t.Errorf("%s 评了 %d 次", name, n)
		}
	}
}

func TestDiscoveryCannotResumeIsInterrupted(t *testing.T) {
	h, st, f := discoveryTest(t)
	f.places = shops(1)
	// 1：缺 AI 秘钥；2：旧版本留下的，不自己花钱。
	a, _ := st.CreateDiscoveryJob("USA", "Texas", 20, 7, 7)
	_ = st.AddDiscoverySearches(a, []string{"q"})
	b, _ := st.CreateDiscoveryJob("USA", "Ohio", 20, 7, 7)
	_ = st.SetDiscoveryStatus(a, store.DiscoveryRunning, "")
	_ = st.SetDiscoveryStatus(b, store.DiscoveryRunning, "")
	_ = st.SetSetting(store.KeyDeepSeekAPIKey, store.Cleared)
	h.ResumeDiscoveryJobs()
	for id, want := range map[int64]string{a: "请先配置 AI 秘钥", b: "没有做完"} {
		if v := viewOf(t, h, id); v.Status != store.DiscoveryInterrupted || !strings.Contains(v.Note, want) || v.ResumeLabel != "继续" {
			t.Fatalf("%+v", v)
		}
	}
	do(t, h, "/jobs/1/resume", 400)
	_ = st.SetSetting(store.KeyDeepSeekAPIKey, "fake")
	for _, p := range []string{"/jobs/1/resume", "/jobs/2/resume"} {
		do(t, h, p, 200)
		waitIdle(t, h)
	}
	if a, b := viewOf(t, h, a), viewOf(t, h, b); a.Status != store.DiscoveryCompleted || b.Status != store.DiscoveryCompleted || b.FoundCount != 1 {
		t.Fatalf("%+v %+v", a, b)
	}
}

// 取消：手上这家评完存下来，其余不动。马上点继续也只有一个在跑。
func TestDiscoveryCancelAndContinue(t *testing.T) {
	h, _, f := discoveryTest(t)
	f.places = shops(3)
	f.block, f.entered = make(chan struct{}), make(chan struct{}, 10)
	do(t, h, "/jobs", 200)
	<-f.entered
	if v := viewOf(t, h, 1); !v.CanCancel || !v.Active || v.FoundCount != 3 || !strings.Contains(v.Progress, "正在评第 1 家") {
		t.Fatalf("运行中的进度不对：%+v", v)
	}
	do(t, h, "/jobs/1/resume", 409)
	do(t, h, "/jobs/1/cancel", 200)
	do(t, h, "/jobs/1/cancel", 409)
	if v := viewOf(t, h, 1); v.Status != store.DiscoveryCancelled || v.FoundCount != 3 || !v.Active {
		t.Fatalf("%+v", v)
	}
	do(t, h, "/jobs/1/resume", 200)
	f.mu.Lock()
	close(f.block)
	f.block = nil
	f.mu.Unlock()
	waitIdle(t, h)
	v := viewOf(t, h, 1)
	if v.Status != store.DiscoveryCompleted || v.QueuedCount != 3 || f.maxRunning != 1 || f.scored["Shop 1"] != 1 || f.placeCalls != 1 {
		t.Fatalf("%+v 同时 %d 个 %v", v, f.maxRunning, f.scored)
	}
}

func TestDiscoveryCancelWhileSearchingKeepsFound(t *testing.T) {
	h, st, f := discoveryTest(t)
	f.places = shops(2)
	id, _ := st.CreateDiscoveryJob("USA", "Texas", 20, 7, 7)
	_ = st.AddDiscoverySearches(id, []string{"q1", "q2"})
	started, goOn := make(chan struct{}), make(chan struct{})
	h.discovery.web = func(services.CustomerResearchOptions, services.WebSearchProvider, string) ([]services.SearchResult, error) {
		started <- struct{}{}
		<-goOn
		return nil, nil
	}
	if err := h.startDiscovery(id); err != nil {
		t.Fatal(err)
	}
	<-started
	if v := viewOf(t, h, id); v.StatusLabel != "正在搜索" || v.FoundCount != 2 {
		t.Fatalf("%+v", v)
	}
	do(t, h, "/jobs/1/cancel", 200)
	close(goOn)
	waitIdle(t, h)
	if v := viewOf(t, h, id); v.Status != store.DiscoveryCancelled || v.FoundCount != 2 || v.UnscoredCount != 2 || len(f.scored) != 0 {
		t.Fatalf("%+v %v", v, f.scored)
	}
}

// 限流时放慢再试；一直限流或余额不足就停下，剩下的不能标成失败。
func TestDiscoveryBusyAndNoMoney(t *testing.T) {
	h, _, f := discoveryTest(t)
	f.places = shops(3)
	f.score = func(name string, call int) (int, error) {
		if name == "Shop 2" && call < 3 {
			return 0, busyErr
		}
		return 9, nil
	}
	do(t, h, "/jobs", 200)
	waitIdle(t, h)
	if v := viewOf(t, h, 1); v.Status != store.DiscoveryCompleted || v.QueuedCount != 3 || v.FailedCount != 0 || f.researched["Shop 2"] != 1 {
		t.Fatalf("%+v 查资料 %v", v, f.researched)
	}
	for i, err := range []error{busyErr, moneyErr} {
		f.score = func(string, int) (int, error) { return 0, err }
		f.scored = map[string]int{}
		do(t, h, "/jobs", 200)
		waitIdle(t, h)
		v := viewOf(t, h, int64(i+2))
		if v.Status != store.DiscoveryInterrupted || v.FailedCount != 0 || v.UnscoredCount != 3 || len(f.scored) != 1 || v.ResumeLabel == "" {
			t.Fatalf("%v：%+v %v", err, v, f.scored)
		}
	}
	if v := viewOf(t, h, 3); !strings.Contains(v.Note, "DeepSeek 额度用完了") {
		t.Fatal(v.Note)
	}
	f.score = nil
	do(t, h, "/jobs/3/resume", 200)
	waitIdle(t, h)
	if v := viewOf(t, h, 3); v.Status != store.DiscoveryCompleted || v.QueuedCount != 3 {
		t.Fatalf("%+v", v)
	}
}

func TestDiscoveryRetryFailedLeads(t *testing.T) {
	h, st, f := discoveryTest(t)
	f.places = shops(4)
	bad := true
	f.score = func(name string, _ int) (int, error) {
		if bad && name == "Shop 2" {
			return 0, errors.New("解析失败")
		}
		if name == "Shop 3" {
			return 3, nil
		}
		return 9, nil
	}
	do(t, h, "/jobs", 200)
	waitIdle(t, h)
	v := viewOf(t, h, 1)
	if v.Status != store.DiscoveryCompleted || v.FailedCount != 1 || v.BelowThresholdCount != 1 || len(v.Issues) != 1 || v.Issues[0].Error == "" {
		t.Fatalf("%+v", v)
	}
	// 旧版本入库失败的也是 failed，已经评过分：放回去，不再花钱。
	if _, err := st.DB().Exec(`UPDATE prospect_leads SET status = 'failed' WHERE store_name = 'Shop 1'`); err != nil {
		t.Fatal(err)
	}
	bad = false
	if msg := do(t, h, "/jobs/1/retry", 200); !strings.Contains(msg, "正在重评 1 家") || !strings.Contains(msg, "1 家以前评过分") {
		t.Fatal(msg)
	}
	waitIdle(t, h)
	if v = viewOf(t, h, 1); v.FailedCount != 0 || v.QueuedCount != 3 || f.scored["Shop 1"] != 1 || f.scored["Shop 2"] != 2 {
		t.Fatalf("%+v %v", v, f.scored)
	}
	do(t, h, "/jobs/1/retry", 409)
}

func TestDiscoveryStopsAfterBadInARow(t *testing.T) {
	h, _, f := discoveryTest(t)
	f.places = shops(8)
	f.score = func(string, int) (int, error) { return 0, errors.New("模型不存在") }
	do(t, h, "/jobs", 200)
	waitIdle(t, h)
	if v := viewOf(t, h, 1); v.Status != store.DiscoveryInterrupted || v.FailedCount != discoveryBadInARow || v.UnscoredCount != 8-discoveryBadInARow {
		t.Fatalf("%+v", v)
	}
}

// 存不下评分时停下，不能对着同一家反复花钱。
func TestDiscoveryStopsWhenScoreCannotBeSaved(t *testing.T) {
	h, st, f := discoveryTest(t)
	f.places = shops(2)
	if _, err := st.DB().Exec(`CREATE TRIGGER no_score BEFORE UPDATE OF fit_score ON prospect_leads BEGIN SELECT RAISE(FAIL, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	do(t, h, "/jobs", 200)
	waitIdle(t, h)
	if v := viewOf(t, h, 1); v.Status != store.DiscoveryInterrupted || len(f.scored) != 1 || f.scored["Shop 1"] != 1 {
		t.Fatalf("%+v %v", v, f.scored)
	}
}

func TestImportAllFailedIsSaid(t *testing.T) {
	h, st, f := discoveryTest(t)
	f.places = shops(2)
	do(t, h, "/jobs", 200)
	waitIdle(t, h)
	if _, err := st.DB().Exec(`CREATE TRIGGER no_acc BEFORE INSERT ON accounts BEGIN SELECT RAISE(FAIL, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	code, body := discoveryAPI(h, "/import", `{"lead_ids":[1,2]}`)
	if code != 500 || !strings.Contains(body, "一家都没有入库：2 家没能入库（Shop 1、Shop 2）") {
		t.Fatal(code, body)
	}
	if v := viewOf(t, h, 1); v.QueuedCount != 2 || v.ApprovedCount != 0 {
		t.Fatalf("失败的应留在待确认：%+v", v)
	}
	_, _ = st.DB().Exec(`DROP TRIGGER no_acc`)
	if code, body = discoveryAPI(h, "/import", `{"lead_ids":[1]}`); code != 200 {
		t.Fatal(code, body)
	}
	if v := viewOf(t, h, 1); v.QueuedCount != 1 || v.ApprovedCount != 1 {
		t.Fatalf("已批准数量不对：%+v", v)
	}
}

// 走真正的路由：刷新后还看得到任务，外来的店名转义，普通成员能用、没登录不行。
func TestDiscoveryPage(t *testing.T) {
	s := newSite(t, &config.Config{})
	ck := s.setup()
	st := s.h.store
	id, _ := st.CreateDiscoveryJob("USA", "<b>Texas", 20, 7, 7)
	_ = st.AddDiscoverySearches(id, []string{"q"})
	_ = st.SaveDiscoveredLeads(id, []models.ProspectLead{{StoreName: "<script>x</script>", Domain: "a.test", DiscoverySource: "exa"}, {StoreName: "B", Domain: "b.test"}})
	_ = st.FailProspectScore(1, "没有回应")
	_ = st.SetDiscoveryStatus(id, store.DiscoveryInterrupted, "DeepSeek 余额不足")
	for _, p := range []string{"/prospecting", "/api/prospecting/jobs"} {
		w := s.do("GET", p, "", with(ck))
		body := w.Body.String()
		for _, want := range []string{"&lt;b&gt;Texas", "&lt;script&gt;x", "没评成：没有回应", "DeepSeek 余额不足", `data-job-do="resume"`, "重评没评成的 1 家", "中断"} {
			if w.Code != 200 || !strings.Contains(body, want) {
				t.Errorf("%s 少了 %q（%d）", p, want, w.Code)
			}
		}
		if strings.Contains(body, "<script>x") {
			t.Errorf("%s 没有转义", p)
		}
	}
	if code, _ := s.json("POST", "/api/prospecting/jobs/99/resume", "{}", ck); code != 404 {
		t.Fatal(code)
	}
}

// 旧版本做完的任务没有搜索记录：显示照旧，数量按线索现数，也不会提示继续。
func TestDiscoveryOldJobs(t *testing.T) {
	h, st := testProspectingHandler(t)
	for _, q := range []string{
		`INSERT INTO discovery_jobs (country, region, status, found_count, queued_count) VALUES ('USA', 'Ohio', 'completed', 1, 1)`,
		`INSERT INTO prospect_leads (job_id, store_name, domain, status, discovery_source, composite_score) VALUES (1, 'Old', 'old.test', 'imported', 'serper', 8)`,
	} {
		if _, err := st.DB().Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	v := viewOf(t, h, 1)
	if v.ResumeLabel != "" || v.StatusLabel != "已完成" || v.FoundCount != 1 || v.QueuedCount != 0 || v.ApprovedCount != 1 {
		t.Fatalf("%+v", v)
	}
}
