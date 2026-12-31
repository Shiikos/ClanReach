package handlers

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"clanreach/internal/models"
	"clanreach/internal/services"
	"clanreach/internal/store"
)

// 通话助手的设置（存在 app_settings）。
const (
	keyAssistOff     = "call_assist_off"  // "1" = 关掉
	keyAssistASRKey  = "call_asr_key"     // DeepSeek 语音识别密钥；空 = 用 AI 设置里的 DeepSeek 密钥
	keyAssistAI      = "call_ai_provider" // "" 和写信一样 / analysis 和分析一样 / deepseek / openai / gemini
	keyAssistAIKey   = "call_ai_key"
	keyAssistAIModel = "call_ai_model"
	keyAssistAIBase  = "call_ai_base_url"
)

func (h *Handler) setting(key string) string {
	v, _ := h.store.GetSetting(key)
	return strings.TrimSpace(v)
}

// assistASRKey：单独填的优先，否则借用 AI 设置里的 DeepSeek 密钥。
func (h *Handler) assistASRKey(rs *store.RuntimeSettings) (key, from string) {
	if k := h.setting(keyAssistASRKey); k != "" {
		return k, "own"
	}
	if rs == nil {
		return "", ""
	}
	return rs.DeepSeekOfficialKey()
}

// assistAI 返回翻译和出建议用的模型。
func (h *Handler) assistAI(rs *store.RuntimeSettings) *services.DeepSeekClient {
	switch p := h.setting(keyAssistAI); p {
	case "analysis":
		return AIClientFromSettings(rs)
	case services.AIProviderDeepSeek, services.AIProviderOpenAI, services.AIProviderGemini:
		key := h.setting(keyAssistAIKey)
		if key == "" && p == services.AIProviderDeepSeek {
			key, _ = h.assistASRKey(rs)
		}
		return &services.DeepSeekClient{APIKey: key, Model: h.setting(keyAssistAIModel), AIProvider: p, BaseURL: h.setting(keyAssistAIBase)}
	default:
		return AIClientFromSettings(rs).ForWriting()
	}
}

// assistDeps 按现在的设置准备一通电话的助手；没开或缺密钥时 ok=false。
func (h *Handler) assistDeps(c *gin.Context) (services.AssistDeps, bool) {
	if h.setting(keyAssistOff) == "1" {
		return services.AssistDeps{}, false
	}
	rs, err := h.mySettings(c)
	if err != nil {
		return services.AssistDeps{}, false
	}
	asrKey, _ := h.assistASRKey(rs)
	if asrKey == "" {
		return services.AssistDeps{}, false
	}
	asr := &services.DeepSeekASR{APIKey: asrKey}
	ai := h.assistAI(rs)
	sender, brand := rs.SenderName, firstNonBlank(rs.BrandProfile, rs.ProductContext)
	return services.AssistDeps{
		Transcribe: asr.Transcribe,
		Translate:  ai.AssistTranslate,
		Suggest: func(accountID int64, purpose string, lines []services.AssistLine, avoid []services.AssistReply) ([]services.AssistReply, error) {
			return ai.AssistSuggest(h.assistStoreContext(accountID), sender, brand, purpose, lines, avoid)
		},
		Save: func(logID, accountID int64, l services.AssistLine) {
			if logID == 0 {
				return
			}
			if err := h.store.AddCallTranscriptLine(store.CallTranscriptLine{CallLogID: logID, AccountID: accountID, Seq: l.ID, AtMs: l.AtMs, Text: l.Text, Trans: l.Trans, Trans2: l.Trans2, Lang: l.Lang, Who: l.Who}); err != nil {
				_ = h.store.AddSystemLog("warning", "phone", "通话文字稿没存上："+err.Error())
			}
		},
	}, true
}

// assistReady：通话助手开着、也有语音识别密钥。
func (h *Handler) assistReady(c *gin.Context) bool {
	_, ok := h.assistDeps(c)
	return ok
}

// assistStoreContext 把这家店的资料整理给 AI 看（建议回复用）。
func (h *Handler) assistStoreContext(accountID int64) string {
	if accountID <= 0 {
		return ""
	}
	d, err := h.customerPanelData(accountID)
	if err != nil {
		return ""
	}
	info := map[string]any{"name": d["Name"]}
	if acc, err := h.store.GetAccountByID(accountID); err == nil {
		info["country"], info["state"], info["website"] = acc.Country, acc.State, acc.Website
	}
	info["store_extra"] = d["Extra"]
	info["is_existing_customer"] = d["Dealer"]
	info["status"] = d["StatusLabel"]
	if n, _ := d["Notes"].(string); n != "" {
		info["our_notes"] = n
	}
	if p, ok := d["Primary"].(*models.Contact); ok && p != nil && p.AISummary != "" {
		info["ai_summary"] = p.AISummary
	}
	if cts, err := h.store.ListContactsByAccountID(accountID); err == nil {
		var people []map[string]string
		for _, c := range cts {
			people = append(people, map[string]string{"name": c.ManagerName, "email": c.Email})
			if c.AISummary != "" && info["ai_summary"] == nil {
				info["ai_summary"] = c.AISummary
			}
		}
		info["contacts"] = people
	}
	info["recent_history"] = d["Events"]
	if r, _ := h.store.ResearchReport(accountID); r != "" {
		info["research"] = truncateRunesStr(r, 1500)
	}
	b, _ := json.MarshalIndent(info, "", "  ")
	return truncateRunesStr(string(b), 5000)
}

