package handlers

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clanreach/internal/models"
	"clanreach/internal/services"

	"github.com/gin-gonic/gin"
)

var (
	busyErr  = &services.CallError{Kind: services.CallBusy, Limited: true, Err: errors.New("429")}
	moneyErr = &services.CallError{Kind: services.CallStop, Service: "DeepSeek", Reason: "额度用完了", Err: errors.New("402")}
)

// fakeClock 让测试自己拨时间；抖动固定为 0。
func fakeClock(h *Handler) *time.Time {
	now := time.Now().UTC().Truncate(time.Second) // 任务的结束时间用的是真实时钟，写死日期过了那天就会失败
	h.pace.now = func() time.Time { return now }
	h.pace.jitter = func() float64 { return 0 }
	return &now
}

func TestPaceSlowsDownAndRecovers(t *testing.T) {
	h, st, f := gradingTest(t)
	now := fakeClock(h)
	ids := addShops(t, st, 14)
	_, _ = st.QueueFillAndGrade(true, false)

	f.err = busyErr
	for i, want := range []time.Duration{15, 30, 60, 120} {
		if w := h.gradeStep(); w != 0 {
			t.Fatalf("第 %d 次没跑：%v", i, w)
		}
		w := h.gradeStep()
		if w != want*time.Second {
			t.Fatalf("第 %d 次限流后等 %v，应为 %v 秒", i+1, w, want)
		}
		*now = now.Add(w)
	}
	if h.pace.atOnce != 1 || !h.pace.slow() {
		t.Fatal("没有放慢")
	}
	if b := st.CurrentGradeBatch(); b.Failed != 0 || b.Active != 14 {
		t.Fatalf("太快失败的不该算失败：%+v", b)
	}
	f.err = nil
	runAll(h)
	if h.pace.gap != 12*time.Second || h.pace.atOnce != 1 { // 放慢到 48 秒，每成功 5 家减半
		t.Fatalf("应该慢慢恢复：%v %d", h.pace.gap, h.pace.atOnce)
	}
	for _, id := range ids {
		wantGrade(t, st, id, "A", true)
	}
	for i := 0; i < 20; i++ {
		h.pace.success(true)
	}
	if h.pace.atOnce != paceMaxAtOnce || h.pace.gap != paceBaseGap {
		t.Fatalf("不该超过最快速度：%d %v", h.pace.atOnce, h.pace.gap)
	}
}

func TestPaceObeysRetryAfterAndCountsTwinOnce(t *testing.T) {
	h, _, _ := gradingTest(t)
	now := fakeClock(h)
	p := h.pace
	p.atOnce = 2
	a, _ := p.begin()
	*now = now.Add(paceBaseGap)
	b, w := p.begin()
	if w != 0 {
		t.Fatal(w)
	}
	*now = now.Add(time.Second)
	p.slowDown(a, true, 5*time.Minute)
	*now = now.Add(time.Second)
	p.slowDown(b, true, 0) // 同时跑的另一家也被限流：不重复加倍，也不缩短等待
	if p.fails != 1 || p.gap != 2*paceBaseGap {
		t.Fatalf("重复加倍了：%d %v", p.fails, p.gap)
	}
	p.end(true)
	p.end(true)
	if _, w := p.begin(); w != 5*time.Minute-time.Second {
		t.Fatalf("没照 Retry-After 等：%v", w)
	}
	for i := 0; i < 50; i++ {
		*now = now.Add(time.Hour)
		p.slowDown(*now, true, 0)
	}
	if d := p.until.Sub(*now); d != paceMaxWait || p.gap != paceMaxGap {
		t.Fatalf("等待没有封顶：%v %v", d, p.gap)
	}
}

// 一直限流：试够次数就停，不空转，也不占自动补评的重试次数。
func TestAlwaysBusyGivesUpAndCanRunAgain(t *testing.T) {
	h, st, f := gradingTest(t)
	now := fakeClock(h)
	id := addShops(t, st, 1)[0]
	f.err = busyErr
	h.autoGrade(*now)
	runAll(h)
	if len(f.calls) != gradeBusyTries {
		t.Fatalf("试了 %d 次", len(f.calls))
	}
	if j := st.GradeJob(id); j.Status != "failed" || j.Error != errGradeBusy.Error() {
		t.Fatalf("%+v", j)
	}
	f.err = nil
	f.calls = nil
	for i := 2; i <= 3; i++ { // 自动补评只用掉了一次，还能再试
		*now = h.pace.now().Add(2 * time.Hour)
		h.pace.now = func() time.Time { return *now }
		h.autoGrade(*now)
	}
	runAll(h)
	wantGrade(t, st, id, "A", true)
}

