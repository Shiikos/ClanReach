package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clanreach/internal/models"
	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

func postFill(t *testing.T, h *Handler, id int64) (int, string) {
	t.Helper()
	r := gin.New()
	r.POST("/api/customers/:id/store-info", h.FillStoreInfo)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/customers/%d/store-info", id), nil))
	var out struct{ Message, Error string }
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out.Message + out.Error
}

// 能搜索时，没有邮箱的店、以前只看邮箱没找到官网的店都算进「补全这 N 家」；后者只再查一次。自动任务不会去补。
func TestFillCountsStoresWithoutEmail(t *testing.T) {
	h, st, f := gradingTest(t)
	add := func(name, address, website string) int64 {
		id, err := st.CreateAccount(&models.Account{DisplayName: name, Address: address, Website: website})
		if err != nil {
			t.Fatal(err)
		}
		_ = st.SetAccountGrade(id, "C")
		return id
	}
	nameOnly := add("Norwood Jewelry", "", "")
	addrOnly := add("未命名店铺", "1 Main St, Reno, NV 89501", "")
	add("未命名店铺", "", "") // 什么都没有
	looked, hasSite := add("Old Shop", "2 Main St, Reno, NV 89501", ""), add("Site Shop", "", "https://site.test")
	for _, id := range []int64{looked, hasSite} { // 旧版本查过的
		if _, err := st.ApplyStoreInfo(id, store.StoreInfoPatch{}); err != nil {
			t.Fatal(err)
		}
	}
	if ids, _ := st.AccountsMissingInfo(10, false); len(ids) != 0 {
		t.Fatalf("没设置搜索，不该列出 %v", ids)
	}
	if h.canSearch() {
		t.Fatal("没填秘钥")
	}
	_ = st.SetSetting(store.KeyTavilyAPIKey, "fake")
	if !h.canSearch() {
		t.Fatal("填了秘钥")
	}
	want := fmt.Sprint([]int64{looked, addrOnly, nameOnly})
	if ids, _ := st.AccountsMissingInfo(10, true); fmt.Sprint(ids) != want {
		t.Fatalf("%v，应为 %s", ids, want)
	}
	h.autoGrade(h.pace.now())
	runAll(h)
	if f.looked != 0 {
		t.Fatal("没点「补全」就自己去查了")
	}
	if n, err := st.QueueFillAndGrade(false, h.canSearch()); n != 3 || err != nil {
		t.Fatal(n, err)
	}
	runAll(h)
	if ids, _ := st.AccountsMissingInfo(10, true); len(ids) != 0 || f.looked != 3 {
		t.Fatalf("查过了还在：%v，查了 %d 家", ids, f.looked)
	}
}

// 只填空的；手动评级、填过的内容、店铺数量都不变。搜索没成功的不算查过。
func TestFillKeepsWhatIsThere(t *testing.T) {
	h, st, f := gradingTest(t)
	_ = st.SetSetting(store.KeyTavilyAPIKey, "fake")
	twin, _ := st.CreateAccount(&models.Account{DisplayName: "Norwood Jewelry", Website: "https://norwood.test"})
	id, err := st.CreateAccount(&models.Account{DisplayName: "Norwood Inc", Address: "1 Main St", State: "Georgia", Country: "US", Phone: "7065550101"})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.SetAccountGrade(id, "D")
	var got services.StoreClues
	find := findStoreInfoFunc
	findStoreInfoFunc = func(c services.StoreClues, o services.CustomerResearchOptions, now bool) services.StoreInfo {
		got = c
		if o.Memo == nil || !now {
			t.Error("单独点一家时要直接搜，并记住搜过的")
		}
		return find(c, o, now)
	}
	f.info = services.StoreInfo{Unsettled: true, Note: "Tavily 搜索额度用完了"}
	if code, msg := postFill(t, h, id); code != 200 || msg != "Tavily 搜索额度用完了，没补上" || st.GetStoreExtra(id).EnrichedAt != "" {
		t.Fatal(code, msg)
	}
	f.info = services.StoreInfo{Unsettled: true, TryLater: &services.CallError{Kind: services.CallBusy, Limited: true, Service: "Tavily 搜索"}}
	if code, msg := postFill(t, h, id); code != 502 || msg != "Tavily 搜索太忙了，过一会儿再试" {
		t.Fatal(code, msg)
	}
	f.info = services.StoreInfo{Website: "https://norwood.test", StoreName: "Other", Country: "USA", City: "GA", StoreType: "珠宝首饰店"}
	if code, msg := postFill(t, h, id); code != 200 || msg != "补上了：官网、店铺类型" {
		t.Fatal(code, msg)
	}
	if got.Name != "Norwood Inc" || got.Address != "1 Main St" || got.State != "Georgia" || got.Phone != "7065550101" || got.Email != "" {
		t.Fatalf("线索没带全：%+v", got)
	}
	a, _ := st.GetAccountByID(id)
	if a.DisplayName != "Norwood Inc" || a.State != "Georgia" || a.Country != "US" || a.Website != "https://norwood.test" {
		t.Fatalf("%+v", a)
	}
	wantGrade(t, st, id, "D", false)
	if b, err := st.GetAccountByID(twin); err != nil || b.DisplayName != "Norwood Jewelry" {
		t.Fatal("不该合并", err)
	}
}

// 搜索太忙：放回去等一会儿再试，不算查过。
func TestBusySearchIsRetried(t *testing.T) {
	h, st, f := gradingTest(t)
	_ = st.SetSetting(store.KeyTavilyAPIKey, "fake")
	id := addShops(t, st, 1)[0]
	_ = st.SetAccountGrade(id, "B")
	f.info = services.StoreInfo{Unsettled: true, TryLater: &services.CallError{Kind: services.CallBusy, Limited: true, Service: "Tavily 搜索", Err: fmt.Errorf("429")}}
	_, _ = st.QueueFillAndGrade(false, true)
	runAll(h)
	left, _ := st.AccountsMissingInfo(10, true)
	if f.looked != gradeBusyTries || len(left) != 1 {
		t.Fatalf("试了 %d 次，还缺 %d 家", f.looked, len(left))
	}
	if j := st.GradeJob(id); j.Status != "done" {
		t.Fatalf("%+v", j)
	}
	f.info = services.StoreInfo{Note: "搜到了同名的店，但地址或电话对不上"}
	_, _ = st.QueueFillAndGrade(false, true)
	runAll(h)
	logs, _ := st.GetSystemLogs(20)
	if !strings.Contains(fmt.Sprintf("%+v", logs), "地址或电话对不上，没补上") {
		t.Fatal("没在日志里写原因")
	}
}
