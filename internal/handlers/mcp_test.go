package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func mcpCall(t *testing.T, r *gin.Engine, token, method string, params interface{}) (int, map[string]interface{}) {
	t.Helper()
	body, _ := json.Marshal(map[string]interface{}{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	var out map[string]interface{}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func toolResult(t *testing.T, out map[string]interface{}) (map[string]interface{}, bool) {
	t.Helper()
	res, _ := out["result"].(map[string]interface{})
	if res == nil {
		t.Fatalf("没有 result: %v", out)
	}
	isErr, _ := res["isError"].(bool)
	sc, _ := res["structuredContent"].(map[string]interface{})
	if isErr {
		content := res["content"].([]interface{})[0].(map[string]interface{})
		return map[string]interface{}{"error": content["text"]}, true
	}
	return sc, false
}

func TestMCPServer(t *testing.T) {
	h, st := testSTOHandler(t)
	r := gin.New()
	asAdmin(t, h, st, r)
	r.POST("/mcp", h.MCP)
	r.POST("/api/settings/mcp-token", h.RegenerateMCPToken)

	// 没生成令牌时拒绝。
	if code, _ := mcpCall(t, r, "anything", "tools/list", nil); code != http.StatusUnauthorized {
		t.Fatalf("未启用时应 401，实际 %d", code)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/settings/mcp-token", nil))
	var tok struct{ Token string }
	_ = json.Unmarshal(w.Body.Bytes(), &tok)
	if !strings.HasPrefix(tok.Token, "crmcp_") {
		t.Fatalf("令牌格式不对: %s", w.Body.String())
	}
	if code, _ := mcpCall(t, r, "wrong", "tools/list", nil); code != http.StatusUnauthorized {
		t.Fatal("错误令牌应 401")
	}
	var plain int
	if _ = st.DB().QueryRow(`SELECT COUNT(*) FROM api_tokens WHERE token_hash = ?`, tok.Token).Scan(&plain); plain != 0 {
		t.Fatal("数据库里不能存令牌明文")
	}

	_, out := mcpCall(t, r, tok.Token, "initialize", map[string]interface{}{"protocolVersion": "2025-06-18"})
	if res := out["result"].(map[string]interface{}); res["protocolVersion"] != "2025-06-18" {
		t.Fatalf("initialize: %v", out)
	}
	_, out = mcpCall(t, r, tok.Token, "tools/list", nil)
	tools := out["result"].(map[string]interface{})["tools"].([]interface{})
	if len(tools) != len(mcpTools()) || len(tools) < 10 {
		t.Fatalf("工具数量不对: %d", len(tools))
	}

	// 建草稿：去重、过滤无效地址。
	_, out = mcpCall(t, r, tok.Token, "tools/call", map[string]interface{}{"name": "create_campaign_draft", "arguments": map[string]interface{}{
		"name": "MCP 测试", "subject": "quick question", "html_body": "<p>Hi [Name]</p><p>Worth a look?</p>",
		"recipients": []interface{}{
			map[string]interface{}{"email": "A@shop.com", "name": "Amy"},
			map[string]interface{}{"email": "a@shop.com"},
			map[string]interface{}{"email": "not-an-email"},
		},
	}})
	draft, isErr := toolResult(t, out)
	if isErr || draft["recipients"].(float64) != 1 || draft["status"] != "draft" {
		t.Fatalf("建草稿结果不对: %v", draft)
	}
	cid := int64(draft["campaign_id"].(float64))
	if c, _ := st.GetCampaign(cid); c.Status != "draft" {
		t.Fatalf("应是草稿，实际 %s", c.Status)
	}

	// 发送：第一次只给预览，不会改活动状态；确认码换了参数就无效。
	_, out = mcpCall(t, r, tok.Token, "tools/call", map[string]interface{}{"name": "send_campaign", "arguments": map[string]interface{}{"id": cid}})
	preview, _ := toolResult(t, out)
	code, _ := preview["confirm_token"].(string)
	if preview["preview"] != true || code == "" || preview["will_send_to"].(float64) != 1 {
		t.Fatalf("预览不对: %v", preview)
	}
	if c, _ := st.GetCampaign(cid); c.Status != "draft" {
		t.Fatal("预览不能开始发送")
	}
	_, out = mcpCall(t, r, tok.Token, "tools/call", map[string]interface{}{"name": "send_campaign", "arguments": map[string]interface{}{"id": cid + 1, "confirm_token": code}})
	if _, isErr := toolResult(t, out); !isErr {
		t.Fatal("确认码对应别的活动时应拒绝")
	}
	// 被拒绝后确认码仍然只对原参数有效；这里不真正发送。

	_, out = mcpCall(t, r, tok.Token, "tools/call", map[string]interface{}{"name": "check_email", "arguments": map[string]interface{}{"subject": "hi", "html_body": "<p>x</p>"}})
	if chk, isErr := toolResult(t, out); isErr || chk["score"] == nil {
		t.Fatalf("check_email: %v", chk)
	}
	_, out = mcpCall(t, r, tok.Token, "tools/call", map[string]interface{}{"name": "delete_everything", "arguments": map[string]interface{}{}})
	if out["error"] == nil {
		t.Fatal("未知工具应返回错误")
	}
}

func TestMCPConfirmationIsSingleUseAndBound(t *testing.T) {
	var m mcpConfirmations
	args := map[string]interface{}{"reply_id": float64(3), "body": "hello"}
	code := m.issue(1, "reply_to_customer", args)
	changed := map[string]interface{}{"reply_id": float64(3), "body": "hello!!", "confirm_token": code}
	if m.consume(1, code, "reply_to_customer", changed) {
		t.Fatal("内容变了确认码应无效")
	}
	same := map[string]interface{}{"reply_id": float64(3), "body": "hello", "confirm_token": code}
	if !m.consume(1, code, "reply_to_customer", same) {
		t.Fatal("相同参数应通过")
	}
	if m.consume(1, code, "reply_to_customer", same) {
		t.Fatal("确认码只能用一次")
	}
}
