package services

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	svcPlaces = "Google 地图"

	// 坏掉的服务隔多久再真的试一次；中间直接跳过，不反复调用。
	brokenServiceWait = time.Hour
)

// PlacesService 是 Google 地图在提示里的名字。
const PlacesService = svcPlaces

func searchServiceName(provider string) string {
	return map[string]string{SearchDeepSeek: "DeepSeek 搜索", "tavily": "Tavily 搜索", "exa": "Exa 搜索", "serper": "Serper 搜索"}[provider]
}

var (
	keyInvalidRe  = regexp.MustCompile(`(?i)API_KEY_INVALID|api key not valid|api key expired`)
	sourceBlockRe = regexp.MustCompile(`(?i)referr?er|IP_ADDRESS_BLOCKED|ip address restriction`)
	targetBlockRe = regexp.MustCompile(`(?i)API_KEY_SERVICE_BLOCKED|API_TARGET_BLOCKED`)
	notEnabledRe  = regexp.MustCompile(`(?i)SERVICE_DISABLED|has not been used in project`)
	billingRe     = regexp.MustCompile(`(?i)BILLING_DISABLED|enable billing`)
	perDayRe      = regexp.MustCompile(`(?i)per ?day`)
	secretRe      = regexp.MustCompile(`tvly-[\w-]+|AIza[\w-]+|sk-[\w-]{8,}`)
)

// stopReason 说清楚为什么等也没用、该去哪里处理；还能等的返回空。
func stopReason(service string, status int, body []byte) (reason, advice string) {
	console := strings.TrimSuffix(service, " 搜索") + " 后台"
	if service == svcPlaces {
		console = "Google Cloud "
	}
	other := ""
	if strings.HasSuffix(service, " 搜索") {
		other = "，或在设置里换一家搜索服务"
	}
	switch {
	case status < 400:
		return "", ""
	case billingRe.Match(body):
		return "没开通结算", "去 " + console + "开通结算"
	case notEnabledRe.Match(body):
		return "接口没开通", "去 " + console + "开通 Places API (New)"
	case status == 402, status == 432, status == 433, // 432、433 是 Tavily 的套餐用完
		noMoneyRe.Match(body):
		advice := "去 " + console + "充值"
		if other == "" {
			advice += "，或到设置页换秘钥"
		}
		if status == 402 {
			return "余额不足", advice + other
		}
		return "额度用完了", advice + other
	case service == svcPlaces && status == 429 && perDayRe.Match(body):
		return "今天的额度用完了", "过了今天会自动恢复"
	case status == 403 && sourceBlockRe.Match(body):
		return "秘钥限制了使用来源", "去 " + console + "把这个秘钥的「应用限制」改成「无」或服务器 IP"
	case status == 403 && targetBlockRe.Match(body):
		return "秘钥没有勾选这个接口", "去 " + console + "给这个秘钥勾上 Places API (New)"
	case status == 401, keyInvalidRe.Match(body):
		return "秘钥无效", "到设置页改" + other
	case status == 403:
		return "拒绝了请求", "去 " + console + "检查秘钥和权限" + other
	}
	return "", ""
}

// ServiceHealth 记着哪些搜索服务坏了（额度、秘钥这类等也没用的），短时间内不再调用，好了自动接着用。
type ServiceHealth struct {
	mu       sync.Mutex
	now      func() time.Time
	broken   map[string]brokenService
	onChange func(saved string)        // 坏了或好了，saved 用来存下来
	onBroken func(text, detail string) // 刚坏或原因变了
	onFixed  func(service string)
}

type brokenService struct {
	Text string `json:"text"`
	err  *CallError
	next time.Time
}

// NewServiceHealth 接着上次存下来的状态；重启后会先真的试一次。
func NewServiceHealth(saved string, onChange func(saved string), onBroken func(text, detail string), onFixed func(service string)) *ServiceHealth {
	h := &ServiceHealth{now: time.Now, broken: map[string]brokenService{}, onChange: onChange, onBroken: onBroken, onFixed: onFixed}
	_ = json.Unmarshal([]byte(saved), &h.broken)
	if h.broken == nil {
		h.broken = map[string]brokenService{}
	}
	return h
}

// skip 服务刚坏过时返回那次的错误，这次就不调用了。
func (h *ServiceHealth) skip(service string) error {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if b, ok := h.broken[service]; ok && b.err != nil && h.now().Before(b.next) {
		return b.err
	}
	return nil
}

// Report 记一次真的调用的结果。
func (h *ServiceHealth) Report(service string, err error) {
	if h == nil {
		return
	}
	ce := AsCallError(err)
	h.mu.Lock()
	old, was := h.broken[service]
	fixed, changed := false, false
	switch {
	case ce != nil && ce.Kind == CallStop:
		h.broken[service] = brokenService{Text: ce.Text(), err: ce, next: h.now().Add(brokenServiceWait)}
		changed = old.Text != ce.Text()
	case err == nil && was:
		delete(h.broken, service)
		fixed, changed = true, true
	}
	saved, _ := json.Marshal(h.broken)
	h.mu.Unlock()
	if changed && h.onChange != nil {
		h.onChange(string(saved))
	}
	if changed && !fixed && h.onBroken != nil {
		h.onBroken(ce.Text(), secretRe.ReplaceAllString(ce.Error(), "…"))
	}
	if fixed && h.onFixed != nil {
		h.onFixed(service)
	}
}

// RetryNow 让坏掉的服务下次马上再试，用在用户自己点了评级或补全的时候。
func (h *ServiceHealth) RetryNow() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for k, b := range h.broken {
		b.next = time.Time{}
		h.broken[k] = b
	}
}

// Reset 忘掉所有坏掉的记录，用在改了设置之后。
func (h *ServiceHealth) Reset() {
	h.mu.Lock()
	h.broken = map[string]brokenService{}
	h.mu.Unlock()
	if h.onChange != nil {
		h.onChange("{}")
	}
}

// Troubles 是现在坏着的服务，每个一句话，给用户看。
func (h *ServiceHealth) Troubles() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	for _, b := range h.broken {
		out = append(out, b.Text)
	}
	sort.Strings(out)
	return out
}