func truncateRunesStr(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// PhoneAssistEvents 通话面板用 SSE 收文字稿和建议回复。
func (h *Handler) PhoneAssistEvents(c *gin.Context) {
	s := h.assist.Get(c.Param("id"), c.Query("lease"))
	if s == nil {
		_, ok := h.assistDeps(c)
		msg := "这通电话没有开通话助手"
		if !ok {
			msg = "通话助手没开：到「设置 → 网页电话」填语音识别用的 DeepSeek 密钥"
		}
		c.JSON(http.StatusNotFound, gin.H{"error": msg, "off": !ok})
		return
	}
	ch, cancel := s.Subscribe()
	defer cancel()
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("X-Accel-Buffering", "no")
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	c.Stream(func(w io.Writer) bool {
		select {
		case ev := <-ch:
			c.SSEvent("message", ev)
			return ev.Type != "end"
		case <-ping.C:
			_, _ = io.WriteString(w, ": ping\n\n")
			return true
		case <-c.Request.Context().Done():
			return false
		}
	})
}

// PhoneAssistSuggest「换一批」：马上再给两条不一样的。
func (h *Handler) PhoneAssistSuggest(c *gin.Context) {
	s := h.assist.Get(c.Param("id"), c.GetHeader("X-Phone-Lease"))
	if s == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "这通电话已经结束了"})
		return
	}
	go s.SuggestNow(true)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// PhoneTranscript 一通电话的文字稿。
func (h *Handler) PhoneTranscript(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的记录"})
		return
	}
	l, err := h.store.GetCallLog(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "没有这条通话记录"})
		return
	}
	lines, err := h.store.CallTranscript(id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if lines == nil {
		lines = []store.CallTranscriptLine{}
	}
	c.JSON(http.StatusOK, gin.H{"log": l, "view": callLogView(l), "lines": lines})
}

// assistSettingsView 给设置页用。
func (h *Handler) assistSettingsView() gin.H {
	rs, _ := h.resolveSettings()
	key, from := h.assistASRKey(rs)
	return gin.H{
		"On":        h.setting(keyAssistOff) != "1",
		"HasKey":    key != "",
		"KeyFrom":   from,
		"OwnKey":    h.setting(keyAssistASRKey) != "",
		"AI":        h.setting(keyAssistAI),
		"HasAIKey":  h.setting(keyAssistAIKey) != "",
		"AIModel":   h.setting(keyAssistAIModel),
		"AIBaseURL": h.setting(keyAssistAIBase),
	}
}

// assistSettingsFields 读设置表单里通话助手这一组（表单里带了才存）。
func assistSettingsFields(c *gin.Context, fields map[string]string) {
	if c.PostForm("call_assist_present") != "1" {
		return
	}
	if c.PostForm("call_assist_on") == "1" {
		fields[keyAssistOff] = ""
	} else {
		fields[keyAssistOff] = "1"
	}
	if k := strings.TrimSpace(c.PostForm("call_asr_key")); k != "" {
		fields[keyAssistASRKey] = k
	}
	p := c.PostForm("call_ai_provider")
	switch p {
	case "", "analysis", services.AIProviderDeepSeek, services.AIProviderOpenAI, services.AIProviderGemini:
	default:
		p = ""
	}
	fields[keyAssistAI] = p
	fields[keyAssistAIModel] = strings.TrimSpace(c.PostForm("call_ai_model"))
	fields[keyAssistAIBase] = strings.TrimSpace(c.PostForm("call_ai_base_url"))
	if k := strings.TrimSpace(c.PostForm("call_ai_key")); k != "" {
		fields[keyAssistAIKey] = k
	}
}

// TestAssist「测试通话助手」：送一秒的测试音给语音识别，再让模型翻译一句。
func (h *Handler) TestAssist(c *gin.Context) {
	var req struct {
		ASRKey string `json:"asr_key"`
	}
	_ = c.ShouldBindJSON(&req)
	rs, err := h.resolveSettings()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	key := strings.TrimSpace(req.ASRKey)
	if key == "" {
		key, _ = h.assistASRKey(rs)
	}
	if key == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "先填语音识别用的 DeepSeek 密钥"})
		return
	}
	asr := &services.DeepSeekASR{APIKey: key}
	if _, err := asr.Transcribe(services.PCMToWAV(services.TestTone(8000, 1000), 8000)); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	const sample = "¿Me puede enviar su catálogo?"
	tr, err := h.assistAI(rs).AssistTranslate(sample)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "语音识别可以用，但翻译用的模型出错：" + err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "message": "语音识别可以用；翻译试了一句西语：" + sample + " → " + tr.Zh + " / " + tr.En})
}
