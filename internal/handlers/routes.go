package handlers

import (
	"fmt"

	"clanreach/internal/auth"

	"github.com/gin-gonic/gin"
)

// public 标记不用登录就能打开的接口。新接口要明确写成它才会公开。
const public = "public"

type route struct {
	method, path string
	access       string // public 或一个权限名
	handle       gin.HandlerFunc
}

func (h *Handler) routes() []route {
	return []route{
		// 收件人打开邮件、点链接、退订，对方没有账号。
		{"GET", "/track/*token", public, h.TrackPixel},
		{"GET", "/c/:token", public, h.TrackClick},
		{"GET", "/u/:token", public, h.Unsubscribe},
		{"POST", "/u/:token", public, h.Unsubscribe},
		// MCP 用自己的令牌验证，不看登录 Cookie。
		{"POST", "/mcp", public, h.MCP},
		{"GET", "/mcp", public, h.MCPGet},
		{"GET", "/healthz", public, func(c *gin.Context) { c.String(200, "ok") }},

		{"GET", "/setup", public, h.ShowSetup},
		{"POST", "/setup", public, h.Setup},
		{"GET", "/login", public, h.ShowLogin},
		{"POST", "/login", public, h.Login},
		{"POST", "/logout", auth.PermSelf, h.Logout},
		{"GET", "/invite", public, h.ShowLink},
		{"POST", "/invite", public, h.UseLink},
		{"GET", "/reset", public, h.ShowLink},
		{"POST", "/reset", public, h.UseLink},
		{"GET", "/account", auth.PermSelf, h.ShowAccount},
		{"POST", "/api/account/verify", auth.PermSelf, h.Verify},
		{"POST", "/api/account/verify/passkey/begin", auth.PermSelf, h.BeginPasskeyVerify},
		{"POST", "/api/account/verify/passkey/finish", auth.PermSelf, h.FinishPasskeyVerify},
		{"POST", "/api/account/password/remove", auth.PermSelf, h.fresh(h.RemovePassword)},
		{"POST", "/api/account/passkeys/begin", auth.PermSelf, h.fresh(h.BeginPasskey)},
		{"POST", "/api/account/passkeys/finish", auth.PermSelf, h.FinishPasskey},
		{"POST", "/api/account/passkeys/:id/name", auth.PermSelf, h.RenamePasskey},
		{"POST", "/api/account/passkeys/:id/remove", auth.PermSelf, h.fresh(h.RemovePasskey)},
		{"POST", "/api/account/oauth/:key/link", auth.PermSelf, h.fresh(h.LinkOAuth)},
		{"POST", "/api/account/identities/:id/remove", auth.PermSelf, h.fresh(h.UnlinkOAuth)},
		// 第三方登录和 Passkey 登录，这时还没有会话。
		{"GET", "/auth/oauth/:key/start", public, h.StartOAuth},
		{"GET", "/auth/oauth/:key/callback", public, h.OAuthCallback},
		{"POST", "/auth/passkey/begin", public, h.BeginPasskeyLogin},
		{"POST", "/auth/passkey/finish", public, h.FinishPasskeyLogin},
		{"GET", "/settings/sso", auth.PermUsers, h.ShowSSO},
		{"POST", "/api/settings/sso", auth.PermUsers, h.fresh(h.SaveSSO)},
		{"POST", "/api/settings/sso/:key/remove", auth.PermUsers, h.fresh(h.DeleteSSO)},
		{"GET", "/mailbox", auth.PermSelf, h.ShowMailbox},
		{"POST", "/api/mailbox", auth.PermSelf, h.SaveMyMailbox},
		{"POST", "/api/mailbox/signature", auth.PermSelf, h.SaveMySignature},
		{"POST", "/api/mailbox/test", auth.PermSelf, h.TestMyMailbox},
		{"POST", "/api/mailbox/limit", auth.PermSelf, h.SaveMyLimit},
		{"POST", "/api/mailbox/domain-check", auth.PermSelf, h.CheckMyDomain},
		{"GET", "/users", auth.PermUsers, h.ShowUsers},
		{"GET", "/users/audit", auth.PermUsers, h.ShowAudit},
		{"POST", "/api/users/invite", auth.PermUsers, h.fresh(h.InviteUser)},
		{"POST", "/api/users/invite/revoke", auth.PermUsers, h.fresh(h.RevokeInvite)},
		{"POST", "/api/users/:id/active", auth.PermUsers, h.fresh(h.SetUserActive)},
		{"POST", "/api/users/:id/role", auth.PermUsers, h.fresh(h.SetUserRole)},
		{"POST", "/api/users/:id/logout", auth.PermUsers, h.fresh(h.ForceLogoutUser)},
		{"POST", "/api/users/:id/reset", auth.PermUsers, h.fresh(h.ResetUserPassword)},
		{"POST", "/api/users/:id/transfer", auth.PermUsers, h.fresh(h.TransferUserCampaigns)},
		{"POST", "/api/users/:id/transfer-customers", auth.PermUsers, h.fresh(h.TransferUserCustomers)},
		{"POST", "/api/users/:id/transfer-reminders", auth.PermUsers, h.fresh(h.TransferUserReminders)},
		{"POST", "/api/users/:id/mailbox", auth.PermUsers, h.fresh(h.AssignMailbox)},
		{"POST", "/api/users/:id/mailbox/remove", auth.PermUsers, h.fresh(h.ClearUserMailbox)},
		{"POST", "/api/users/:id/mailbox/limit", auth.PermUsers, h.fresh(h.SaveUserLimit)},
		{"POST", "/api/account/password", auth.PermSelf, h.ChangePassword},

		{"GET", "/", auth.PermCRM, h.ListCampaigns},
		{"GET", "/analytics", auth.PermCRM, h.ShowAnalytics},
		{"GET", "/api/analytics/overview", auth.PermCRM, h.AnalyticsOverview},
		{"GET", "/api/analytics/campaigns", auth.PermCRM, h.AnalyticsCampaigns},
		{"GET", "/api/analytics/campaigns/:id/timeline", auth.PermCRM, h.AnalyticsCampaignTimeline},
		{"GET", "/api/analytics/campaigns/:id", auth.PermCRM, h.AnalyticsCampaignDetail},
		{"POST", "/api/analytics/campaigns/:id/insights", auth.PermOutreach, h.AnalyticsCampaignInsights},
		{"POST", "/api/analytics/insights", auth.PermOutreach, h.AnalyticsInsights},
		{"GET", "/logs", auth.PermSettings, h.ShowLogs},
		{"GET", "/settings", auth.PermSettings, h.ShowSettings},
		{"GET", "/welcome", auth.PermSettings, h.ShowWelcome},
		{"POST", "/api/welcome", auth.PermSettings, h.WelcomeSave},
		{"GET", "/guide", auth.PermCRM, h.ShowGuide},
		{"POST", "/settings", auth.PermSettings, h.SaveSettings},
		{"GET", "/campaigns", auth.PermCRM, h.ShowRounds},
		{"POST", "/api/campaigns/:id/archive", auth.PermCRM, h.ArchiveRound},
		{"GET", "/campaigns/new", auth.PermCRM, h.NewCampaignForm},
		{"POST", "/campaigns", auth.PermCRM, h.CreateCampaign},
		{"POST", "/api/campaigns/preview-recipients", auth.PermCRM, h.PreviewRecipients},
		{"GET", "/campaigns/:id/edit", auth.PermCRM, h.EditCampaignForm},
		{"POST", "/campaigns/:id", auth.PermCRM, h.UpdateCampaign},
		{"POST", "/api/campaigns/:id/recipients", auth.PermCRM, h.AddCampaignRecipients},
		{"DELETE", "/api/campaigns/:id/recipients/:rid", auth.PermCRM, h.RemoveCampaignRecipient},
		{"DELETE", "/campaigns/:id", auth.PermData, h.DeleteCampaign},
		{"GET", "/campaigns/:id", auth.PermCRM, h.ShowCampaign},
		{"POST", "/campaigns/:id/send", auth.PermOutreach, h.SendCampaign},
		{"POST", "/campaigns/:id/retry-failed", auth.PermOutreach, h.RetryFailedRecipients},
		{"POST", "/campaigns/:id/ab", auth.PermOutreach, h.ChooseAB},
		{"POST", "/campaigns/:id/followups", auth.PermOutreach, h.SaveCampaignFollowups},
		{"POST", "/api/ai/rewrite", auth.PermOutreach, h.AIRewrite},
		{"GET", "/api/campaigns/:id/content", auth.PermCRM, h.CampaignContent},
		{"GET", "/api/templates", auth.PermCRM, h.ListEmailTemplates},
		{"POST", "/api/templates", auth.PermCRM, h.SaveEmailTemplate},
		{"DELETE", "/api/templates/:id", auth.PermCRM, h.DeleteEmailTemplate},
		{"POST", "/api/ai/opener", auth.PermOutreach, h.PreviewOpener},
		{"POST", "/api/campaigns/test-send", auth.PermOutreach, h.TestSendDraft},
		{"POST", "/campaigns/:id/schedule", auth.PermOutreach, h.ScheduleCampaign},
		{"POST", "/campaigns/:id/cancel-schedule", auth.PermOutreach, h.CancelCampaignSchedule},
		{"GET", "/api/campaigns/:id/sto-preview", auth.PermCRM, h.STOPreview},
		{"GET", "/api/campaigns/:id/stats", auth.PermCRM, h.CampaignStatsAPI},
		{"POST", "/api/analyze", auth.PermOutreach, h.AnalyzeEmail},
		{"GET", "/replies", auth.PermCRM, h.ShowReplies},
		{"GET", "/replies/:id", auth.PermCRM, h.ShowReplies},
		{"POST", "/api/attachments", auth.PermCRM, h.UploadAttachment},
		{"GET", "/attachments/:id", auth.PermCRM, h.DownloadAttachment},
		{"POST", "/replies/:id/send", auth.PermOutreach, h.SendReplyToCustomer},
		{"POST", "/replies/:id/category", auth.PermCRM, h.SetReplyCategory},
		{"POST", "/replies/:id/add-contact", auth.PermCRM, h.AddReplierContact},
		{"POST", "/possible-replies/:id/confirm", auth.PermCRM, h.ConfirmPossibleReply},
		{"POST", "/possible-replies/:id/dismiss", auth.PermCRM, h.DismissPossibleReply},
		{"POST", "/api/replies/:id/forward", auth.PermOutreach, h.ForwardToSales},
		{"POST", "/api/replies/:id/draft", auth.PermOutreach, h.DraftReply},
		{"POST", "/api/settings/test-ai", auth.PermSettings, h.TestAI},
		{"POST", "/api/settings/mcp-token", auth.PermUsers, h.fresh(h.RegenerateMCPToken)},
		{"POST", "/api/settings/mcp-token/revoke", auth.PermUsers, h.RevokeMCPToken},
		{"POST", "/api/settings/test-places", auth.PermSettings, h.TestPlaces},
		{"POST", "/api/settings/test-hunter", auth.PermSettings, h.TestHunter},
		{"POST", "/api/settings/test-phone", auth.PermSettings, h.TestPhone},
		{"POST", "/api/settings/test-assist", auth.PermSettings, h.TestAssist},
		{"GET", "/settings/backup", auth.PermSettings, h.ShowBackup},
		{"POST", "/api/settings/backup", auth.PermSettings, h.SaveBackupSettings},
		{"POST", "/api/settings/backup/run", auth.PermSettings, h.BackupNow},
		{"GET", "/api/settings/backup/status", auth.PermSettings, h.BackupStatusFragment},
		{"POST", "/api/settings/backup/download", auth.PermSettings, h.fresh(h.AskBackupDownload)},
		{"GET", "/api/settings/backup/files/:name", auth.PermSettings, h.fresh(h.DownloadBackup)},
		{"GET", "/settings/duplicates", auth.PermData, h.ShowDuplicateCustomers},
		{"GET", "/api/settings/duplicate-groups", auth.PermData, h.ListDuplicateGroups},
		{"POST", "/api/settings/merge-accounts", auth.PermData, h.MergeDuplicateAccounts},
		{"POST", "/api/upload/image", auth.PermCRM, h.UploadImage},
		{"POST", "/api/upload/eml", auth.PermCRM, h.UploadEML},
		{"GET", "/customers", auth.PermCRM, h.ListCustomers},
		{"GET", "/customers/:id", auth.PermCRM, h.ShowCustomer},
		{"POST", "/api/customers/import", auth.PermCRM, h.ImportCustomers},
		{"GET", "/api/customers/export", auth.PermData, h.ExportCustomers},
		{"POST", "/api/customers/delete", auth.PermData, h.DeleteCustomers},
		{"POST", "/api/customers/ai-outreach", auth.PermOutreach, h.AIOutreach},
		{"POST", "/api/customers/:id", auth.PermCRM, h.UpdateCustomer},
		{"POST", "/api/customers/intent", auth.PermCRM, h.SetCustomersIntent},
		{"POST", "/api/customers/owner", auth.PermCRM, h.SetCustomersOwner},
		{"POST", "/api/customers/:id/notes", auth.PermCRM, h.SaveCustomerNotes},
		{"POST", "/api/customers/:id/dealer", auth.PermCRM, h.SetCustomerDealer},
		{"POST", "/api/customers/:id/store-info", auth.PermOutreach, h.FillStoreInfo},
		{"GET", "/api/customers/:id/research", auth.PermOutreach, h.CustomerResearch},
		{"POST", "/api/customers/:id/grade", auth.PermCRM, h.SetCustomerGrade},
		{"GET", "/api/customers/:id/grade", auth.PermCRM, h.CustomerGradeStatus},
		{"POST", "/api/customers/:id/ai-grade", auth.PermOutreach, h.GradeCustomerByAI},
		{"POST", "/api/fill-missing", auth.PermOutreach, h.FillMissing},
		{"GET", "/api/fill-missing", auth.PermOutreach, h.FillProgress},
		{"GET", "/api/recipients/:id/mail", auth.PermCRM, h.RecipientMail},
		{"POST", "/api/recipients/:id/add-customer", auth.PermCRM, h.AddRecipientToCustomers},
		{"POST", "/api/customers/:id/dnc", auth.PermCRM, h.SetCustomerDoNotContact},
		{"POST", "/api/customers/:id/contacts", auth.PermCRM, h.AddCustomerContact},
		{"POST", "/api/customers/:id/compose", auth.PermOutreach, h.ComposeDraftForCustomer},
		{"POST", "/api/customers/:id/send", auth.PermOutreach, h.SendToCustomer},
		{"GET", "/reminders", auth.PermCRM, h.ShowReminders},
		{"POST", "/api/customers/:id/reminders", auth.PermCRM, h.CreateReminder},
		{"POST", "/api/reminders/:id", auth.PermCRM, h.UpdateReminder},
		{"POST", "/api/reminders/:id/done", auth.PermCRM, h.FinishReminder},
		{"POST", "/api/reminders/:id/snooze", auth.PermCRM, h.SnoozeReminder},
		{"DELETE", "/api/reminders/:id", auth.PermCRM, h.DeleteReminder},
		{"POST", "/api/contacts/:id/score", auth.PermCRM, h.UpdateCustomerScore},
		{"POST", "/api/contacts/:id/analyze", auth.PermOutreach, h.AnalyzeCustomer},
		{"POST", "/api/contacts/:id/split", auth.PermCRM, h.SplitContact},
		{"POST", "/api/contacts/:id/to", auth.PermCRM, h.SetContactTO},
		{"POST", "/api/contacts/:id/cc", auth.PermCRM, h.SetContactCCHandler},
		{"POST", "/api/contacts/:id", auth.PermCRM, h.UpdateContact},
		{"DELETE", "/api/contacts/:id", auth.PermData, h.DeleteContact},
		{"POST", "/api/customers/:id/score", auth.PermCRM, h.UpdateCustomerScore},
		{"POST", "/api/customers/:id/analyze", auth.PermOutreach, h.AnalyzeCustomer},
		{"POST", "/api/customers/:id/rescore", auth.PermOutreach, h.RescoreCustomer},
		{"GET", "/api/phone/config", auth.PermOutreach, h.PhoneConfig},
		{"POST", "/api/phone/media", auth.PermOutreach, h.PhoneCreateMedia},
		{"DELETE", "/api/phone/media/:id", auth.PermOutreach, h.PhoneReleaseMedia},
		{"GET", "/api/phone/media/:id/ws", auth.PermOutreach, h.PhoneMediaWS},
		{"POST", "/api/phone/calls", auth.PermOutreach, h.PhoneStartCall},
		{"GET", "/api/phone/calls/active", auth.PermOutreach, h.PhoneActiveCalls},
		{"DELETE", "/api/phone/calls/:id", auth.PermOutreach, h.PhoneHangup},
		{"POST", "/api/phone/calls/:id/dtmf", auth.PermOutreach, h.PhoneDTMF},
		{"POST", "/api/phone/logs/:id/sync", auth.PermOutreach, h.PhoneSyncLog},
		{"GET", "/api/phone/logs/:id/transcript", auth.PermOutreach, h.PhoneTranscript},
		{"GET", "/api/phone/assist/:id/events", auth.PermOutreach, h.PhoneAssistEvents},
		{"POST", "/api/phone/assist/:id/suggest", auth.PermOutreach, h.PhoneAssistSuggest},
		{"GET", "/prospecting", auth.PermCRM, h.ShowProspecting},
		{"POST", "/api/prospecting/jobs", auth.PermOutreach, h.CreateDiscoveryJob},
		{"GET", "/api/prospecting/jobs", auth.PermCRM, h.DiscoveryJobsFragment},
		{"GET", "/api/prospecting/jobs/:id", auth.PermOutreach, h.GetDiscoveryJob},
		{"POST", "/api/prospecting/jobs/:id/cancel", auth.PermOutreach, h.CancelDiscoveryJob},
		{"POST", "/api/prospecting/jobs/:id/resume", auth.PermOutreach, h.ResumeDiscoveryJob},
		{"POST", "/api/prospecting/jobs/:id/retry", auth.PermOutreach, h.RetryDiscoveryLeads},
		{"GET", "/api/prospecting/leads", auth.PermOutreach, h.ListProspectLeadsAPI},
		{"POST", "/api/prospecting/leads/approve", auth.PermOutreach, h.ApproveProspectLeads},
		{"POST", "/api/prospecting/leads/import", auth.PermOutreach, h.ImportProspectLeadsToCRM},
		{"POST", "/api/prospecting/leads/reject", auth.PermOutreach, h.RejectProspectLeads},
	}
}

// Register 装上登录检查和全部接口。装完后逐个核对，有接口没写明谁能访问就返回错误，程序不启动。
func (h *Handler) Register(r *gin.Engine) error {
	access := map[string]string{}
	r.Use(h.guard(access))
	// 静态文件只有样式和脚本，登录页也要用。上传的图片要登录才能看。
	r.Static("/static", "web/static")
	r.Static("/uploads", "uploads")
	for _, m := range []string{"GET ", "HEAD "} {
		access[m+"/static/*filepath"] = public
		access[m+"/uploads/*filepath"] = auth.PermCRM
	}
	for _, x := range h.routes() {
		access[x.method+" "+x.path] = x.access
		r.Handle(x.method, x.path, x.handle)
	}
	return checkAccess(r, access)
}

func checkAccess(r *gin.Engine, access map[string]string) error {
	for _, x := range r.Routes() {
		if access[x.Method+" "+x.Path] == "" {
			return fmt.Errorf("接口 %s %s 没有写明谁能访问", x.Method, x.Path)
		}
	}
	return nil
}
