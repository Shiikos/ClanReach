package handlers

import (
	"clanreach/internal/store"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clanreach/internal/models"

	"github.com/gin-gonic/gin"
)

func TestRepliesPageShowsAndEscapesReply(t *testing.T) {
	chdirToModuleRoot(t)
	h, st := testSTOHandler(t)
	r := gin.New()
	st = st.As(asAdmin(t, h, st, r).ID)
	_ = st.SaveMailbox(&store.Mailbox{UserID: 1, IMAPHost: "imap.test", IMAPUser: "me", IMAPPass: "x"})
	tmpl, err := InitTemplates()
	if err != nil {
		t.Fatalf("InitTemplates: %v", err)
	}

	cid, _ := st.CreateCampaign("秋季目录", "Fall catalog", "<p>x</p>", false, "manual")
	_ = st.AddRecipient(cid, "buyer@store.com", "Amy", "tok-r")
	list, _ := st.ListRecipients(cid)
	_ = st.MarkRecipientSent(list[0].ID)
	_ = st.SetRecipientMessageID(list[0].ID, "<orig@shop.com>")
	if _, err := st.SaveInboundReply(models.InboundReply{SourceID: 99, RecipientID: list[0].ID, CampaignID: cid,
		ContactEmail: "buyer@store.com", FromName: "Amy", Subject: "Re: Fall catalog",
		Body: "Send prices <script>alert(1)</script>", ReceivedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	replies, _ := st.ListInboundReplies(10)
	if len(replies) != 1 || replies[0].OriginalMessageID != "<orig@shop.com>" || replies[0].CampaignName != "秋季目录" {
		t.Fatalf("列表数据不对: %+v", replies)
	}

	r.SetHTMLTemplate(tmpl)
	r.GET("/replies/:id", h.ShowReplies)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/replies/"+formatID(replies[0].ID), nil))
	body := w.Body.String()
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, body)
	}
	if strings.Contains(body, "<script>alert(1)") || !strings.Contains(body, "&lt;script&gt;") {
		t.Fatal("回信正文必须转义后显示")
	}
	if !strings.Contains(body, `value="Re: Fall catalog"`) {
		t.Fatal("回复主题应沿用 Re: 主题")
	}
	if n, _ := st.CountUnreadInboundReplies(); n != 0 {
		t.Fatalf("打开后应标为已读，还剩 %d", n)
	}
}
