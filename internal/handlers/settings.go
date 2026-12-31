package handlers

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

type settingsView struct {
	AutoGradeDaily         int
	TrialOn, TrialLocked   bool
	TrialEmail             string
	SendIntervalS          string
	Industry               string
	IndustryGoods          string
	IndustryCustomer       string
	Timezone               string
	MCPEnabled             bool
	MCPURL                 string
	HasGeminiKey           bool
	GeminiModel            string
	HasVertexKey           bool
	VertexProject          string
	VertexLocation         string
	VertexModel            string
	AIWritingModel         string
	WritingProvider        string
	HasWritingKey          bool
	WritingBaseURL         string
	WritingAzureEndpoint   string
	WritingAzureAPIVersion string
	WritingVertexProject   string
	WritingVertexLocation  string
	VertexAccount          string
	BaseURL                string
	DeepSeekModel          string
	HasDeepSeekKey         bool
	AIProvider             string
	AzureEndpoint          string
	AzureDeploy            string
	AzureAPIVersion        string
	ProductContext         string
	SerperAPIKey           string
	HasSerperKey           bool
	SearchProvider         string
	TavilyAPIKey           string
	HasTavilyKey           bool
	HasDeepSeekSearch      bool // 单独填过 DeepSeek 搜索的秘钥
	DeepSeekSearchFromAI   bool // 没单独填，可以用 AI 的
	ExaAPIKey              string
	HasExaKey              bool
	StoreLeadsAPIKey       string
	HasStoreLeadsKey       bool
	HunterAPIKey           string
	HasHunterKey           bool
	GooglePlacesAPIKey     string
	HasGooglePlacesKey     bool
	BrandReferenceURL      string
	BrandProfile           string
	SalesEmails            string
	UnsubscribeLink        bool
	PostalAddress          string
}

func (h *Handler) ShowSettings(c *gin.Context) {
	rs, err := h.resolveSettings()
	if err != nil {
		c.String(http.StatusInternalServerError, "加载设置失败: %v", err)
		return
	}

	saved := c.Query("saved") == "1"
	h.page(c, http.StatusOK, "settings.html", gin.H{
		"SessionIdle": firstNonBlank(h.setting(keySessionIdleHours), "12"), "SessionMax": firstNonBlank(h.setting(keySessionMaxDays), "7"), "Proxies": h.proxySetting(),
		"RPID": firstNonBlank(h.cfg.WebAuthnRPID, h.setting(keyRPID)), "RPOrigins": firstNonBlank(strings.Join(h.cfg.WebAuthnOrigins, ", "), h.setting(keyRPOrigins)), "RPLocked": h.cfg.WebAuthnRPID != "",
		"Title":        "系统设置",
		"Saved":        saved,
		"NoSearch":     c.Query("nosearch") == "1",
		"Troubles":     h.health.Troubles(),
		"OfferLibrary": h.offerLibraryText(),
		"Offers":       h.offerViews(),
		"Zones":        zoneOptions(rs.Timezone, time.Now()),
		"Settings": settingsView{
			AutoGradeDaily: rs.AutoGradeDaily, TrialOn: rs.TrialOn, TrialLocked: rs.TrialLocked, TrialEmail: rs.TrialEmail,
			SendIntervalS: strconv.FormatFloat(float64(max(rs.SendIntervalMs, services.MinSendIntervalMs))/1000, 'f', -1, 64),
			Industry:      rs.Industry, IndustryGoods: rs.IndustryGoods, IndustryCustomer: rs.IndustryCustomer, Timezone: rs.Timezone,
			BaseURL:                rs.BaseURL,
			DeepSeekModel:          rs.DeepSeekModel,
			HasDeepSeekKey:         store.HasSecret(rs.DeepSeekAPIKey),
			AIProvider:             rs.AIProvider,
			AzureEndpoint:          rs.AzureEndpoint,
			AzureDeploy:            rs.AzureDeploy,
			AzureAPIVersion:        rs.AzureAPIVersion,
			ProductContext:         rs.ProductContext,
			SerperAPIKey:           rs.SerperAPIKey,
			HasSerperKey:           store.HasSecret(rs.SerperAPIKey),
			SearchProvider:         rs.SearchProvider,
			TavilyAPIKey:           rs.TavilyAPIKey,
			HasTavilyKey:           store.HasSecret(rs.TavilyAPIKey),
			HasDeepSeekSearch:      store.HasSecret(rs.DeepSeekSearchKey),
			DeepSeekSearchFromAI:   officialKey(rs) != "",
			ExaAPIKey:              rs.ExaAPIKey,
			HasExaKey:              store.HasSecret(rs.ExaAPIKey),
			StoreLeadsAPIKey:       rs.StoreLeadsAPIKey,
			HasStoreLeadsKey:       store.HasSecret(rs.StoreLeadsAPIKey),
			HunterAPIKey:           rs.HunterAPIKey,
			HasHunterKey:           store.HasSecret(rs.HunterAPIKey),
			GooglePlacesAPIKey:     rs.GooglePlacesAPIKey,
			HasGooglePlacesKey:     store.HasSecret(rs.GooglePlacesAPIKey),
			BrandReferenceURL:      rs.BrandReferenceURL,
			BrandProfile:           rs.BrandProfile,
			SalesEmails:            strings.Join(rs.SalesEmails, "\n"),
			UnsubscribeLink:        rs.UnsubscribeLink,
			PostalAddress:          rs.PostalAddress,
			HasGeminiKey:           store.HasSecret(rs.GeminiAPIKey),
			GeminiModel:            rs.GeminiModel,
			HasVertexKey:           store.HasSecret(rs.VertexCredentials),
			VertexProject:          rs.VertexProject,
			VertexLocation:         rs.VertexLocation,
			VertexModel:            rs.VertexModel,
			AIWritingModel:         rs.AIWritingModel,
			WritingProvider:        rs.WritingProvider,
			HasWritingKey:          store.HasSecret(rs.WritingAPIKey),
			WritingBaseURL:         rs.WritingBaseURL,
			WritingAzureEndpoint:   rs.WritingAzureEndpoint,
			WritingAzureAPIVersion: rs.WritingAzureAPIVersion,
			WritingVertexProject:   rs.WritingVertexProject,
			WritingVertexLocation:  rs.WritingVertexLocation,
			VertexAccount:          vertexAccountLabel(rs.VertexCredentials),
			MCPEnabled:             h.auth != nil && h.auth.HasAPIToken(c.Request.Context(), currentUser(c).ID),
			MCPURL:                 strings.TrimRight(rs.BaseURL, "/") + "/mcp",
		},
		"Phone":          h.phoneSettingsView(),
		"Assist":         h.assistSettingsView(),
		"IsLocalBaseURL": services.IsLocalBaseURL(rs.BaseURL),
	})
}

