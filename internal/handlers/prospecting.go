package handlers

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"clanreach/internal/models"
	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

func sanitizeProspectLeads(leads []models.ProspectLead) []models.ProspectLead {
	for i := range leads {
		leads[i].Email = services.SanitizeEmail(leads[i].Email)
	}
	return leads
}

func (h *Handler) ShowProspecting(c *gin.Context) {
	leads, err := h.store.ListProspectLeads("pending_review", 0)
	if err != nil {
		c.String(http.StatusInternalServerError, "读取线索失败，请稍后再试")
		return
	}
	h.showSources(leads)
	jobs, err := h.discoveryViews()
	if err != nil {
		c.String(http.StatusInternalServerError, "读取任务失败，请稍后再试")
		return
	}
	h.page(c, http.StatusOK, "prospecting.html", gin.H{
		"Title": "找新客户",
		"Leads": sanitizeProspectLeads(leads),
		"Jobs":  jobs,
	})
}

type createDiscoveryJobRequest struct {
	Country       string `json:"country"`
	Region        string `json:"region"`
	MaxResults    int    `json:"max_results"`
	MinFitScore   int    `json:"min_fit_score"`
	MinWorthScore int    `json:"min_worth_score"`
}

func (h *Handler) CreateDiscoveryJob(c *gin.Context) {
	var req createDiscoveryJobRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}
	country := strings.TrimSpace(req.Country)
	region := strings.TrimSpace(req.Region)
	if country == "" && region == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请填写国家或地区"})
		return
	}

	rs, err := h.mySettings(c)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if err := h.validateProspectingSettings(rs); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	jobID, err := h.mine(c).CreateDiscoveryJob(country, region, req.MaxResults, req.MinFitScore, req.MinWorthScore)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	h.health.RetryNow()
	if err := h.store.AddDiscoverySearches(jobID, services.BuildProspectSearchQueries(country, region)); err != nil {
		_ = h.store.SetDiscoveryStatus(jobID, store.DiscoveryFailed, "没能开始")
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if err := h.startDiscovery(jobID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"message": "获客任务已启动",
		"job_id":  jobID,
	})
}

func (h *Handler) validateProspectingSettings(rs *store.RuntimeSettings) error {
	if rs.GooglePlacesAPIKey == "" {
		return fmt.Errorf("请先在系统设置中配置 Google Places API Key")
	}
	if services.NewWebSearchProvider(h.researchOptions(rs)) == nil {
		return fmt.Errorf("请先在系统设置中选一家联网搜索并填上秘钥")
	}
	if rs.AIKey() == "" {
		return fmt.Errorf("请先配置 AI 秘钥")
	}
	return nil
}

