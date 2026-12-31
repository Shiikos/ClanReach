package store

import (
	"database/sql"
	"fmt"
	"strconv"
	"strings"

	"clanreach/config"
)

const (
	KeySMTPHost           = "smtp_host"
	KeySMTPPort           = "smtp_port"
	KeySMTPUser           = "smtp_user"
	KeySMTPPass           = "smtp_pass"
	KeySMTPFrom           = "smtp_from"
	KeyBaseURL            = "base_url"
	KeySendIntervalMs     = "send_interval_ms"
	KeyDeepSeekAPIKey     = "deepseek_api_key"
	KeyDeepSeekModel      = "deepseek_model"
	KeySMTPSecurity       = "smtp_security"
	KeySMTPAuth           = "smtp_auth"
	KeyIMAPHost           = "imap_host"
	KeyIMAPPort           = "imap_port"
	KeyIMAPUser           = "imap_user"
	KeyIMAPPass           = "imap_pass"
	KeySaveToSent         = "save_to_sent"
	KeyAIProvider         = "ai_provider"
	KeyAzureEndpoint      = "azure_endpoint"
	KeyAzureDeploy        = "azure_deployment"
	KeyAzureAPIVersion    = "azure_api_version"
	KeyProductContext     = "product_context"
	KeySerperAPIKey       = "serper_api_key"
	KeySearchProvider     = "search_provider"
	KeyTavilyAPIKey       = "tavily_api_key"
	KeyExaAPIKey          = "exa_api_key"
	KeyDeepSeekSearchKey  = "deepseek_search_key"
	KeyStoreLeadsAPIKey   = "store_leads_api_key"
	KeyHunterAPIKey       = "hunter_api_key"
	KeyGooglePlacesAPIKey = "google_places_api_key"
	KeyBrandReferenceURL  = "brand_reference_url"
	KeyBrandProfile       = "brand_profile"
	KeySenderName         = "sender_name"
	KeyGeminiAPIKey       = "gemini_api_key"
	KeyGeminiModel        = "gemini_model"
	KeyVertexCredentials  = "vertex_credentials"
	KeyVertexProject      = "vertex_project"
	KeyVertexLocation     = "vertex_location"
	KeyVertexModel        = "vertex_model"
	KeyAIWritingModel     = "ai_writing_model"
	// 写信、改信、起草回复单独用的服务商；留空就和分析用同一家。模型仍是 ai_writing_model。
	KeyWritingProvider        = "writing_ai_provider"
	KeyWritingAPIKey          = "writing_ai_key"
	KeyWritingBaseURL         = "writing_ai_base_url"
	KeyWritingAzureEndpoint   = "writing_azure_endpoint"
	KeyWritingAzureAPIVersion = "writing_azure_api_version"
	KeyWritingVertexProject   = "writing_vertex_project"
	KeyWritingVertexLocation  = "writing_vertex_location"
	KeySalesEmails            = "sales_emails"
	KeyEmailSignature         = "email_signature"
	KeyUnsubscribeLink        = "unsubscribe_link"
	KeyOnboardingDone         = "onboarding_done"
	KeyIndustry               = "industry"          // 行业模板：generic 或 jewelry
	KeyIndustryGoods          = "industry_goods"    // 卖什么，英文；留空按模板
	KeyIndustryCustomer       = "industry_customer" // 客户类型，英文；留空按模板
	KeyTimezone               = "timezone"
	KeyAutoGradeDaily         = "auto_grade_daily"
	KeyPostalAddress          = "postal_address"
	KeyTrialOn                = "trial_on"    // 试用模式："1" = 打开
	KeyTrialEmail             = "trial_email" // 试用模式下所有信只发到这里
)

// Cleared 表示使用者在设置页清除了这一项。和空着不同：空着会用环境变量里的初始值，清除了就是没有。
const Cleared = "__cleared__"

type RuntimeSettings struct {
	AutoGradeDaily int // 每天自动评级的上限，0 = 不自动评
	// 试用模式：信只发到 TrialEmail，电话只许拨白名单。TrialLocked 表示由环境变量打开，页面上关不掉。
	TrialOn, TrialLocked   bool
	TrialEmail             string
	BaseURL                string
	SMTPHost               string
	SMTPPort               int
	SMTPUser               string
	SMTPPass               string
	SMTPFrom               string
	SMTPSecurity           string
	SMTPAuth               string
	DeepSeekAPIKey         string
	DeepSeekModel          string
	SendIntervalMs         int
	IMAPHost               string
	IMAPPort               int
	IMAPUser               string
	IMAPPass               string
	SaveToSent             bool
	AIProvider             string
	AzureEndpoint          string
	AzureDeploy            string
	AzureAPIVersion        string
	ProductContext         string
	SerperAPIKey           string
	SearchProvider         string
	TavilyAPIKey           string
	DeepSeekSearchKey      string // 单独填的；留空时看 SearchKeyForDeepSeek
	ExaAPIKey              string
	StoreLeadsAPIKey       string
	HunterAPIKey           string
	GooglePlacesAPIKey     string
	BrandReferenceURL      string
	BrandProfile           string
	SenderName             string
	GeminiAPIKey           string
	GeminiModel            string
	VertexCredentials      string
	VertexProject          string
	VertexLocation         string
	VertexModel            string
	AIWritingModel         string
	WritingProvider        string
	WritingAPIKey          string
	WritingBaseURL         string
	WritingAzureEndpoint   string
	WritingAzureAPIVersion string
	WritingVertexProject   string
	WritingVertexLocation  string
	// 转给销售的收件人，逗号或换行分隔。
	SalesEmails []string
	// 每封信末尾自动加的签名（纯文本，可多行）和是否加退订链接。
	EmailSignature   string
	UnsubscribeLink  bool
	OnboardingDone   bool
	Industry         string
	IndustryGoods    string
	IndustryCustomer string
	Timezone         string
	PostalAddress    string // 群发信末尾的寄件地址
}