// 未勾选的复选框不会出现在表单里，需显式存 "0" 覆盖旧值。
func checkboxValue(v string) string {
	if v == "" {
		return "0"
	}
	return "1"
}

func (h *Handler) SaveSettings(c *gin.Context) {
	searchChanged := c.PostForm("search_provider") != h.setting(store.KeySearchProvider)
	deepseekKey := c.PostForm("deepseek_api_key")

	fields := map[string]string{
		store.KeyBaseURL:           c.PostForm("base_url"),
		store.KeyDeepSeekModel:     c.PostForm("deepseek_model"),
		store.KeyAIProvider:        c.PostForm("ai_provider"),
		store.KeyAzureEndpoint:     c.PostForm("azure_endpoint"),
		store.KeyAzureDeploy:       c.PostForm("azure_deployment"),
		store.KeyAzureAPIVersion:   c.PostForm("azure_api_version"),
		store.KeyProductContext:    c.PostForm("product_context"),
		store.KeySearchProvider:    c.PostForm("search_provider"),
		store.KeyBrandReferenceURL: c.PostForm("brand_reference_url"),
		store.KeyBrandProfile:      c.PostForm("brand_profile"),
		store.KeyGeminiModel:       strings.TrimSpace(c.PostForm("gemini_model")),
		store.KeyVertexProject:     strings.TrimSpace(c.PostForm("vertex_project")),
		store.KeyVertexLocation:    strings.TrimSpace(c.PostForm("vertex_location")),
		store.KeyVertexModel:       strings.TrimSpace(c.PostForm("vertex_model")),
		store.KeyAIWritingModel:    strings.TrimSpace(c.PostForm("ai_writing_model")),
	}
	// 写信用的服务商：只有表单里带了这一组才存，避免别的表单把它清掉。
	if wp, ok := c.GetPostForm("writing_ai_provider"); ok {
		switch wp {
		case "", "deepseek", "azure", "gemini", "vertex", "openai":
		default:
			wp = ""
		}
		fields[store.KeyWritingProvider] = wp
		fields[store.KeyWritingBaseURL] = strings.TrimSpace(c.PostForm("writing_ai_base_url"))
		fields[store.KeyWritingAzureEndpoint] = strings.TrimSpace(c.PostForm("writing_azure_endpoint"))
		fields[store.KeyWritingAzureAPIVersion] = strings.TrimSpace(c.PostForm("writing_azure_api_version"))
		fields[store.KeyWritingVertexProject] = strings.TrimSpace(c.PostForm("writing_vertex_project"))
		fields[store.KeyWritingVertexLocation] = strings.TrimSpace(c.PostForm("writing_vertex_location"))
		if key := strings.TrimSpace(c.PostForm("writing_ai_key")); key != "" {
			if wp == "vertex" {
				if _, err := services.ParseServiceAccountKey(key); err != nil {
					c.String(http.StatusBadRequest, "写信用的 Vertex AI 服务账号密钥有问题：%v。请返回重新粘贴。", err)
					return
				}
			}
			fields[store.KeyWritingAPIKey] = key
		}
	}
	// Vertex 服务账号密钥：保存前先检查是不是可用的 JSON，避免存了以后调用才报错。
	if raw := strings.TrimSpace(c.PostForm("vertex_credentials")); raw != "" {
		if _, err := services.ParseServiceAccountKey(raw); err != nil {
			c.String(http.StatusBadRequest, "Vertex AI 服务账号密钥有问题：%v。请返回重新粘贴从 GCP 下载的 JSON 文件内容。", err)
			return
		}
		fields[store.KeyVertexCredentials] = raw
	}
	if lib, ok := c.GetPostForm("offer_library"); ok {
		lib = strings.TrimSpace(lib)
		if lib != "" && len(services.ParseOffers(lib)) == 0 {
			c.String(http.StatusBadRequest, "报价诱饵库的格式不对：每行写「名字：整句」，比如「样品：Happy to send a few samples first.」。请返回修改。")
			return
		}
		fields[offerLibraryKey] = lib
	}
	// 行业和时区：只有表单里带了才存。
	if tmpl, ok := c.GetPostForm("industry"); ok {
		if tmpl != services.IndustryJewelry {
			tmpl = services.IndustryGeneric
		}
		fields[store.KeyIndustry] = tmpl
		// 这两项只给「通用」用；选了珠宝就清掉，免得把模板盖住。
		goods, customer := "", ""
		if tmpl == services.IndustryGeneric {
			goods, customer = strings.TrimSpace(c.PostForm("industry_goods")), strings.TrimSpace(c.PostForm("industry_customer"))
		}
		fields[store.KeyIndustryGoods], fields[store.KeyIndustryCustomer] = goods, customer
	}
	if tz, ok := c.GetPostForm("timezone"); ok {
		if err := services.SetScheduleTimezone(tz); err != nil {
			c.String(http.StatusBadRequest, "%v。请返回修改。", err)
			return
		}
		fields[store.KeyTimezone] = strings.TrimSpace(tz)
	}
	if _, ok := c.GetPostForm("sales_emails"); ok {
		fields[store.KeySalesEmails] = strings.Join(store.SplitEmails(c.PostForm("sales_emails")), "\n")
	}
	if v, ok := c.GetPostForm("postal_address"); ok {
		fields[store.KeyPostalAddress] = strings.TrimSpace(v)
	}
	if c.PostForm("unsubscribe_present") == "1" {
		fields[store.KeyUnsubscribeLink] = checkboxValue(c.PostForm("unsubscribe_link"))
	}
	if key := strings.TrimSpace(c.PostForm("gemini_api_key")); key != "" {
		fields[store.KeyGeminiAPIKey] = key
	}
	// 网页电话：只有表单里带了这一组才存；密码留空表示不改。
	if c.PostForm("hideck_present") == "1" {
		fields[keyHiDeckURL] = strings.TrimRight(strings.TrimSpace(c.PostForm("hideck_url")), "/")
		fields[keyHiDeckUser] = strings.TrimSpace(c.PostForm("hideck_user"))
		if p := c.PostForm("hideck_pass"); p != "" {
			fields[keyHiDeckPass] = p
		}
		if v, ok := c.GetPostForm("hideck_device"); ok {
			fields[keyHiDeckDevice] = firstNonBlank(strings.TrimSpace(v), "auto")
		}
	}

	if err := h.moreSettingsFields(c, fields); err != nil {
		c.String(http.StatusBadRequest, "%v。请返回修改。", err)
		return
	}
	if clearSecrets(c, fields) {
		searchChanged = true
	}
	assistSettingsFields(c, fields)

	for k, v := range fields {
		if err := h.store.SetSetting(k, v); err != nil {
			c.String(http.StatusInternalServerError, "保存设置失败: %v", err)
			return
		}
	}

	if deepseekKey != "" {
		if err := h.store.SetSetting(store.KeyDeepSeekAPIKey, deepseekKey); err != nil {
			c.String(http.StatusInternalServerError, "保存设置失败: %v", err)
			return
		}
	}
	for key, val := range map[string]string{
		store.KeySerperAPIKey:       c.PostForm("serper_api_key"),
		store.KeyTavilyAPIKey:       c.PostForm("tavily_api_key"),
		store.KeyDeepSeekSearchKey:  c.PostForm("deepseek_search_key"),
		store.KeyExaAPIKey:          c.PostForm("exa_api_key"),
		store.KeyStoreLeadsAPIKey:   c.PostForm("store_leads_api_key"),
		store.KeyHunterAPIKey:       c.PostForm("hunter_api_key"),
		store.KeyGooglePlacesAPIKey: c.PostForm("google_places_api_key"),
	} {
		if val != "" {
			if err := h.store.SetSetting(key, val); err != nil {
				c.String(http.StatusInternalServerError, "保存设置失败: %v", err)
				return
			}
			searchChanged = true
		}
	}

	// 换了搜索服务或秘钥：旧的提示不算数了，之前没评出来的店也重新来。
	if searchChanged {
		h.health.Reset()
		if err := h.store.ResetGradeTries(); err != nil {
			log.Printf("[Grade] 重新排没评出来的店失败: %v", err)
		}
	}

	if rs, err := h.resolveSettings(); err == nil {
		if err := ApplyRuntime(rs); err != nil {
			log.Printf("[Settings] %v", err)
		}
	}
	to := "/settings?saved=1"
	if rs, err := h.resolveSettings(); err == nil && services.NewWebSearchProvider(h.researchOptions(rs)) == nil {
		to += "&nosearch=1"
	}
	c.Redirect(http.StatusSeeOther, to)
}