func (h *Handler) ListProspectLeadsAPI(c *gin.Context) {
	status := strings.TrimSpace(c.Query("status"))
	if status == "" {
		status = "pending_review"
	}
	var jobID int64
	if j := strings.TrimSpace(c.Query("job_id")); j != "" {
		jobID, _ = strconv.ParseInt(j, 10, 64)
	}
	leads, err := h.store.ListProspectLeads(status, jobID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	h.showSources(leads)
	c.JSON(http.StatusOK, gin.H{"leads": sanitizeProspectLeads(leads)})
}

type prospectLeadIDsRequest struct {
	LeadIDs []int64 `json:"lead_ids"`
}

type prospectImportResult struct {
	Imported    int
	Skipped     int
	Rejected    int
	Failed      int      // 没入库，还留在待确认里
	FailedNames []string // 前几家的名字
	ContactIDs  []int64
	OutreachIDs []int64
}

// importProspectLeads writes pending_review leads into CRM with AI scores.
// 入库失败的留在待确认里，不丢评分，可以直接再试。
// Leads without a usable email are skipped. Successfully imported leads are marked imported.
func (h *Handler) importProspectLeads(st *store.Store, leadIDs []int64) (prospectImportResult, error) {
	var out prospectImportResult
	leads, err := h.store.ListProspectLeadsByIDs(leadIDs)
	if err != nil {
		return out, err
	}

	fail := func(lead models.ProspectLead, err error) {
		out.Failed++
		if len(out.FailedNames) < 3 {
			out.FailedNames = append(out.FailedNames, firstNonBlank(lead.StoreName, lead.Email))
		}
		h.store.AddSystemLog("error", "prospecting", fmt.Sprintf("线索 #%d 入库失败: %v", lead.ID, err))
	}
	for _, lead := range leads {
		if lead.Status != "pending_review" {
			out.Rejected++
			continue
		}
		if strings.TrimSpace(lead.Email) == "" || !services.IsPlausibleEmail(lead.Email) {
			if err := h.store.UpdateProspectLeadStatus(lead.ID, "send_skipped", nil); err != nil {
				fail(lead, err)
				continue
			}
			out.Skipped++
			continue
		}

		cust := lead.ToCustomer()
		_, err := st.ImportContactRow(store.ImportRowInput{
			Email:     cust.Email,
			StoreName: cust.StoreName,
			Website:   cust.Website,
			Phone:     cust.Phone,
			Address:   cust.Address,
			State:     cust.State,
			ZipCode:   cust.ZipCode,
			Country:   cust.Country,
		}, nil)
		if err != nil {
			fail(lead, err)
			continue
		}

		contact, err := h.store.GetContactByEmail(cust.Email)
		if err != nil {
			fail(lead, err)
			continue
		}
		score := models.ProspectScoresToContactScore(lead.FitScore, lead.WorthScore)
		_ = h.store.SetContactAIScores(contact.ID, score, lead.FitScore, lead.WorthScore, lead.AISummary)

		cid := contact.ID
		if err := h.store.UpdateProspectLeadStatus(lead.ID, "imported", &cid); err != nil {
			fail(lead, err) // 没记下来就不写信，免得下次再批准时写第二封
			continue
		}
		out.ContactIDs = append(out.ContactIDs, contact.ID)
		out.Imported++
		if strings.TrimSpace(cust.Website) != "" {
			out.OutreachIDs = append(out.OutreachIDs, contact.ID)
		}
	}
	return out, nil
}

// importFailure 说清楚几家没入库；全部没入库时直接回复失败，返回 true。
func importFailure(c *gin.Context, r prospectImportResult) (note string, done bool) {
	if r.Failed == 0 {
		return "", false
	}
	note = fmt.Sprintf("%d 家没能入库（%s", r.Failed, strings.Join(r.FailedNames, "、"))
	if r.Failed > len(r.FailedNames) {
		note += " 等"
	}
	note += "），还在待确认里，可以再试，原因在日志里"
	if r.Imported > 0 {
		return "；" + note, false
	}
	c.JSON(http.StatusInternalServerError, gin.H{"error": "一家都没有入库：" + note, "imported": 0, "skipped": r.Skipped, "rejected": r.Rejected, "failed": r.Failed})
	return "", true
}

func (h *Handler) ImportProspectLeadsToCRM(c *gin.Context) {
	var req prospectLeadIDsRequest
	if err := c.ShouldBindJSON(&req); err != nil || len(req.LeadIDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请选择至少一条线索"})
		return
	}

	result, err := h.importProspectLeads(h.mine(c), req.LeadIDs)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	h.store.AddSystemLog("info", "prospecting", fmt.Sprintf(
		"线索入库客户管理：成功 %d，失败 %d，跳过 %d，忽略 %d",
		result.Imported, result.Failed, result.Skipped, result.Rejected,
	))
	note, done := importFailure(c, result)
	if done {
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"message":  fmt.Sprintf("已添加 %d 家到客户管理，跳过 %d 条（无邮箱），忽略 %d 条", result.Imported, result.Skipped, result.Rejected) + note,
		"imported": result.Imported,
		"failed":   result.Failed,
		"skipped":  result.Skipped,
		"rejected": result.Rejected,
	})
}

func (h *Handler) ApproveProspectLeads(c *gin.Context) {
	var req prospectLeadIDsRequest
	if err := c.ShouldBindJSON(&req); err != nil || len(req.LeadIDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请选择至少一条线索"})
		return
	}

	rs, err := h.mySettings(c)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if rs.ProductContext == "" || strings.TrimSpace(rs.SenderName) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "批准发信前请先在系统设置填写产品介绍与发信人姓名"})
		return
	}
	ds := h.deepseekFromSettings(rs)

	result, err := h.importProspectLeads(h.mine(c), req.LeadIDs)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	note, done := importFailure(c, result)
	if done {
		return
	}

	if len(result.OutreachIDs) > 0 {
		go h.runAIOutreachForContacts(h.mine(c), result.OutreachIDs, rs, ds, store.CampaignScheduleOpts{Status: "draft", ScheduleMode: models.ScheduleModeUniform})
	}

	c.JSON(http.StatusOK, gin.H{
		"message":  fmt.Sprintf("已批准 %d 条，入库 %d 条，发信调度 %d 条，跳过 %d 条（无邮箱）", result.Imported, result.Imported, len(result.OutreachIDs), result.Skipped) + note,
		"imported": result.Imported,
		"failed":   result.Failed,
		"queued":   len(result.OutreachIDs),
		"skipped":  result.Skipped,
		"rejected": result.Rejected,
	})
}

func (h *Handler) RejectProspectLeads(c *gin.Context) {
	var req prospectLeadIDsRequest
	if err := c.ShouldBindJSON(&req); err != nil || len(req.LeadIDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请选择至少一条线索"})
		return
	}
	var n int
	for _, id := range req.LeadIDs {
		lead, err := h.store.GetProspectLead(id)
		if err != nil || lead.Status != "pending_review" {
			continue
		}
		if err := h.store.UpdateProspectLeadStatus(id, "rejected", nil); err == nil {
			n++
		}
	}
	c.JSON(http.StatusOK, gin.H{"message": fmt.Sprintf("已拒绝 %d 条", n), "rejected": n})
}

func (h *Handler) runAIOutreachForContacts(st *store.Store, contactIDs []int64, rs *store.RuntimeSettings, ds *services.DeepSeekClient, scheduleOpts store.CampaignScheduleOpts) {
	h.processAIOutreach(st, contactIDs, rs, ds, scheduleOpts)
}
