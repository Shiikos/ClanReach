package handlers

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"clanreach/config"

	"github.com/xuri/excelize/v2"
)

func TestCustomerOwner(t *testing.T) {
	s := newSite(t, &config.Config{})
	admin := s.setup()
	st := s.h.store
	a, b, c := s.shop("ShopAAA", "a@aaa.test"), s.shop("ShopBBB", "b@bbb.test"), s.shop("ShopCCC", "c@ccc.test")
	_, _ = st.SetAccountsOwner([]int64{a}, 1)

	// 只有一个用户时，哪里都不提负责人。
	for _, p := range []string{"/customers", fmt.Sprintf("/customers/%d", a)} {
		if strings.Contains(s.page(p, admin), "负责人") {
			t.Fatalf("%s 只有一个用户还显示负责人", p)
		}
	}

	bob, bobID := s.join(admin, "Bob", "bob@us.test", "member")
	if p := s.page(fmt.Sprintf("/customers/%d?partial=1", a), bob); !strings.Contains(p, "负责人 Alex") {
		t.Fatal("详情里没有负责人")
	}
	for _, bad := range []string{`{}`, `{"account_ids":[],"user_id":1}`, `{"account_ids":[1]}`, `{"account_ids":[1],"user_id":99}`} {
		s.must("POST", "/api/customers/owner", bad, bob, 400)
	}
	s.must("POST", "/api/customers/owner", fmt.Sprintf(`{"account_ids":[%d],"user_id":%d}`, b, bobID), bob, 200)

	// 看列表里剩哪几家。负责人不限制谁能看。
	shown := func(q string, who int) string {
		t.Helper()
		ck := admin
		if who == 2 {
			ck = bob
		}
		p, out := s.page("/customers"+q, ck), ""
		for _, n := range []string{"AAA", "BBB", "CCC"} {
			if strings.Contains(p, `data-name="Shop`+n) {
				out += n[:1]
			}
		}
		return out
	}
	bq := fmt.Sprintf("?owner=%d", bobID)
	for _, x := range []struct {
		q    string
		who  int
		want string
	}{{"", 2, "ABC"}, {"?owner=me", 1, "A"}, {"?owner=me", 2, "B"}, {bq, 1, "B"}, {"?owner=-", 1, "C"}, {"?owner=me&q=ShopBBB", 1, ""}, {"?owner=x", 1, ""}} {
		if got := shown(x.q, x.who); got != x.want {
			t.Errorf("%s 用户 %d 看到 %q，要 %q", x.q, x.who, got, x.want)
		}
	}
	p := s.page("/customers", bob)
	if i, j := strings.Index(p, ">我的客户 "), strings.Index(p, ">Alex <span"); i < 0 || j < i {
		t.Error("筛选里没有把「我的客户」放最前", i, j)
	}
	if !strings.Contains(p, ">没有负责人 <span class=\"opt-n\">1<") || !strings.Contains(p, "data-bulk-owner") {
		t.Error("数量或批量分配不对")
	}

	// 导出和列表用同一个筛选。
	w := s.do("GET", "/api/customers/export"+bq, "", with(admin))
	x, err := excelize.OpenReader(bytes.NewReader(w.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	rows, _ := x.GetRows(x.GetSheetName(0))
	if all := fmt.Sprint(rows); len(rows) != 2 || !strings.Contains(all, "b@bbb.test") {
		t.Fatal(all)
	}

	// 停用以后：名字还在，还能筛到，不能再分给他，能整个转走。
	s.must("POST", fmt.Sprintf("/api/users/%d/active", bobID), `{"active":false}`, admin, 200)
	if shown(bq, 1) != "B" || !strings.Contains(s.page("/customers", admin), "Bob（已停用）") {
		t.Fatal("停用后看不出是谁的客户")
	}
	s.must("POST", "/api/customers/owner", fmt.Sprintf(`{"account_ids":[%d],"user_id":%d}`, c, bobID), admin, 400)
	if !strings.Contains(s.page("/users", admin), "把他负责的 1 家客户转给") {
		t.Fatal("用户管理里没有转交客户")
	}
	hand := fmt.Sprintf("/api/users/%d/transfer-customers", bobID)
	s.must("POST", hand, fmt.Sprintf(`{"to":%d}`, bobID), admin, 400)
	s.must("POST", hand, `{"to":1}`, admin, 200)
	if shown("?owner=me", 1) != "AB" || !strings.Contains(s.page("/users/audit", admin), "转交客户") {
		t.Fatal("没转过来")
	}
	s.must("POST", "/api/customers/owner", fmt.Sprintf(`{"account_ids":[%d,%d],"user_id":0}`, a, b), admin, 200)
	if shown("?owner=-", 1) != "ABC" {
		t.Fatal("改不成没有负责人")
	}
}

// 找新客户入库归点入库的人；库里已有的店负责人不变。
func TestProspectImportOwner(t *testing.T) {
	s := newSite(t, &config.Config{})
	admin := s.setup()
	_, bobID := s.join(admin, "Bob", "bob@us.test", "member")
	st := s.h.store
	old := s.shop("Old", "old@old.test")
	_, _ = st.SetAccountsOwner([]int64{old}, 1)
	ids := []int64{seedPendingLead(t, st, "old@old.test", "https://old.test"), seedPendingLead(t, st, "new@fresh.test", "https://fresh.test")}
	if _, err := s.h.importProspectLeads(st.As(bobID), ids); err != nil {
		t.Fatal(err)
	}
	own, _ := st.AccountOwners()
	ct, err := st.GetContactByEmail("new@fresh.test")
	if err != nil || own[ct.AccountID] != bobID || own[old] != 1 {
		t.Fatal(own, err)
	}
}
