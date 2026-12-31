package handlers

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"clanreach/config"
	"clanreach/internal/db"
	"clanreach/internal/models"
	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
	"github.com/xuri/excelize/v2"
)

func testCampaignRecipientsHandler(t *testing.T) (*Handler, *store.Store) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	conn, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { conn.Close() })
	st := store.New(conn)
	return New(&config.Config{}, st), st
}

func writeRecipientExcel(t *testing.T, dir string, emails []string) string {
	t.Helper()
	path := filepath.Join(dir, "recipients.xlsx")
	f := excelize.NewFile()
	_ = f.SetCellValue("Sheet1", "A1", "email")
	_ = f.SetCellValue("Sheet1", "B1", "name")
	for i, email := range emails {
		row := i + 2
		_ = f.SetCellValue("Sheet1", "A"+strconv.Itoa(row), email)
		_ = f.SetCellValue("Sheet1", "B"+strconv.Itoa(row), "Test User")
	}
	if err := f.SaveAs(path); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestEnrichRecipientFromCRMMatchesCaseInsensitive(t *testing.T) {
	_, st := testCampaignRecipientsHandler(t)
	if err := st.UpsertCustomer(&models.Customer{
		Email:       "buyer@shop.com",
		StoreName:   "Shop Co",
		ManagerName: "Ann",
	}); err != nil {
		t.Fatal(err)
	}

	customer, matched := enrichRecipientFromCRM(st, services.ContactRow{
		Email: "Buyer@Shop.COM",
		Name:  "Excel Name",
	})
	if !matched {
		t.Fatal("expected CRM match")
	}
	if customer.Email != "buyer@shop.com" {
		t.Fatalf("expected canonical email, got %q", customer.Email)
	}
	if customer.StoreName != "Shop Co" {
		t.Fatalf("expected store from CRM, got %q", customer.StoreName)
	}
	if customer.ManagerName != "Excel Name" {
		t.Fatalf("excel name should win, got %q", customer.ManagerName)
	}
	if customer.ID == 0 {
		t.Fatal("expected contact ID from CRM")
	}
}

func TestCustomersFromExcelPathUsesCRMEmail(t *testing.T) {
	h, st := testCampaignRecipientsHandler(t)
	if err := st.UpsertCustomer(&models.Customer{Email: "known@crm.test", StoreName: "CRM Shop"}); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	path := writeRecipientExcel(t, dir, []string{"KNOWN@crm.test"})

	contacts, err := h.customersFromExcelPath(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(contacts) != 1 {
		t.Fatalf("expected 1 contact, got %d", len(contacts))
	}
	if contacts[0].Email != "known@crm.test" || contacts[0].StoreName != "CRM Shop" {
		t.Fatalf("unexpected contact: %+v", contacts[0])
	}
}

func TestPreviewRecipientsAPI(t *testing.T) {
	h, st := testCampaignRecipientsHandler(t)
	if err := st.UpsertCustomer(&models.Customer{Email: "sto@shop.com", StoreName: "STO Shop"}); err != nil {
		t.Fatal(err)
	}

	cid, err := st.CreateCampaign("Past", "S", "<p>b</p>", false, "manual")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddRecipient(cid, "sto@shop.com", "Ann", "tok-sto"); err != nil {
		t.Fatal(err)
	}
	recipients, err := st.ListRecipients(cid)
	if err != nil || len(recipients) == 0 {
		t.Fatal(err)
	}
	// 至少 2 次打开才算习惯。打开时间必须落在 STO 的回溯窗口内，用相对时间避免测试随日期推移失效。
	cst := time.FixedZone("CST", 8*3600)
	recent := time.Now().In(cst).AddDate(0, 0, -30)
	openedAt := time.Date(recent.Year(), recent.Month(), recent.Day(), 14, 15, 0, 0, cst).UTC()
	if err := st.InsertReadEvent(recipients[0].ID, openedAt, "127.0.0.1", "test"); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertReadEvent(recipients[0].ID, openedAt.Add(24*time.Hour), "127.0.0.1", "test"); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	path := writeRecipientExcel(t, dir, []string{"STO@shop.com"})

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	part, err := writer.CreateFormFile("excel", "recipients.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatal(err)
	}
	writer.Close()

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/campaigns/preview-recipients", body)
	c.Request.Header.Set("Content-Type", writer.FormDataContentType())

	h.PreviewRecipients(c)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if !bytes.Contains(w.Body.Bytes(), []byte(`"matched":true`)) {
		t.Fatalf("expected matched recipient: %s", w.Body.String())
	}
	if !bytes.Contains(w.Body.Bytes(), []byte(`"sto_hour":14`)) {
		t.Fatalf("expected STO hour 14: %s", w.Body.String())
	}
	if !bytes.Contains(w.Body.Bytes(), []byte(`"personalized_count":1`)) {
		t.Fatalf("expected personalized count: %s", w.Body.String())
	}
}
