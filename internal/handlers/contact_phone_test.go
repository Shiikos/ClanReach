package handlers

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"clanreach/internal/models"
)

func TestContactNumber(t *testing.T) {
	for _, c := range []struct{ raw, code, country, want string }{
		{"2295550139", "1", "USA", "2295550139"},    // 跟店铺国家一致：原样
		{"229-555-0139", "1", "US", "229-555-0139"}, // 写法也不动
		{"55 1234 5678", "52", "USA", "+525512345678"},
		{"07700 900123", "44", "USA", "+447700900123"},       // 去掉国内的 0
		{"2295550139", "1", "", "+12295550139"},              // 店铺没国家：区号要存下来
		{"2295550139", "", "", "2295550139"},                 // 没选也能存
		{"+52 55 1234 5678", "1", "USA", "+52 55 1234 5678"}, // 自己带了区号的优先
		{"", "1", "USA", ""},
	} {
		got, err := contactNumber(c.raw, c.code, c.country)
		if err != nil || got != c.want {
			t.Errorf("contactNumber(%q,%q,%q) = %q, %v; want %q", c.raw, c.code, c.country, got, err, c.want)
		}
	}
	for _, c := range [][2]string{{"12", "52"}, {"5512345678", "999"}} {
		if _, err := contactNumber(c[0], c[1], "USA"); err == nil {
			t.Errorf("contactNumber(%q,%q) should fail", c[0], c[1])
		}
	}
}

func TestContactFormDialCode(t *testing.T) {
	h, st := testSTOHandler(t)
	r := gin.New()
	r.POST("/api/customers/:id/contacts", h.AddCustomerContact)
	r.POST("/api/contacts/:id", h.UpdateContact)
	acc, err := st.CreateAccount(&models.Account{DisplayName: "Shop", Country: "Canada"})
	if err != nil {
		t.Fatal(err)
	}
	post := func(path, body string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: %d %s", path, body, w.Code, w.Body.String())
		}
	}
	people := func() []panelContact {
		t.Helper()
		d, err := h.customerPanelData(acc)
		if err != nil {
			t.Fatal(err)
		}
		if n := d["NewNums"].(contactNumbers); n.Phone.Country != "加拿大" || n.Phone.Code != "1" || n.Separate {
			t.Fatalf("new form default: %+v", n)
		}
		return d["People"].([]panelContact)
	}
	post("/api/customers/"+strconv.FormatInt(acc, 10)+"/contacts", `{"email":"a@shop.com","phone":"55 1234 5678","phone_code":"52","whatsapp":"","whatsapp_code":"1"}`, 200)
	p := people()[0]
	if p.Phone != "+525512345678" || p.Nums.Phone.Country != "墨西哥" || p.Nums.Phone.Local != "5512345678" || p.Nums.Separate || p.WhatsAppNum != "+525512345678" || p.Call.Code != "52" {
		t.Fatalf("after add: %+v", p)
	}
	path := "/api/contacts/" + strconv.FormatInt(p.ID, 10)
	// 以前拨号时记过别的区号，表单里选的为准
	_ = st.SetSetting(keyDialCodePrefix+"4165550199", "44")
	post(path, `{"email":"a@shop.com","phone":"4165550199","phone_code":"1","whatsapp":"7700 900123","whatsapp_code":"44"}`, 200)
	p = people()[0]
	if p.Phone != "4165550199" || p.Nums.Phone.Country != "加拿大" || p.Call.Code != "1" || !p.Nums.Separate || p.WhatsAppNum != "+447700900123" || p.Nums.WhatsApp.Country != "英国" {
		t.Fatalf("after edit: %+v", p)
	}
	post(path, `{"email":"a@shop.com","phone":"12","phone_code":"52"}`, 400)
	post(path, `{"email":"a@shop.com","phone":"4165550199","phone_code":"1","whatsapp":""}`, 200)
	if p = people()[0]; p.Nums.Separate || p.WhatsAppNum != "+14165550199" {
		t.Fatalf("whatsapp same as phone: %+v", p)
	}
}
