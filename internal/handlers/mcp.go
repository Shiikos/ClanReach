package handlers

import (
	"clanreach/internal/brand"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"clanreach/internal/auth"
	"clanreach/internal/models"
	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

// MCP 接口：让 AI agent（Claude、Cursor 等）通过 MCP 协议操作系统。
// 走 Streamable HTTP（POST /mcp，返回普通 JSON，不保持会话）。
// 安全规则：
//   - 每人一个令牌，在系统设置里生成（Authorization: Bearer <令牌>），数据库只存哈希；AI 只能做令牌主人能做的事；
//   - 发送活动、回复客户这类会把邮件发出去的操作分两步：第一次调用只返回预览和确认码，
//     带着确认码、参数不变再调用一次才执行；确认码 10 分钟内有效，只能用一次；
//   - 不提供删除操作。

var mcpSupportedVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

// RegenerateMCPToken 给当前登录的人生成新令牌（他的旧令牌立即失效），只在这一次返回明文。
func (h *Handler) RegenerateMCPToken(c *gin.Context) {
	token, err := h.auth.NewAPIToken(c.Request.Context(), currentUser(c), clientOf(c))
	if err != nil {
		serverError(c, "生成令牌", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"token": token})
}

// RevokeMCPToken 停用当前登录的人的令牌。
func (h *Handler) RevokeMCPToken(c *gin.Context) {
	if err := h.auth.RevokeAPIToken(c.Request.Context(), currentUser(c), clientOf(c)); err != nil {
		serverError(c, "停用令牌", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "已停用"})
}

// mcpUser 返回令牌属于谁。无效时返回 nil。
func (h *Handler) mcpUser(c *gin.Context) *auth.User {
	token, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	if !ok || h.auth == nil {
		return nil
	}
	u, err := h.auth.APIUser(c.Request.Context(), strings.TrimSpace(token))
	if err != nil {
		return nil
	}
	return u
}

// ---- 确认码 ----

type pendingAction struct {
	key     string
	expires time.Time
}

type mcpConfirmations struct {
	mu      sync.Mutex
	pending map[string]pendingAction
}

func actionKey(userID int64, tool string, args map[string]interface{}) string {
	clean := map[string]interface{}{}
	for k, v := range args {
		if k != "confirm_token" {
			clean[k] = v
		}
	}
	b, _ := json.Marshal(clean) // map 序列化时键有序
	sum := sha256.Sum256(append(fmt.Appendf(nil, "%d|%s|", userID, tool), b...))
	return hex.EncodeToString(sum[:])
}

func (m *mcpConfirmations) issue(userID int64, tool string, args map[string]interface{}) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pending == nil {
		m.pending = map[string]pendingAction{}
	}
	now := time.Now()
	for k, p := range m.pending {
		if now.After(p.expires) {
			delete(m.pending, k)
		}
	}
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	code := hex.EncodeToString(b)
	m.pending[code] = pendingAction{key: actionKey(userID, tool, args), expires: now.Add(10 * time.Minute)}
	return code
}

// consume 检查确认码是否有效、是否对应同一个操作和同样的参数；有效则作废。
func (m *mcpConfirmations) consume(userID int64, code, tool string, args map[string]interface{}) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.pending[code]
	if !ok || time.Now().After(p.expires) || p.key != actionKey(userID, tool, args) {
		return false
	}
	delete(m.pending, code)
	return true
}

// ---- JSON-RPC ----

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func rpcResult(id json.RawMessage, result interface{}) gin.H {
	return gin.H{"jsonrpc": "2.0", "id": id, "result": result}
}

func rpcFail(id json.RawMessage, code int, msg string) gin.H {
	return gin.H{"jsonrpc": "2.0", "id": id, "error": rpcError{Code: code, Message: msg}}
}

