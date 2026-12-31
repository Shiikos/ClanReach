package main

import (
	"clanreach/internal/auth"
	"clanreach/internal/brand"
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"clanreach/config"
	"clanreach/internal/db"
	"clanreach/internal/handlers"
	"clanreach/internal/secret"
	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("加载配置失败: %v", err)
	}

	conn, err := db.Open(cfg.DatabasePath)
	if err != nil {
		log.Fatalf("连接数据库失败: %v", err)
	}
	defer conn.Close()

	tmpl, err := handlers.InitTemplates()
	if err != nil {
		log.Fatalf("加载模板失败: %v", err)
	}

	st := store.New(conn)
	if err := loadSecrets(st, cfg); err != nil {
		log.Fatalf("加载主密钥失败: %v", err)
	}
	// 以前全系统共用的邮箱设置，归到第一个管理员名下；还没有用户时等他注册。
	if err := st.AdoptMailbox(cfg); err != nil {
		log.Fatalf("转移原来的邮箱设置失败: %v", err)
	}
	// 行业和时区要最先设好，后面的排期、评级都会用到。
	if rs, err := st.ResolveSettings(cfg); err != nil {
		log.Fatalf("读取设置失败: %v", err)
	} else if err := handlers.ApplyRuntime(rs); err != nil {
		log.Printf("[Main] %v；先按 %s 运行", err, services.DefaultTimezone)
	}
	h := handlers.New(cfg, st)
	users, err := auth.New(conn)
	if err != nil {
		log.Fatalf("启动登录服务失败: %v", err)
	}
	h.UseAuth(users)
	// 管理员也忘了密码时，在服务器上运行：clanreach reset-password 邮箱
	if len(os.Args) > 1 {
		if err := runCommand(users, h, os.Args[1:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	go func() {
		for ; ; time.Sleep(24 * time.Hour) {
			h.CleanAttachments()
			if err := users.Cleanup(context.Background()); err != nil {
				log.Printf("[Auth] 清理过期会话失败: %v", err)
			}
		}
	}()

	if cfg.HiDeckURL != "" {
		if cfg.PhoneTestMode() {
			log.Printf("[Main] 网页电话已接上 %s；测试模式：只许拨 HIDECK_TEST_ALLOWLIST 里的号码", cfg.HiDeckURL)
		} else {
			log.Printf("[Main] 网页电话已接上 %s", cfg.HiDeckURL)
		}
	}

	if cfg.TestRedirectAllMailTo != "" {
		log.Printf("[Main] 测试模式：所有外发邮件只会投递到 %s", cfg.TestRedirectAllMailTo)
	}

	// 点击追踪的签名密钥。
	if secret, err := st.EnsureClickSecret(); err != nil {
		log.Printf("[Main] 读取点击追踪密钥失败，本次不改写链接: %v", err)
	} else {
		services.SetClickSecret(secret)
	}

	// 按最新规则重新区分真人打开、苹果预加载、安全扫描和自己打开。
	if err := st.RecomputeOpenQuality(); err != nil {
		log.Printf("[Main] 重新统计打开记录失败: %v", err)
	}

	// 上次没生成完的千人千面活动，接着生成。
	h.ResumeAIPersonalizedJobs()

	// 上次没做完的找新客户任务，接着做。
	h.ResumeDiscoveryJobs()

	// 每天自动备份。
	h.StartBackups()

	// AI 评级：评排着队的店，每天自动补评没评级的。
	h.StartGrading()

	// 上次退出时没发完的批次：把状态整理好，活动不会一直停在「发送中」。
	if n, err := st.RecoverInterruptedSends(); err != nil {
		log.Printf("[Main] 整理未完成的发送失败: %v", err)
	} else if n > 0 {
		log.Printf("[Main] 有 %d 封邮件在上次重启时正在发送，已标为失败，可在活动页确认后重试", n)
		_ = st.AddSystemLog("warning", "campaign_send", fmt.Sprintf("服务重启时有 %d 封邮件正在发送，无法确认是否送达，已标为失败。请确认对方没收到后再重试", n))
	}

	if n, err := st.RecoverInterruptedFollowups(); err != nil {
		log.Printf("[Main] 整理未完成的跟进信失败: %v", err)
	} else if n > 0 {
		log.Printf("[Main] 有 %d 封跟进信在上次重启时正在发送，无法确认是否送达，不会自动重发", n)
	}

	handlers.RecoverForwards(st)

	// Start background services (Phase 1 & Phase 2)
	rs, err := st.ResolveSettings(cfg)
	if err == nil && rs != nil {
		scheduler := services.NewScheduler(st, handlers.MailerFromSettings(rs), handlers.AIClientFromSettings(rs), rs.BaseURL)
		scheduler.Resolve = h.SendOptions // 每一轮都用负责人自己现在的邮箱
		scheduler.Start()
		log.Println("[Main] Drip Campaign Scheduler started.")

		campaignScheduler := services.NewCampaignScheduler(st, h.SendOptions)
		campaignScheduler.Start()

		// A/B 测试：每 10 分钟看一次，测试组发出满等待时间后看结果，剩下的人用定下来的版本发。
		go func() {
			t := time.NewTicker(10 * time.Minute)
			defer t.Stop()
			for ; ; <-t.C {
				logs, err := st.ProcessABTests(time.Now())
				if err != nil {
					log.Printf("[ABTest] 处理失败: %v", err)
				}
				for _, l := range logs {
					log.Printf("[ABTest] %s", l)
					_ = st.AddSystemLog("info", "abtest", l)
				}
			}
		}()
		log.Println("[Main] Campaign Send Scheduler started.")

		// 读每个人邮箱里的客户回信。邮箱改了不用重启；没填的跳过。
		replies := &services.ReplyPollers{List: h.PollMailboxes, Interval: 5 * time.Minute}
		// 回信分类：每次按当前设置取 AI；没配 AI 时只用关键词规则。
		replies.Classify = func(subject, body string, received time.Time) services.ReplyClass {
			if current, err := st.ResolveSettings(cfg); err == nil {
				return handlers.AIClientFromSettings(current).ClassifyReply(subject, body, received)
			}
			c, _ := services.RuleClassifyReply(subject, body, received)
			return c
		}
		replies.Start()
		log.Println("[Main] 回信读取已启动，每 5 分钟检查一次每个人的邮箱")
	} else {
		log.Printf("[Main] Failed to resolve settings for background services: %v", err)
	}

	r := gin.New()
	// 日志不记网址参数，免得把令牌之类的留在日志里。
	r.Use(gin.LoggerWithConfig(gin.LoggerConfig{SkipQueryString: true}), gin.Recovery())
	// 反向代理由登录检查按设置处理，gin 自己一个都不信。
	if err := r.SetTrustedProxies(nil); err != nil {
		log.Fatal(err)
	}

	if err := os.MkdirAll("uploads", 0755); err != nil {
		log.Fatalf("创建 uploads 目录失败: %v", err)
	}

	r.SetHTMLTemplate(tmpl)
	if err := h.Register(r); err != nil {
		log.Fatal(err)
	}

	log.Printf("%s 启动: http://%s:%s", brand.Name, cfg.BindHost, cfg.Port)
	addr := cfg.BindHost + ":" + cfg.Port
	if err := r.Run(addr); err != nil {
		log.Fatalf("启动失败: %v", err)
	}
}

func runCommand(users *auth.Service, h *handlers.Handler, args []string) error {
	if len(args) != 2 || args[0] != "reset-password" {
		return fmt.Errorf("用法：%s reset-password 登录邮箱", brand.Slug)
	}
	ctx := context.Background()
	id, err := users.FindUserID(ctx, args[1])
	if err != nil {
		return err
	}
	token, err := users.CreateReset(ctx, 0, id, auth.Client{IP: "server"})
	if err != nil {
		return err
	}
	fmt.Println("在浏览器打开下面的链接设新密码，24 小时内有效，只能用一次：")
	fmt.Println(h.PublicURL() + "/reset?t=" + token)
	return nil
}

// loadSecrets 加载主密钥，并把库里还是明文的邮箱密码和 API 密钥加密。
func loadSecrets(st *store.Store, cfg *config.Config) error {
	sealed, err := st.HasSealed()
	if err != nil {
		return err
	}
	key, err := secret.LoadKey(cfg.MasterKey, cfg.MasterKeyFile, !sealed)
	if err != nil {
		return err
	}
	box, err := secret.NewBox(key)
	if err != nil {
		return err
	}
	return st.UseSecrets(box)
}