func TestQuotaStopsEverythingAndResumes(t *testing.T) {
	chdirToModuleRoot(t)
	h, st, f := gradingTest(t)
	fakeClock(h)
	addShops(t, st, 5)
	_, _ = st.QueueFillAndGrade(true, false)
	h.gradeStep()
	f.err = moneyErr
	runAll(h)
	if len(f.calls) != 2 {
		t.Fatalf("额度用完后还在调：%d 次", len(f.calls))
	}
	b := st.CurrentGradeBatch()
	if b.Graded != 1 || b.Stopped != 4 || b.Active != 0 || b.Failed != 0 || b.StopReason != "DeepSeek 额度用完了" {
		t.Fatalf("%+v", b)
	}
	tmpl, err := InitTemplates()
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.SetHTMLTemplate(tmpl)
	r.GET("/customers", h.ListCustomers)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/customers?thin=1", nil))
	if s := w.Body.String(); !strings.Contains(s, "上次没跑完：DeepSeek 额度用完了，处理好后再点就接着跑。") || !strings.Contains(s, "补全这 4 家") {
		t.Fatal("页面没说明为什么停")
	}
	f.err = nil
	if n, _ := st.QueueFillAndGrade(true, false); n != 4 {
		t.Fatalf("接着跑排了 %d 家", n)
	}
	runAll(h)
	if n := len(st.UngradedIDs()); n != 0 {
		t.Fatalf("还剩 %d 家", n)
	}
}

func TestFixedErrorsAreNotRetried(t *testing.T) {
	h, st, f := gradingTest(t)
	fakeClock(h)
	addShops(t, st, 1)
	f.err = services.ErrGradeSiteDown
	_, _ = st.QueueFillAndGrade(true, false)
	runAll(h)
	if len(f.calls) != 1 || h.pace.slow() {
		t.Fatalf("固定错误试了 %d 次，slow=%v", len(f.calls), h.pace.slow())
	}
}

// 重启：等待中的店还在队列里，重启后接着跑，信息不重复查。
func TestBusyJobSurvivesRestart(t *testing.T) {
	h, st, f := gradingTest(t)
	fakeClock(h)
	id := addShops(t, st, 1)[0]
	if _, err := st.CreateContact(&models.Contact{AccountID: id, Email: "r@shop.test"}); err != nil {
		t.Fatal(err)
	}
	f.err = busyErr
	_, _ = st.QueueFillAndGrade(true, false)
	h.gradeStep()
	h2 := New(h.cfg, st)
	fakeClock(h2)
	_ = st.RequeueInterruptedGrades()
	f.err = nil
	runAll(h2)
	wantGrade(t, st, id, "A", true)
	if f.looked != 1 {
		t.Fatalf("官网查了 %d 次", f.looked)
	}
}

// 官网暂时打不开：隔一会儿再试，不拖慢别家；说太快的不记成查过，以后还能再点。
func TestSiteTroubleRetriesLater(t *testing.T) {
	for _, limited := range []bool{false, true} {
		h, st, f := gradingTest(t)
		now := fakeClock(h)
		id := addShops(t, st, 1)[0]
		if _, err := st.CreateContact(&models.Contact{AccountID: id, Email: "s@shop.test"}); err != nil {
			t.Fatal(err)
		}
		_ = st.SetAccountGrade(id, "B")
		f.info = services.StoreInfo{TryLater: &services.CallError{Kind: services.CallLater, Limited: limited, Err: errors.New("timeout")}}
		_, _ = st.QueueFillAndGrade(true, false)
		for i := 0; i < 5; i++ {
			for h.gradeStep() == 0 {
			}
			if i == 0 && f.looked != 1 {
				t.Fatalf("马上又试了：%d", f.looked)
			}
			*now = now.Add(gradeLaterWait + time.Second)
		}
		left, _ := st.AccountsMissingInfo(10, false)
		wantLooks, wantLeft := gradeLaterTries+1, 0 // 最后一次多查一遍并记成查过
		if limited {
			wantLooks, wantLeft = gradeLaterTries, 1
		}
		if f.looked != wantLooks || len(left) != wantLeft || h.pace.until != (time.Time{}) {
			t.Fatalf("limited=%v 查了 %d 次，还缺 %d 家", limited, f.looked, len(left))
		}
		if j := st.GradeJob(id); j.Status != "done" {
			t.Fatalf("%+v", j)
		}
	}
}