func (s *Store) GetSetting(key string) (string, error) {
	var value string
	err := s.db.QueryRow(`SELECT value FROM app_settings WHERE key = ?`, key).Scan(&value)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return s.openSetting(key, value)
}

func (s *Store) SetSetting(key, value string) error {
	value, err := s.sealSetting(key, value)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(
		`INSERT INTO app_settings (key, value) VALUES (?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		key, value,
	)
	return err
}

func (s *Store) GetAllSettings() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT key, value FROM app_settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]string)
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		if v, err = s.openSetting(k, v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

func (s *Store) ResolveSettings(base *config.Config) (*RuntimeSettings, error) {
	dbSettings, err := s.GetAllSettings()
	if err != nil {
		return nil, err
	}

	get := func(key, fallback string) string {
		switch v := strings.TrimSpace(dbSettings[key]); v {
		case "":
			return fallback
		case Cleared:
			return ""
		default:
			return v
		}
	}
	autoGrade, _ := strconv.Atoi(get(KeyAutoGradeDaily, strconv.Itoa(base.AutoGradeDaily)))
	trialOn, trialEmail := get(KeyTrialOn, "0") == "1", get(KeyTrialEmail, "")
	if base.TestRedirectAllMailTo != "" {
		trialOn, trialEmail = true, base.TestRedirectAllMailTo
	}

	intervalStr := get(KeySendIntervalMs, strconv.Itoa(base.SendIntervalMs))
	interval, _ := strconv.Atoi(intervalStr)
	if interval == 0 {
		interval = base.SendIntervalMs
	}

	rs := &RuntimeSettings{
		AutoGradeDaily: autoGrade, TrialOn: trialOn, TrialEmail: trialEmail, TrialLocked: base.TestRedirectAllMailTo != "",
		BaseURL:                strings.TrimRight(get(KeyBaseURL, base.BaseURL), "/"),
		DeepSeekAPIKey:         get(KeyDeepSeekAPIKey, base.DeepSeekAPIKey),
		DeepSeekModel:          get(KeyDeepSeekModel, base.DeepSeekModel),
		SendIntervalMs:         interval,
		AIProvider:             getWithDefault(get, KeyAIProvider, "deepseek"),
		AzureEndpoint:          get(KeyAzureEndpoint, ""),
		AzureDeploy:            get(KeyAzureDeploy, ""),
		AzureAPIVersion:        get(KeyAzureAPIVersion, ""),
		ProductContext:         get(KeyProductContext, ""),
		SerperAPIKey:           get(KeySerperAPIKey, ""),
		SearchProvider:         getWithDefault(get, KeySearchProvider, "serper"),
		TavilyAPIKey:           get(KeyTavilyAPIKey, ""),
		ExaAPIKey:              get(KeyExaAPIKey, ""),
		DeepSeekSearchKey:      get(KeyDeepSeekSearchKey, ""),
		StoreLeadsAPIKey:       get(KeyStoreLeadsAPIKey, ""),
		HunterAPIKey:           get(KeyHunterAPIKey, ""),
		GooglePlacesAPIKey:     get(KeyGooglePlacesAPIKey, ""),
		BrandReferenceURL:      get(KeyBrandReferenceURL, ""),
		BrandProfile:           get(KeyBrandProfile, ""),
		GeminiAPIKey:           get(KeyGeminiAPIKey, ""),
		GeminiModel:            get(KeyGeminiModel, ""),
		VertexCredentials:      get(KeyVertexCredentials, ""),
		VertexProject:          get(KeyVertexProject, ""),
		VertexLocation:         getWithDefault(get, KeyVertexLocation, "global"),
		VertexModel:            get(KeyVertexModel, ""),
		AIWritingModel:         get(KeyAIWritingModel, ""),
		WritingProvider:        strings.TrimSpace(get(KeyWritingProvider, "")),
		WritingAPIKey:          get(KeyWritingAPIKey, ""),
		WritingBaseURL:         strings.TrimSpace(get(KeyWritingBaseURL, "")),
		WritingAzureEndpoint:   strings.TrimSpace(get(KeyWritingAzureEndpoint, "")),
		WritingAzureAPIVersion: strings.TrimSpace(get(KeyWritingAzureAPIVersion, "")),
		WritingVertexProject:   strings.TrimSpace(get(KeyWritingVertexProject, "")),
		WritingVertexLocation:  strings.TrimSpace(get(KeyWritingVertexLocation, "")),
		SalesEmails:            SplitEmails(dbSettings[KeySalesEmails]),
		UnsubscribeLink:        get(KeyUnsubscribeLink, "1") != "0",
		OnboardingDone:         dbSettings[KeyOnboardingDone] == "1",
		Industry:               getWithDefault(get, KeyIndustry, "generic"),
		IndustryGoods:          get(KeyIndustryGoods, ""),
		IndustryCustomer:       get(KeyIndustryCustomer, ""),
		Timezone:               get(KeyTimezone, base.Timezone),
		PostalAddress:          get(KeyPostalAddress, ""),
	}
	return rs, s.addMailbox(rs)
}

// addMailbox 填上这个人的邮箱、姓名和签名。没有身份的 Store（见 As）不填。
func (s *Store) addMailbox(rs *RuntimeSettings) error {
	if s.owner == 0 {
		return nil
	}
	if err := s.db.QueryRow(`SELECT name FROM users WHERE id = ?`, s.owner).Scan(&rs.SenderName); err != nil {
		return fmt.Errorf("找不到用户 %d: %w", s.owner, err)
	}
	m, err := s.GetMailbox(s.owner)
	if err != nil || m == nil {
		return err
	}
	if m.SenderName != "" {
		rs.SenderName = m.SenderName
	}
	rs.EmailSignature = m.Signature
	rs.SMTPHost, rs.SMTPPort, rs.SMTPUser, rs.SMTPPass, rs.SMTPFrom = m.SMTPHost, m.SMTPPort, m.SMTPUser, m.SMTPPass, m.From
	rs.SMTPSecurity, rs.SMTPAuth, rs.SaveToSent = m.Security, m.Auth, m.SaveToSent
	rs.IMAPHost, rs.IMAPPort, rs.IMAPUser, rs.IMAPPass = m.IMAPHost, m.IMAPPort, m.IMAPUser, m.imapPass()
	return nil
}

func getWithDefault(get func(string, string) string, key, def string) string {
	v := strings.TrimSpace(get(key, def))
	if v == "" {
		return def
	}
	return v
}

func MaskSecret(value string) string {
	if value == "" {
		return ""
	}
	return "******"
}

func HasSecret(value string) bool {
	return strings.TrimSpace(value) != ""
}

// AIKey 返回当前 AI 提供商用的密钥（Vertex 是服务账号 JSON），为空表示 AI 没配置。
func (rs *RuntimeSettings) AIKey() string {
	switch rs.AIProvider {
	case "gemini":
		return rs.GeminiAPIKey
	case "vertex":
		return rs.VertexCredentials
	default:
		return rs.DeepSeekAPIKey
	}
}

// AIModel 返回当前 AI 提供商的模型名。
func (rs *RuntimeSettings) AIModel() string {
	switch rs.AIProvider {
	case "gemini":
		return rs.GeminiModel
	case "vertex":
		return rs.VertexModel
	default:
		return rs.DeepSeekModel
	}
}

// SplitEmails 把逗号、分号、空白分隔的邮箱拆开，去重、小写。
func SplitEmails(raw string) []string {
	f := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == '，' || r == '；' || r == ' ' || r == '\n' || r == '\r' || r == '\t'
	})
	seen := map[string]bool{}
	var out []string
	for _, e := range f {
		e = strings.ToLower(strings.TrimSpace(e))
		if e == "" || !strings.Contains(e, "@") || seen[e] {
			continue
		}
		seen[e] = true
		out = append(out, e)
	}
	return out
}

// DeepSeekOfficialKey 返回 AI 设置里 DeepSeek 官方的密钥，以及是分析用的还是写信用的。
// 选「DeepSeek」时地址固定是官方的；别家的密钥绝不能拿去给 DeepSeek 用。
func (rs *RuntimeSettings) DeepSeekOfficialKey() (key, from string) {
	if k := strings.TrimSpace(rs.DeepSeekAPIKey); k != "" && (rs.AIProvider == "" || rs.AIProvider == "deepseek") {
		return k, "analysis"
	}
	if k := strings.TrimSpace(rs.WritingAPIKey); k != "" && rs.WritingProvider == "deepseek" {
		return k, "writing"
	}
	return "", ""
}

// SearchKeyForDeepSeek 是 DeepSeek 搜索要用的密钥：单独填的优先，没填就用 AI 的。
func (rs *RuntimeSettings) SearchKeyForDeepSeek() string {
	if k := strings.TrimSpace(rs.DeepSeekSearchKey); k != "" {
		return k
	}
	k, _ := rs.DeepSeekOfficialKey()
	return k
}
