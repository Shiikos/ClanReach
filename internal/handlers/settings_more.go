package handlers

import (
	"fmt"
	"net/mail"
	"strconv"
	"strings"

	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

// moreSettingsFields 读表单里的发送间隔、自动评级和试用模式。表单里没带的不动。
func (h *Handler) moreSettingsFields(c *gin.Context, fields map[string]string) error {
	if raw, ok := c.GetPostForm("send_interval_s"); ok {
		s, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil || s < 0 || s > 3600 {
			return fmt.Errorf("每封间隔要填 2 到 3600 之间的秒数")
		}
		fields[store.KeySendIntervalMs] = strconv.Itoa(max(int(s*1000), services.MinSendIntervalMs))
	}
	if c.PostForm("auto_grade_present") == "1" {
		n := 0
		if c.PostForm("auto_grade_on") == "1" {
			var err error
			if n, err = strconv.Atoi(strings.TrimSpace(c.PostForm("auto_grade_daily"))); err != nil || n < 1 || n > 1000 {
				return fmt.Errorf("每天最多评几家，要填 1 到 1000 之间的整数")
			}
		}
		fields[store.KeyAutoGradeDaily] = strconv.Itoa(n)
	}
	if c.PostForm("security_present") == "1" {
		idle, err := strconv.Atoi(strings.TrimSpace(c.PostForm(keySessionIdleHours)))
		if err != nil || idle < 1 || idle > 720 {
			return fmt.Errorf("多久没用就退出，要填 1 到 720 之间的小时数")
		}
		days, err := strconv.Atoi(strings.TrimSpace(c.PostForm(keySessionMaxDays)))
		if err != nil || days < 1 || days > 90 {
			return fmt.Errorf("最多保持登录，要填 1 到 90 之间的天数")
		}
		list := splitList(c.PostForm(keyTrustedProxies))
		if _, err := parseNets(list); err != nil {
			return err
		}
		if _, ok := c.GetPostForm(keyRPID); ok {
			if fields[keyRPID], fields[keyRPOrigins], err = checkRP(c.PostForm(keyRPID), c.PostForm(keyRPOrigins)); err != nil {
				return err
			}
		}
		fields[keySessionIdleHours], fields[keySessionMaxDays] = strconv.Itoa(idle), strconv.Itoa(days)
		if fields[keyTrustedProxies] = strings.Join(list, ", "); len(list) == 0 {
			fields[keyTrustedProxies] = store.Cleared
		}
	}
	if c.PostForm("trial_present") == "1" {
		fields[keyHiDeckAllowlist] = joinNumbers(c.PostForm("hideck_test_allowlist"))
		if h.cfg.TestRedirectAllMailTo != "" { // 环境变量打开的，页面上不能关
			return nil
		}
		on, addr := c.PostForm("trial_on") == "1", strings.TrimSpace(c.PostForm("trial_email"))
		if addr != "" {
			a, err := mail.ParseAddress(addr)
			if err != nil {
				return fmt.Errorf("试用模式的邮箱 %q 不对", addr)
			}
			addr = a.Address
		}
		if on && addr == "" {
			return fmt.Errorf("打开试用模式要先填一个收信的邮箱")
		}
		fields[store.KeyTrialEmail] = addr
		fields[store.KeyTrialOn] = "0"
		if on {
			fields[store.KeyTrialOn] = "1"
		}
	}
	return nil
}

// joinNumbers 把逗号、分号或换行隔开的号码整理成逗号隔开。号码里的空格去掉，免得一个号码被拆成几段。
func joinNumbers(raw string) string {
	var out []string
	for _, p := range strings.FieldsFunc(raw, func(r rune) bool { return strings.ContainsRune(",，;；\n", r) }) {
		if p = strings.Join(strings.Fields(p), ""); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, ",")
}

// clearableSecrets 是设置页能清除的密码和密钥。值为 true 的换密钥后要重新试搜索服务。
var clearableSecrets = map[string]bool{
	store.KeyDeepSeekAPIKey: false, store.KeyGeminiAPIKey: false, store.KeyVertexCredentials: false, store.KeyWritingAPIKey: false,
	store.KeySerperAPIKey: true, store.KeyTavilyAPIKey: true, store.KeyExaAPIKey: true, store.KeyDeepSeekSearchKey: true,
	store.KeyGooglePlacesAPIKey: true, store.KeyHunterAPIKey: true, store.KeyStoreLeadsAPIKey: true,
	keyHiDeckPass: false, keyAssistASRKey: false, keyAssistAIKey: false,
}

// clearSecrets 处理「清除」按钮。同时填了新值的不清，以新值为准。
func clearSecrets(c *gin.Context, fields map[string]string) (searchChanged bool) {
	for _, key := range c.PostFormArray("clear_secret") {
		isSearch, ok := clearableSecrets[key]
		if !ok || strings.TrimSpace(fields[key]) != "" {
			continue
		}
		switch key {
		case store.KeyDeepSeekAPIKey, keyHiDeckPass: // 环境变量里可能有初始值，要盖住
			fields[key] = store.Cleared
		default:
			fields[key] = ""
		}
		searchChanged = searchChanged || isSearch
	}
	return searchChanged
}