// MCP 处理 POST /mcp。
func (h *Handler) MCP(c *gin.Context) {
	u := h.mcpUser(c)
	if u == nil {
		c.Header("WWW-Authenticate", `Bearer realm="`+brand.Slug+`"`)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "MCP 令牌无效或未启用，请在系统设置里生成令牌"})
		return
	}
	var req rpcRequest
	if err := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 4<<20)).Decode(&req); err != nil {
		c.JSON(http.StatusBadRequest, rpcFail(nil, -32700, "请求不是有效的 JSON-RPC"))
		return
	}
	// 通知（没有 id）不需要回复。
	if len(req.ID) == 0 || string(req.ID) == "null" {
		c.Status(http.StatusAccepted)
		return
	}
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		version := mcpSupportedVersions[0]
		for _, v := range mcpSupportedVersions {
			if v == p.ProtocolVersion {
				version = v
			}
		}
		c.JSON(http.StatusOK, rpcResult(req.ID, gin.H{
			"protocolVersion": version,
			"capabilities":    gin.H{"tools": gin.H{"listChanged": false}},
			"serverInfo":      gin.H{"name": brand.Slug, "version": "1.0.0"},
			"instructions": brand.Name + "（开发信群发、打开追踪、客户回信）。发送活动和回复客户都要两步：" +
				"第一次调用返回预览和 confirm_token，先把预览给用户看并得到同意，再带上 confirm_token 和相同参数调用一次才会真正发出。",
		}))
	case "ping":
		c.JSON(http.StatusOK, rpcResult(req.ID, gin.H{}))
	case "tools/list":
		c.JSON(http.StatusOK, rpcResult(req.ID, gin.H{"tools": mcpTools()}))
	case "tools/call":
		var p struct {
			Name      string                 `json:"name"`
			Arguments map[string]interface{} `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			c.JSON(http.StatusOK, rpcFail(req.ID, -32602, "参数格式不对"))
			return
		}
		if p.Arguments == nil {
			p.Arguments = map[string]interface{}{}
		}
		// 参数名写错时直接告诉调用方，免得被当成没填而得到误导的结果。
		if bad, allowed := unknownMCPArgs(p.Name, p.Arguments); len(bad) > 0 {
			c.JSON(http.StatusOK, rpcResult(req.ID, gin.H{
				"content": []gin.H{{"type": "text", "text": fmt.Sprintf("参数 %s 不认识。这个工具可用的参数：%s", strings.Join(bad, "、"), strings.Join(allowed, "、"))}},
				"isError": true,
			}))
			return
		}
		out, err := h.callMCPTool(u, p.Name, p.Arguments)
		if err != nil {
			if err == errUnknownTool {
				c.JSON(http.StatusOK, rpcFail(req.ID, -32602, "没有这个工具: "+p.Name))
				return
			}
			c.JSON(http.StatusOK, rpcResult(req.ID, gin.H{
				"content": []gin.H{{"type": "text", "text": err.Error()}},
				"isError": true,
			}))
			return
		}
		text, _ := json.MarshalIndent(out, "", "  ")
		c.JSON(http.StatusOK, rpcResult(req.ID, gin.H{
			"content":           []gin.H{{"type": "text", "text": string(text)}},
			"structuredContent": out,
		}))
	default:
		c.JSON(http.StatusOK, rpcFail(req.ID, -32601, "不支持的方法: "+req.Method))
	}
}

// MCPGet：本服务不主动推送消息。
func (h *Handler) MCPGet(c *gin.Context) {
	c.Header("Allow", "POST")
	c.Status(http.StatusMethodNotAllowed)
}

// ---- 工具 ----

var errUnknownTool = fmt.Errorf("unknown tool")

func schema(props gin.H, required ...string) gin.H {
	s := gin.H{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func readOnly(title string) gin.H {
	return gin.H{"title": title, "readOnlyHint": true, "destructiveHint": false, "openWorldHint": false}
}

func mcpTools() []gin.H {
	str := func(d string) gin.H { return gin.H{"type": "string", "description": d} }
	integer := func(d string) gin.H { return gin.H{"type": "integer", "description": d} }
	confirm := str("确认码。第一次调用不要填；把预览给用户看并得到同意后，带上上次返回的 confirm_token 和相同参数再调用一次。")
	return []gin.H{
		{"name": "list_campaigns", "description": "列出邮件活动及发送、已读、回复数，最新的在前。",
			"inputSchema": schema(gin.H{"status": str("只看某个状态：draft 草稿、scheduled 已排期、sending 发送中、sent 已发完"), "limit": integer("最多返回几条，默认 50")}),
			"annotations": readOnly("列出活动")},
		{"name": "get_campaign", "description": "查看一个活动的主题、正文、统计和收件人状态（最多 300 个收件人）。",
			"inputSchema": schema(gin.H{"id": integer("活动 ID")}, "id"), "annotations": readOnly("查看活动")},
		{"name": "find_customers", "description": "按邮箱、店名、网站或联系人搜索客户，返回意向分（0–100，打开 +5、点链接 +10、回信 +20）等信息。",
			"inputSchema": schema(gin.H{"query": str("搜索词"), "limit": integer("最多返回几条，默认 20")}, "query"), "annotations": readOnly("搜索客户")},
		{"name": "list_replies", "description": "列出客户对活动邮件的回信（从收件箱读取），最新的在前。每封带自动分类：interested 有兴趣、pricing 要价格或目录、later 以后再说、not_interested 不感兴趣、out_of_office 外出自动回复、unsubscribe 退订、other 其他。外出和退订系统已自动处理。",
			"inputSchema": schema(gin.H{"unread_only": gin.H{"type": "boolean", "description": "只看未读"}, "limit": integer("最多返回几条，默认 30")}),
			"annotations": readOnly("列出回信")},
		{"name": "get_reply", "description": "查看一封客户回信的全文，以及我们已经发过的回复。",
			"inputSchema": schema(gin.H{"id": integer("回信 ID")}, "id"), "annotations": readOnly("查看回信")},
		{"name": "get_recent_logs", "description": "查看最近的系统日志（发送、打开、点击、回信、错误等）。",
			"inputSchema": schema(gin.H{"limit": integer("条数，默认 50，最多 300"), "source": str("只看某个来源，例如 campaign_send、crm、imap、followup")}),
			"annotations": readOnly("查看日志")},
		{"name": "check_email", "description": "按「容易拿到回复」的规则给一封开发信打分（0–100），列出要改的地方。不调用 AI。",
			"inputSchema": schema(gin.H{"subject": str("主题"), "html_body": str("正文 HTML")}, "subject", "html_body"),
			"annotations": readOnly("检查邮件")},
		{"name": "rewrite_email_for_replies", "description": "用系统里配置的 AI 把开发信改写成更容易拿到回复的版本，返回新主题、新正文和打分。不会保存或发送。",
			"inputSchema": schema(gin.H{"subject": str("主题"), "html_body": str("正文 HTML")}, "subject", "html_body"),
			"annotations": gin.H{"title": "AI 改写邮件", "readOnlyHint": true, "openWorldHint": true}},
		{"name": "create_campaign_draft", "description": "新建一个草稿活动并加入收件人。只是草稿，不会发送；正文里可用 [Name] 代表收件人名字。",
			"inputSchema": schema(gin.H{
				"name":      str("活动名称"),
				"subject":   str("邮件主题"),
				"html_body": str("邮件正文 HTML"),
				"recipients": gin.H{"type": "array", "description": "收件人，最多 2000 个", "items": schema(gin.H{
					"email": str("邮箱"), "name": str("名字，可不填")}, "email")},
			}, "name", "subject", "html_body", "recipients"),
			"annotations": gin.H{"title": "新建草稿活动", "readOnlyHint": false, "destructiveHint": false, "idempotentHint": false, "openWorldHint": false}},
		{"name": "send_campaign", "description": "发送一个活动里所有待发送的收件人。两步：不带 confirm_token 时只返回预览和确认码；用户同意后带上确认码再调用才会发出。",
			"inputSchema": schema(gin.H{"id": integer("活动 ID"), "confirm_token": confirm}, "id"),
			"annotations": gin.H{"title": "发送活动", "readOnlyHint": false, "destructiveHint": true, "idempotentHint": false, "openWorldHint": true}},
		{"name": "reply_to_customer", "description": "用系统的发信邮箱回复一封客户回信，保持在同一个对话里。两步：不带 confirm_token 时只返回预览和确认码；用户同意后带上确认码和相同内容再调用才会发出。",
			"inputSchema": schema(gin.H{"reply_id": integer("回信 ID"), "body": str("回复内容（纯文本，空一行分段）"), "subject": str("主题，不填则用 Re: 原主题"), "confirm_token": confirm}, "reply_id", "body"),
			"annotations": gin.H{"title": "回复客户", "readOnlyHint": false, "destructiveHint": true, "idempotentHint": false, "openWorldHint": true}},
	}
}

func argInt(args map[string]interface{}, key string, def int64) (int64, error) {
	v, ok := args[key]
	if !ok || v == nil {
		return def, nil
	}
	switch n := v.(type) {
	case float64:
		return int64(n), nil
	case string:
		var x int64
		if _, err := fmt.Sscan(n, &x); err == nil {
			return x, nil
		}
	}
	return 0, fmt.Errorf("参数 %s 应该是数字", key)
}

func argStr(args map[string]interface{}, key string) string {
	if v, ok := args[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func clampLimit(n, def, max int64) int {
	if n <= 0 {
		n = def
	}
	if n > max {
		n = max
	}
	return int(n)
}

func fmtTimePtr(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.In(services.ScheduleLocation()).Format("2006-01-02 15:04")
}

func fmtTimeVal(t time.Time) string {
	return fmtTimePtr(&t)
}

func campaignSummary(c models.CampaignWithStats) gin.H {
	return gin.H{
		"id": c.ID, "name": c.Name, "subject": c.Subject, "status": c.Status,
		"created_at": fmtTimeVal(c.CreatedAt), "scheduled_at": fmtTimePtr(c.ScheduledAt),
		"recipients": c.Stats.Total, "sent": c.Stats.Sent, "read": c.Stats.Read,
		"read_rate": store.ReadRate(c.Stats), "replied": c.Stats.Replied,
		"pending": c.Stats.Pending, "failed": c.Stats.Failed, "bounced": c.Stats.Bounced,
	}
}

func (h *Handler) callMCPTool(u *auth.User, name string, args map[string]interface{}) (interface{}, error) {
	need := auth.PermCRM
	switch name {
	case "send_campaign", "reply_to_customer", "rewrite_email_for_replies":
		need = auth.PermOutreach
	case "get_recent_logs":
		need = auth.PermSettings
	}
	if !u.Can(need) {
		return nil, fmt.Errorf("你的账号没有权限做这件事")
	}
	mine := h.store.As(u.ID)
	switch name {
	case "list_campaigns":
		limit, err := argInt(args, "limit", 50)
		if err != nil {
			return nil, err
		}
		status := argStr(args, "status")
		list, err := h.store.ListCampaigns()
		if err != nil {
			return nil, err
		}
		out := []gin.H{}
		for _, c := range list {
			if status != "" && c.Status != status {
				continue
			}
			out = append(out, campaignSummary(c))
			if len(out) >= clampLimit(limit, 50, 500) {
				break
			}
		}
		return gin.H{"campaigns": out}, nil

	case "get_campaign":
		id, err := argInt(args, "id", 0)
		if err != nil {
			return nil, err
		}
		c, err := h.store.GetCampaign(id)
		if err != nil {
			return nil, fmt.Errorf("活动 %d 不存在", id)
		}
		stats, _ := h.store.GetCampaignStats(id)
		recipients, _ := h.store.ListRecipients(id)
		rows := []gin.H{}
		for i, r := range recipients {
			if i >= 300 {
				break
			}
			rows = append(rows, gin.H{"email": r.Email, "name": r.Name, "status": r.Status,
				"sent_at": fmtTimePtr(r.SentAt), "first_read_at": fmtTimePtr(r.FirstReadAt), "error": r.LastError})
		}
		sum := campaignSummary(models.CampaignWithStats{Campaign: *c, Stats: stats})
		if hold, ok := h.holdOf(id); ok {
			sum["daily_limit_note"] = limitHoldText(hold, time.Now())
		}
		sum["html_body"] = c.HTMLBody
		sum["auto_followup"] = c.AutoFollowup
		sum["recipient_list"] = rows
		sum["recipient_list_truncated"] = len(recipients) > 300
		return sum, nil

	case "find_customers":
		q := strings.ToLower(argStr(args, "query"))
		if q == "" {
			return nil, fmt.Errorf("请提供搜索词")
		}
		limit, err := argInt(args, "limit", 20)
		if err != nil {
			return nil, err
		}
		all, err := h.store.ListCustomers()
		if err != nil {
			return nil, err
		}
		out := []gin.H{}
		for _, c := range all {
			hay := strings.ToLower(strings.Join([]string{c.Email, c.StoreName, c.Website, c.ManagerName, c.State, c.Country}, " "))
			if !strings.Contains(hay, q) {
				continue
			}
			out = append(out, gin.H{"id": c.ID, "email": c.Email, "store_name": c.StoreName, "website": c.Website,
				"contact": c.ManagerName, "country": c.Country, "state": c.State, "intent_score": c.Score,
				"fit_score": c.FitScore, "ai_summary": c.AISummary})
			if len(out) >= clampLimit(limit, 20, 100) {
				break
			}
		}
		return gin.H{"customers": out}, nil

	case "list_replies":
		limit, err := argInt(args, "limit", 30)
		if err != nil {
			return nil, err
		}
		unreadOnly, _ := args["unread_only"].(bool)
		list, err := mine.ListInboundReplies(300)
		if err != nil {
			return nil, err
		}
		out := []gin.H{}
		for _, r := range list {
			if unreadOnly && r.IsRead {
				continue
			}
			preview := []rune(r.Body)
			if len(preview) > 200 {
				preview = append(preview[:200], '…')
			}
			out = append(out, gin.H{"id": r.ID, "from": r.ContactEmail, "from_name": r.FromName, "subject": r.Subject,
				"campaign": r.CampaignName, "received_at": fmtTimeVal(r.ReceivedAt), "unread": !r.IsRead,
				"answered": r.AnsweredAt != nil, "preview": string(preview),
				"category": r.Category, "category_label": services.ReplyCategoryLabel(r.Category)})
			if len(out) >= clampLimit(limit, 30, 300) {
				break
			}
		}
		rs, err := mine.ResolveSettings(h.cfg)
		if err != nil {
			return nil, err
		}
		ready := rs.IMAPHost != "" && rs.IMAPUser != "" && rs.IMAPPass != ""
		return gin.H{"replies": out, "mailbox_connected": ready}, nil

	case "get_reply":
		id, err := argInt(args, "id", 0)
		if err != nil {
			return nil, err
		}
		r, err := mine.GetInboundReply(id)
		if err != nil {
			return nil, fmt.Errorf("回信 %d 不存在", id)
		}
		answers, _ := mine.ListInboundAnswers(id)
		ans := []gin.H{}
		for _, a := range answers {
			ans = append(ans, gin.H{"sent_at": fmtTimeVal(a.SentAt), "body": a.Body})
		}
		return gin.H{"id": r.ID, "from": r.ContactEmail, "from_name": r.FromName, "subject": r.Subject,
			"campaign_id": r.CampaignID, "campaign": r.CampaignName, "received_at": fmtTimeVal(r.ReceivedAt),
			"body": r.Body, "our_replies": ans, "suggested_subject": replySubject(r),
			"category": r.Category, "category_label": services.ReplyCategoryLabel(r.Category)}, nil

	case "get_recent_logs":
		limit, err := argInt(args, "limit", 50)
		if err != nil {
			return nil, err
		}
		source := argStr(args, "source")
		logs, err := h.store.GetSystemLogs(500)
		if err != nil {
			return nil, err
		}
		out := []gin.H{}
		for _, l := range logs {
			if source != "" && l.Source != source {
				continue
			}
			out = append(out, gin.H{"time": fmtTimeVal(l.CreatedAt), "level": l.Level, "source": l.Source, "message": l.Message})
			if len(out) >= clampLimit(limit, 50, 300) {
				break
			}
		}
		return gin.H{"logs": out}, nil

	case "check_email":
		return services.CheckReplyReadiness(argStr(args, "subject"), argStr(args, "html_body")), nil

	case "rewrite_email_for_replies":
		subject, body := argStr(args, "subject"), argStr(args, "html_body")
		if subject == "" || body == "" {
			return nil, fmt.Errorf("请提供主题和正文")
		}
		rs, err := mine.ResolveSettings(h.cfg)
		if err != nil {
			return nil, err
		}
		newSubject, newBody, err := h.deepseekFromSettings(rs).RewriteForReplies(subject, body, rs.ProductContext, rs.SenderName)
		if err != nil {
			return nil, err
		}
		return gin.H{"before": services.CheckReplyReadiness(subject, body), "subject": newSubject, "html_body": newBody,
			"after": services.CheckReplyReadiness(newSubject, newBody)}, nil

	case "create_campaign_draft":
		return h.mcpCreateDraft(mine, args)

	case "send_campaign":
		id, err := argInt(args, "id", 0)
		if err != nil {
			return nil, err
		}
		code := argStr(args, "confirm_token")
		if code == "" {
			c, err := h.store.GetCampaign(id)
			if err != nil {
				return nil, fmt.Errorf("活动 %d 不存在", id)
			}
			pending, err := h.store.GetPendingRecipients(id)
			if err != nil {
				return nil, err
			}
			if len(pending) == 0 {
				return nil, fmt.Errorf("活动 %d 没有待发送的收件人", id)
			}
			sample := []string{}
			for i, r := range pending {
				if i >= 10 {
					break
				}
				sample = append(sample, r.Email)
			}
			from := ""
			if st, err := h.store.CampaignSender(id); err == nil {
				if rs, err := st.ResolveSettings(h.cfg); err == nil {
					from = rs.SMTPFrom
				}
			}
			q, err := h.campaignQuota(id)
			if err != nil {
				return nil, err
			}
			return gin.H{
				"daily_limit_note": limitPlanText(q, len(pending)),
				"preview":          true, "campaign_id": id, "name": c.Name, "subject": c.Subject, "from": from,
				"will_send_to": len(pending), "sample_recipients": sample,
				"confirm_token": h.mcpConfirm.issue(u.ID, "send_campaign", args),
				"next_step":     "把以上信息给用户确认；用户同意后，带上 confirm_token 和相同的 id 再调用 send_campaign。确认码 10 分钟内有效。",
			}, nil
		}
		if !h.mcpConfirm.consume(u.ID, code, "send_campaign", args) {
			return nil, fmt.Errorf("确认码无效、已用过、已过期，或参数和预览时不同。请重新调用一次（不带 confirm_token）获取预览")
		}
		n, _, err := h.startCampaignSend(id)
		if err != nil {
			return nil, err
		}
		_ = h.store.AddSystemLog("info", "mcp", fmt.Sprintf("AI agent 通过 MCP 开始发送活动 #%d（%d 封）", id, n))
		if hold, ok := h.holdOf(id); ok {
			return gin.H{"started": false, "campaign_id": id, "message": limitHoldText(hold, time.Now())}, nil
		}
		return gin.H{"started": true, "campaign_id": id, "sending": n, "message": h.sendStartedText(id, n) + "。每分钟最多 30 封"}, nil

	case "reply_to_customer":
		id, err := argInt(args, "reply_id", 0)
		if err != nil {
			return nil, err
		}
		body := argStr(args, "body")
		if body == "" {
			return nil, fmt.Errorf("回复内容不能为空")
		}
		r, err := mine.GetInboundReply(id)
		if err != nil {
			return nil, fmt.Errorf("回信 %d 不存在", id)
		}
		subject := argStr(args, "subject")
		if subject == "" {
			subject = replySubject(r)
		}
		code := argStr(args, "confirm_token")
		if code == "" {
			return gin.H{"preview": true, "to": r.ContactEmail, "subject": subject, "body": body,
				"in_reply_to":   r.Subject,
				"confirm_token": h.mcpConfirm.issue(u.ID, "reply_to_customer", args),
				"next_step":     "把收件人、主题和内容给用户确认；用户同意后，带上 confirm_token 和完全相同的参数再调用 reply_to_customer。",
			}, nil
		}
		if !h.mcpConfirm.consume(u.ID, code, "reply_to_customer", args) {
			return nil, fmt.Errorf("确认码无效、已用过、已过期，或内容和预览时不同。请重新调用一次（不带 confirm_token）获取预览")
		}
		if err := h.sendCustomerReply(mine, r, subject, body, " MCP（AI agent）", true, nil); err != nil {
			return nil, err
		}
		return gin.H{"sent": true, "to": r.ContactEmail, "subject": subject}, nil
	}
	return nil, errUnknownTool
}

func (h *Handler) mcpCreateDraft(mine *store.Store, args map[string]interface{}) (interface{}, error) {
	name, subject, body := argStr(args, "name"), argStr(args, "subject"), argStr(args, "html_body")
	if name == "" || subject == "" || body == "" {
		return nil, fmt.Errorf("活动名称、主题和正文都要填")
	}
	raw, _ := args["recipients"].([]interface{})
	if len(raw) == 0 {
		return nil, fmt.Errorf("至少要有一个收件人")
	}
	if len(raw) > 2000 {
		return nil, fmt.Errorf("一次最多 2000 个收件人")
	}
	type rcpt struct{ email, name string }
	seen := map[string]bool{}
	var list []rcpt
	var skipped []string
	for _, item := range raw {
		m, _ := item.(map[string]interface{})
		email := strings.ToLower(argStr(m, "email"))
		if !strings.Contains(email, "@") || strings.ContainsAny(email, " \t\r\n,;<>") {
			skipped = append(skipped, email)
			continue
		}
		if seen[email] {
			continue
		}
		seen[email] = true
		list = append(list, rcpt{email, argStr(m, "name")})
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("没有有效的收件人邮箱")
	}
	id, err := mine.CreateCampaign(name, subject, body, false, models.CampaignSourceManual)
	if err != nil {
		return nil, err
	}
	for _, r := range list {
		if err := h.store.AddRecipient(id, r.email, r.name, services.NewTrackingToken()); err != nil {
			return nil, err
		}
	}
	_ = h.store.AddSystemLog("info", "mcp", fmt.Sprintf("AI agent 通过 MCP 新建了草稿活动 #%d「%s」，%d 个收件人", id, name, len(list)))
	return gin.H{"campaign_id": id, "status": "draft", "recipients": len(list), "skipped_invalid": skipped,
		"check":     services.CheckReplyReadiness(subject, body),
		"next_step": "草稿已建好，不会自动发送。可以用 send_campaign 发送（需要用户确认），或让用户在网页上打开活动检查。"}, nil
}

// unknownMCPArgs 返回工具参数里 schema 没有的名字，以及允许的参数名。
func unknownMCPArgs(tool string, args map[string]interface{}) (bad, allowed []string) {
	for _, t := range mcpTools() {
		if t["name"] != tool {
			continue
		}
		props, _ := t["inputSchema"].(gin.H)["properties"].(gin.H)
		for k := range props {
			allowed = append(allowed, k)
		}
		sort.Strings(allowed)
		for k := range args {
			if _, ok := props[k]; !ok {
				bad = append(bad, k)
			}
		}
		sort.Strings(bad)
		return bad, allowed
	}
	return nil, nil
}