func (h *Handler) TestPlaces(c *gin.Context) {
	rs, err := h.resolveSettings()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if rs.GooglePlacesAPIKey == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请先配置 Google Places API Key"})
		return
	}

	gp := &services.GooglePlacesClient{APIKey: rs.GooglePlacesAPIKey}
	results, err := gp.SearchStoresInRegion("USA", "Texas", 1)
	h.health.Report(services.PlacesService, err)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	msg := fmt.Sprintf("Places API 连接正常（测试查询返回 %d 条结果）", len(results))
	c.JSON(http.StatusOK, gin.H{"message": msg})
}

func (h *Handler) TestHunter(c *gin.Context) {
	rs, err := h.resolveSettings()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if rs.HunterAPIKey == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请先配置 Hunter API Key"})
		return
	}

	client := &services.HunterClient{APIKey: rs.HunterAPIKey}
	emails, err := client.DomainSearch("stripe.com", 1)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	msg := "Hunter API 连接正常"
	if len(emails) > 0 {
		msg += fmt.Sprintf("（测试域名返回 %d 个邮箱）", len(emails))
	}
	c.JSON(http.StatusOK, gin.H{"message": msg})
}

// vertexAccountLabel 显示已保存的服务账号邮箱，方便确认用的是哪个账号（不显示私钥）。
func vertexAccountLabel(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	var k struct {
		ClientEmail string `json:"client_email"`
	}
	if json.Unmarshal([]byte(raw), &k) != nil {
		return ""
	}
	return k.ClientEmail
}

