package handlers

import (
	"net/http"
	"net/http/httputil"
	"sync"

	"clanreach/config"
	"clanreach/internal/auth"
	"clanreach/internal/services"
	"clanreach/internal/store"
)

type Handler struct {
	cfg      *config.Config
	store    *store.Store
	deepseek *services.DeepSeekClient
	aiJobs   campaignLocks
	// MCP 发送类操作的确认码。
	mcpConfirm mcpConfirmations
	// 网页电话（HiDeck）：按「设置」里的地址和账号建，设置改了下次用时自动换新的。
	phoneMu    sync.Mutex
	phoneKey   string
	phone      *services.HiDeckClient
	phoneProxy *httputil.ReverseProxy
	// 通话助手：打电话时转写对方的话、翻译、给建议回复。
	assist *services.CallAssist
	// 有新的 AI 评级任务时叫醒后台。
	gradeWake chan struct{}
	pace      *pace
	health    *services.ServiceHealth
	auth      *auth.Service
	csrf      *http.CrossOriginProtection
	loginIPs  *ipLimiter
	discovery *discoveryRuns
	backups   *backups
	memo      services.SearchMemo // 补全时刚搜到的结果，重试时不用再花钱
}

func New(cfg *config.Config, st *store.Store) *Handler {
	navUnreadStore.Store(st)
	h := &Handler{
		assist:    services.NewCallAssist(),
		gradeWake: make(chan struct{}, paceMaxAtOnce),
		pace:      newPace(),
		health:    newHealth(st),
		discovery: newDiscoveryRuns(),
		backups:   newBackups(cfg, st),
		cfg:       cfg,
		store:     st,
		deepseek: &services.DeepSeekClient{
			APIKey: cfg.DeepSeekAPIKey,
			Model:  cfg.DeepSeekModel,
		},
	}
	setupAttachments(cfg, st)
	h.installSendHooks()
	return h
}
