package handlers

import (
	"fmt"
	"strings"
	"testing"

	"clanreach/internal/models"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

func pickRouter(t *testing.T) (*gin.Engine, *store.Store) {
	t.Helper()
	chdirToModuleRoot(t)
	h, st := testSTOHandler(t)
	tmpl, err := InitTemplates()
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.SetHTMLTemplate(tmpl)
	r.GET("/customers", h.ListCustomers)
	r.GET("/customers/:id", h.ShowCustomer)
	r.GET("/campaigns/new", h.NewCampaignForm)
	return r, st
}

func addPickStore(t *testing.T, st *store.Store, name string, emails ...string) int64 {
	t.Helper()
	id, err := st.CreateAccount(&models.Account{DisplayName: name, Country: "USA"})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range emails {
		if _, _, err := st.UpsertContactFields(e, id, "Pat", ""); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func mustHave(t *testing.T, body string, want bool, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if strings.Contains(body, p) != want {
			t.Errorf("页面里「%s」出现 = %v，应该是 %v", p, !want, want)
		}
	}
}

func TestCustomersPagePickModeOnlyWithPickParam(t *testing.T) {
	r, st := pickRouter(t)
	id := addPickStore(t, st, "Shop A", "a@example.com")
	pickUI := []string{`id="pick-line"`, `id="pick-cancel"`, `id="pick-bar"`, `id="pick-done"`}

	for _, u := range []string{"/customers", "/customers?q=Shop", "/customers?pick=", fmt.Sprintf("/customers/%d", id)} {
		body := getBody(t, r, u).String()
		mustHave(t, body, false, pickUI...)
		mustHave(t, body, true, `id="bulk-send"`, `id="bulk-delete"`)
	}
	// 搜索、筛选和打开某一家时都还在选。
	for _, u := range []string{"/customers?pick=abc", "/customers?q=Shop&dealer=0&pick=abc", fmt.Sprintf("/customers/%d?pick=abc", id)} {
		mustHave(t, getBody(t, r, u).String(), true, pickUI...)
	}
	// 编号只由浏览器用，不写进页面，也不会变成筛选条件。
	body := getBody(t, r, `/customers?pick=%22%3E%3Cscript%3Ealert(1)`).String()
	mustHave(t, body, false, "alert(1)", "筛出")
}

func TestWizardFilledFromPickedCustomers(t *testing.T) {
	r, st := pickRouter(t)
	a := addPickStore(t, st, "Shop A", "a@example.com")
	b := addPickStore(t, st, "Shop B", "b@example.com")
	none := addPickStore(t, st, "No <Mail>")

	body := getBody(t, r, fmt.Sprintf("/campaigns/new?draft=x&account_ids=%d,%d,%d,99999", a, b, none)).String()
	mustHave(t, body, true, "2 位联系人", "重新选客户", "1 家没有邮箱", "No &lt;Mail&gt;", "a@example.com", "b@example.com")
	mustHave(t, body, false, `id="dropzone"`)

	body = getBody(t, r, fmt.Sprintf("/campaigns/new?account_ids=%d,%d", a, b)).String()
	mustHave(t, body, false, "家没有邮箱")

	// 选的全都没有邮箱：名单是空的，说清楚原因，还能上传或重选。
	body = getBody(t, r, fmt.Sprintf("/campaigns/new?draft=x&account_ids=%d", none)).String()
	mustHave(t, body, true, "1 家没有邮箱", `id="dropzone"`, "从老客户里选")
}

func TestWizardNoEmailListsAtMostFiveNames(t *testing.T) {
	r, st := pickRouter(t)
	var ids []string
	for i := 1; i <= 7; i++ {
		ids = append(ids, fmt.Sprint(addPickStore(t, st, fmt.Sprintf("Empty%d", i))))
	}
	body := getBody(t, r, "/campaigns/new?account_ids="+strings.Join(ids, ",")).String()
	mustHave(t, body, true, "7 家没有邮箱", "Empty1、Empty2、Empty3、Empty4、Empty5 等")
	mustHave(t, body, false, "Empty6")
}

func TestWizardFreshHasNoPickLeftovers(t *testing.T) {
	r, _ := pickRouter(t)
	body := getBody(t, r, "/campaigns/new").String()
	mustHave(t, body, true, `class="btn-link js-pick-customers"`, `id="dropzone"`)
	mustHave(t, body, false, "家没有邮箱", "重新选客户", `<a href="/customers">从老客户里选`)
}
