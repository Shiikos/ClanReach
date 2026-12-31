package handlers

import (
	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

func (h *Handler) resolveSettings() (*store.RuntimeSettings, error) {
	return h.store.ResolveSettings(h.cfg)
}

func (h *Handler) mailerFromSettings(rs *store.RuntimeSettings) *services.Mailer {
	return MailerFromSettings(rs)
}

// MailerFromSettings 按系统设置创建发信邮箱。
func MailerFromSettings(rs *store.RuntimeSettings) *services.Mailer {
	return &services.Mailer{
		Host:     rs.SMTPHost,
		Port:     rs.SMTPPort,
		User:     rs.SMTPUser,
		Password: rs.SMTPPass,
		From:     rs.SMTPFrom,
		Security: rs.SMTPSecurity,
		AuthType: rs.SMTPAuth,
		Sent:     sentAppenderFromSettings(rs),
	}
}

func sentAppenderFromSettings(rs *store.RuntimeSettings) *services.SentAppender {
	if !rs.SaveToSent {
		return nil
	}
	return services.NewSentAppender(rs.IMAPHost, rs.IMAPPort, rs.IMAPUser, rs.IMAPPass)
}

func (h *Handler) deepseekFromSettings(rs *store.RuntimeSettings) *services.DeepSeekClient {
	return AIClientFromSettings(rs)
}

// AIClientFromSettings 按系统设置里选的 AI 提供商创建客户端。
func AIClientFromSettings(rs *store.RuntimeSettings) *services.DeepSeekClient {
	c := &services.DeepSeekClient{
		APIKey:          rs.AIKey(),
		Model:           rs.AIModel(),
		AIProvider:      rs.AIProvider,
		AzureEndpoint:   rs.AzureEndpoint,
		AzureDeploy:     rs.AzureDeploy,
		AzureAPIVersion: rs.AzureAPIVersion,
		VertexProject:   rs.VertexProject,
		VertexLocation:  rs.VertexLocation,
		WritingModel:    rs.AIWritingModel,
	}
	if rs.WritingProvider != "" && rs.WritingProvider != "same" {
		loc := rs.WritingVertexLocation
		if loc == "" {
			loc = "global"
		}
		c.Writer = &services.DeepSeekClient{
			APIKey:          rs.WritingAPIKey,
			Model:           rs.AIWritingModel,
			AIProvider:      rs.WritingProvider,
			AzureEndpoint:   rs.WritingAzureEndpoint,
			AzureDeploy:     rs.AIWritingModel,
			AzureAPIVersion: rs.WritingAzureAPIVersion,
			VertexProject:   rs.WritingVertexProject,
			VertexLocation:  loc,
			BaseURL:         rs.WritingBaseURL,
		}
	}
	return c
}

// IMAPMailboxFromSettings 返回读回信用的收件箱设置。
func IMAPMailboxFromSettings(rs *store.RuntimeSettings) services.IMAPMailbox {
	return services.IMAPMailbox{Host: rs.IMAPHost, Port: rs.IMAPPort, User: rs.IMAPUser, Pass: rs.IMAPPass}
}

// mailboxReady 为真表示当前登录的人的收信邮箱已经填好，能读回信。
func (h *Handler) mailboxReady(c *gin.Context) bool {
	rs, err := h.mySettings(c)
	return err == nil && IMAPMailboxFromSettings(rs).Ready()
}

// ApplyRuntime 把试用模式、行业和时区这几项全局设置换成最新的，启动和保存设置后调用。
func ApplyRuntime(rs *store.RuntimeSettings) error {
	redirect := ""
	if rs.TrialOn {
		// 打开了却没有邮箱时，宁可发不出去，也不能发给客户。
		if redirect = rs.TrialEmail; redirect == "" {
			redirect = "trial@localhost.invalid"
		}
	}
	services.SetRedirectAllMailTo(redirect)
	services.SetIndustry(services.NewIndustry(rs.Industry, rs.IndustryGoods, rs.IndustryCustomer))
	return services.SetScheduleTimezone(rs.Timezone)
}
