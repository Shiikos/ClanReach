package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
)

type Config struct {
	Port     string
	BindHost string
	BaseURL  string
	// MasterKey 是加密用的主密钥（base64）；空着就读 MasterKeyFile，文件没有会自动生成。
	MasterKey, MasterKeyFile string
	// BootstrapToken 非空时，注册第一个管理员要先填对它。
	BootstrapToken string
	// WebAuthnRPID、WebAuthnOrigins 是 Passkey 绑定的域名和允许的网址；空着就用设置页或公网地址。
	WebAuthnRPID    string
	WebAuthnOrigins []string
	// TrustedProxies 是反向代理的地址；只有它们传来的 X-Forwarded-For 才算数。
	TrustedProxies []string
	SMTPHost       string
	SMTPPort       int
	SMTPUser       string
	SMTPPass       string
	SMTPFrom       string
	DeepSeekAPIKey string
	DeepSeekModel  string
	SendIntervalMs int
	// AutoGradeDaily 是每天自动给没评级的店补评的上限；0 = 不自动补评。
	AutoGradeDaily int
	DatabasePath   string
	// AttachmentsDir 放附件，默认在数据库旁边的 attachments；不能放在 uploads 里。两个上限的单位是 MB。
	AttachmentsDir                        string
	AttachmentMaxMB, AttachmentTotalMaxMB int
	// BackupDir 是自动备份放在哪里；空着就是数据库旁边的 backups。
	BackupDir string
	// TestRedirectAllMailTo 非空时，所有外发邮件只投递到这个地址。仅测试环境使用。
	TestRedirectAllMailTo string
	// Timezone 是系统时区，页面设置里填了就以设置为准。
	Timezone string
	// HiDeck 网页电话：客户页一键拨号。账号密码只放在服务器的 .env 里，浏览器拿不到。
	HiDeckURL      string
	HiDeckUser     string
	HiDeckPassword string
	// HiDeckDevice 用哪个模块打；空 = 用 HiDeck 里第一个能打电话的。
	HiDeckDevice string
	// HiDeckTestAllowlist 测试环境只许拨这些号码（逗号分隔）。
	// 测试环境（设了 TEST_REDIRECT_ALL_MAIL_TO）里这一项空着 = 一个号码都不许拨。
	HiDeckTestAllowlist string
}

// PhoneTestMode 为真时，拨号只许打白名单里的号码。
func (c *Config) PhoneTestMode() bool {
	return c.TestRedirectAllMailTo != "" || strings.TrimSpace(c.HiDeckTestAllowlist) != ""
}

func Load() (*Config, error) {
	_ = godotenv.Load()

	cfg := &Config{
		Port:            getEnv("PORT", "8080"),
		BindHost:        getEnv("BIND_HOST", "0.0.0.0"),
		BaseURL:         strings.TrimRight(getEnv("BASE_URL", "http://localhost:8080"), "/"),
		MasterKey:       getEnv("MASTER_KEY", ""),
		MasterKeyFile:   getEnv("MASTER_KEY_FILE", ""),
		BootstrapToken:  getEnv("BOOTSTRAP_TOKEN", ""),
		TrustedProxies:  strings.FieldsFunc(getEnv("TRUSTED_PROXIES", ""), func(r rune) bool { return r == ',' || r == ' ' }),
		WebAuthnRPID:    strings.TrimSpace(getEnv("WEBAUTHN_RP_ID", "")),
		WebAuthnOrigins: strings.FieldsFunc(getEnv("WEBAUTHN_ORIGINS", ""), func(r rune) bool { return r == ',' || r == ' ' }),
		SMTPHost:        getEnv("SMTP_HOST", ""),
		SMTPPort:        getEnvInt("SMTP_PORT", 587),
		SMTPUser:        getEnv("SMTP_USER", ""),
		SMTPPass:        getEnv("SMTP_PASS", ""),
		SMTPFrom:        getEnv("SMTP_FROM", ""),
		DeepSeekAPIKey:  getEnv("DEEPSEEK_API_KEY", ""),
		DeepSeekModel:   getEnv("DEEPSEEK_MODEL", "deepseek-chat"),
		SendIntervalMs:  getEnvInt("SEND_INTERVAL_MS", 2000),
		AutoGradeDaily:  getEnvInt("AUTO_GRADE_DAILY", 0),
		DatabasePath:    getEnv("DATABASE_PATH", "data.db"),
		BackupDir:       strings.TrimSpace(getEnv("BACKUP_DIR", "")),

		AttachmentsDir:       getEnv("ATTACHMENTS_DIR", ""),
		AttachmentMaxMB:      getEnvInt("ATTACHMENT_MAX_MB", 10),
		AttachmentTotalMaxMB: getEnvInt("ATTACHMENT_TOTAL_MAX_MB", 20),

		TestRedirectAllMailTo: getEnv("TEST_REDIRECT_ALL_MAIL_TO", ""),
		Timezone:              getEnv("TIMEZONE", ""),
		HiDeckURL:             strings.TrimRight(getEnv("HIDECK_URL", ""), "/"),
		HiDeckUser:            getEnv("HIDECK_USER", ""),
		HiDeckPassword:        getEnv("HIDECK_PASSWORD", ""),
		HiDeckDevice:          getEnv("HIDECK_DEVICE", ""),
		HiDeckTestAllowlist:   getEnv("HIDECK_TEST_ALLOWLIST", ""),
	}
	if cfg.MasterKeyFile == "" {
		cfg.MasterKeyFile = filepath.Join(filepath.Dir(cfg.DatabasePath), "master.key")
	}
	if cfg.AttachmentsDir == "" {
		cfg.AttachmentsDir = filepath.Join(filepath.Dir(cfg.DatabasePath), "attachments")
	}
	for _, public := range []string{"uploads", "web"} { // 这两个文件夹网页能直接访问
		if inside(cfg.AttachmentsDir, public) {
			return nil, fmt.Errorf("ATTACHMENTS_DIR 不能放在 %s 里", public)
		}
	}
	return cfg, nil
}

// inside 为真表示 dir 就是 parent，或在它里面。
func inside(dir, parent string) bool {
	a, err1 := filepath.Abs(dir)
	b, err2 := filepath.Abs(parent)
	if err1 != nil || err2 != nil {
		return true
	}
	rel, err := filepath.Rel(b, a)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getEnvInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}