// TestAI 用已保存的 AI 设置发一个简单请求，确认密钥和模型能用。
func (h *Handler) TestAI(c *gin.Context) {
	rs, err := h.resolveSettings()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	ai := AIClientFromSettings(rs)
	model, reply, err := ai.Ping()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "分析用模型连接失败：" + err.Error()})
		return
	}
	msg := fmt.Sprintf("AI 连接正常。分析用模型 %s", model)
	wModel, _, werr := ai.PingWriting()
	switch {
	case werr != nil:
		c.JSON(http.StatusBadRequest, gin.H{"error": msg + "；写信用模型连接失败：" + werr.Error()})
		return
	case wModel != "" && ai.Writer != nil:
		msg += fmt.Sprintf("；写信用的 %s 模型 %s 也能用。", writingProviderLabel(ai.Writer.AIProvider), wModel)
	case wModel != "":
		msg += fmt.Sprintf("，写信用模型 %s，都能用。", wModel)
	default:
		msg += "，写信也用它。"
	}
	_ = reply
	c.JSON(http.StatusOK, gin.H{"message": msg})
}

func writingProviderLabel(p string) string {
	switch p {
	case "azure":
		return "Azure OpenAI"
	case "gemini":
		return "Gemini"
	case "vertex":
		return "Vertex AI"
	case "openai":
		return "OpenAI 兼容接口"
	}
	return "DeepSeek"
}

// smtpProviderName 按 SMTP 服务器认出是哪家邮箱，给设置页和引导页显示。
func smtpProviderName(host string) string {
	h := strings.ToLower(host)
	switch {
	case h == "":
		return ""
	case strings.Contains(h, "office365") || strings.Contains(h, "outlook"):
		return "Microsoft 365"
	case strings.Contains(h, "gmail") || strings.Contains(h, "google"):
		return "Gmail"
	case strings.Contains(h, "exmail.qq"):
		return "腾讯企业邮"
	case strings.Contains(h, "qq.com"):
		return "QQ 邮箱"
	case strings.Contains(h, "163.com"):
		return "网易 163"
	}
	return host
}

func officialKey(rs *store.RuntimeSettings) string {
	k, _ := rs.DeepSeekOfficialKey()
	return k
}
