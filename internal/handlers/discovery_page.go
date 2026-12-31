package handlers

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"clanreach/internal/models"
	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

// discoveryView 是一个任务在页面上的样子。
type discoveryView struct {
	models.DiscoveryJob
	Place               string
	StatusLabel         string
	StatusClass         string
	Progress            string
	Note                string // 出了什么问题
	NoteClass           string
	ScoredCount         int
	UnscoredCount       int
	BelowThresholdCount int
	FailedCount         int
	Active              bool // 后台还在动，页面要接着刷新
	CanCancel           bool
	ResumeLabel         string // 空 = 没有可以接着做的
	Issues              []store.ProspectLeadIssue
}

func (h *Handler) discoveryView(job models.DiscoveryJob) (discoveryView, error) {
	v := discoveryView{DiscoveryJob: job, Place: strings.TrimSpace(job.Region + " " + job.Country)}
	searches, err := h.store.ListDiscoverySearches(job.ID)
	if err != nil {
		return v, err
	}
	counts, err := h.store.ProspectLeadCounts(job.ID)
	if err != nil {
		return v, err
	}
	merged, err := discoveredStores(searches)
	if err != nil {
		return v, err
	}
	v.UnscoredCount, v.FailedCount, v.BelowThresholdCount = counts["analyzing"], counts["failed"], counts["below_threshold"]
	v.ScoredCount = job.FoundCount - v.UnscoredCount - v.FailedCount
	todo, failedSearches := 0, 0
	for _, x := range searches {
		switch x.Status {
		case store.SearchTodo, store.SearchDone:
			todo++
		case store.SearchFailed:
			failedSearches++
		}
	}
	live := h.discovery.live(job.ID)
	v.Active = live
	if !live && (job.Status == store.DiscoveryRunning || job.Status == store.DiscoveryPending) {
		now, err := h.store.GetDiscoveryJob(job.ID) // 可能刚好做完，重读一次
		if err != nil {
			return v, err
		}
		v.Status, v.ErrorMessage = now.Status, now.ErrorMessage
		if now.Status == store.DiscoveryRunning || now.Status == store.DiscoveryPending {
			// 记成在跑，其实没人在做：当作中断，让人能点继续。
			v.Status, v.ErrorMessage = store.DiscoveryInterrupted, "任务停下来了"
		}
	}
	v.Note = v.ErrorMessage
	left := strconv.Itoa(v.UnscoredCount) + " 家还没评"
	switch v.Status {
	case store.DiscoveryPending, store.DiscoveryRunning:
		v.CanCancel, v.StatusLabel, v.StatusClass = true, "正在评分", "tag-sales"
		found := "找到 " + strconv.Itoa(job.FoundCount) + " 家"
		if todo > 0 {
			v.StatusLabel = "正在搜索"
			v.FoundCount = max(job.FoundCount, len(merged))
			v.Progress = "搜索 " + strconv.Itoa(len(searches)-todo) + " / " + strconv.Itoa(len(searches)) + "，已找到 " + strconv.Itoa(v.FoundCount) + " 家"
		} else if v.UnscoredCount > 0 {
			v.Progress = found + "，正在评第 " + strconv.Itoa(v.ScoredCount+v.FailedCount+1) + " 家"
		} else {
			v.Progress = found
		}
		if h.pace.slow() && v.UnscoredCount > 0 {
			v.Note, v.NoteClass = "对方服务太忙，已经放慢，会自动接着评。", "alert-warn"
		}
	case store.DiscoveryCompleted:
		v.StatusLabel, v.StatusClass = "已完成", "tag-ok"
		switch {
		case job.FoundCount > 0:
			v.Progress = "找到 " + strconv.Itoa(job.FoundCount) + " 家"
		case len(merged) > 0:
			v.Progress = "找到的 " + strconv.Itoa(len(merged)) + " 家都已经在客户里了"
		case failedSearches > 0:
			v.Progress = "查成的部分没有找到店"
		default:
			v.Progress = "都查过了，这个地区没有找到店。换个写法或扩大地区再试"
		}
		if v.Note != "" {
			v.Note, v.NoteClass = "有一部分没查成，可能漏了一些店："+v.Note+"。", "alert-warn"
		}
		if failedSearches > 0 {
			v.ResumeLabel = "重查没查成的部分"
		} else if v.UnscoredCount > 0 {
			v.ResumeLabel = "继续"
		}
	case store.DiscoveryFailed:
		v.StatusLabel, v.StatusClass, v.NoteClass, v.ResumeLabel = "失败", "tag-bad", "alert-error", "再试一次"
		v.Progress = "搜索没查成，不是没有店"
		if v.Note != "" {
			v.Note += "。"
		}
		if len(searches) == 0 {
			v.Progress = "没有做完"
		}
	case store.DiscoveryCancelled:
		v.StatusLabel, v.StatusClass, v.ResumeLabel = "已取消", "tag-muted", "继续"
		v.Progress = "已找到的 " + strconv.Itoa(job.FoundCount) + " 家都留着，" + left
		if live {
			v.Note, v.NoteClass = "正在收尾，手上这一步做完就停。", "alert-muted"
		}
	default:
		v.StatusLabel, v.StatusClass, v.NoteClass, v.ResumeLabel = "中断", "tag-warn", "alert-warn", "继续"
		v.Progress = "已找到 " + strconv.Itoa(job.FoundCount) + " 家，" + left
		if v.Note != "" {
			v.Note += "。处理好后点「继续」，评过的不会再花钱。"
		}
	}
	if v.UnscoredCount+v.FailedCount > 0 && !v.CanCancel || v.FailedCount > 0 {
		if v.Issues, err = h.store.ProspectLeadIssues(job.ID); err != nil {
			return v, err
		}
	}
	return v, nil
}

func (h *Handler) discoveryViews() ([]discoveryView, error) {
	jobs, err := h.store.ListDiscoveryJobs(10)
	if err != nil {
		return nil, err
	}
	out := make([]discoveryView, 0, len(jobs))
	for _, j := range jobs {
		v, err := h.discoveryView(j)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// DiscoveryJobsFragment 返回「最近的任务」这一块，页面隔几秒取一次。
func (h *Handler) DiscoveryJobsFragment(c *gin.Context) {
	jobs, err := h.discoveryViews()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取任务失败"})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.HTML(http.StatusOK, "discovery-jobs", gin.H{"Jobs": jobs})
}

// discoveryJob 按网址里的编号取任务，取不到时已经回复过了。
func (h *Handler) discoveryJob(c *gin.Context) (models.DiscoveryJob, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的任务 ID"})
		return models.DiscoveryJob{}, false
	}
	job, err := h.store.GetDiscoveryJob(id)
	if errors.Is(err, sql.ErrNoRows) {
		c.JSON(http.StatusNotFound, gin.H{"error": "任务不存在"})
		return job, false
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取任务失败"})
		return job, false
	}
	return job, true
}

func (h *Handler) GetDiscoveryJob(c *gin.Context) {
	job, ok := h.discoveryJob(c)
	if !ok {
		return
	}
	v, err := h.discoveryView(job)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取任务失败"})
		return
	}
	c.JSON(http.StatusOK, v)
}

func (h *Handler) CancelDiscoveryJob(c *gin.Context) {
	job, ok := h.discoveryJob(c)
	if !ok {
		return
	}
	stopped, err := h.cancelDiscovery(job.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "取消失败，请再试一次"})
		return
	}
	if !stopped {
		c.JSON(http.StatusConflict, gin.H{"error": "任务已经停了"})
		return
	}
	h.store.AddSystemLog("info", "prospecting", "获客任务 #"+strconv.FormatInt(job.ID, 10)+" 已取消")
	c.JSON(http.StatusOK, gin.H{"message": "已取消，找到的店都留着"})
}

// ResumeDiscoveryJob 接着做：没查成的重查，没评的接着评，评过的不动。
func (h *Handler) ResumeDiscoveryJob(c *gin.Context) {
	job, ok := h.discoveryJob(c)
	if !ok {
		return
	}
	v, err := h.discoveryView(job)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取任务失败"})
		return
	}
	if v.ResumeLabel == "" {
		c.JSON(http.StatusConflict, gin.H{"error": "这个任务正在做或已经做完了"})
		return
	}
	searches, err := h.store.ListDiscoverySearches(job.ID)
	if err == nil && len(searches) == 0 && job.FoundCount == 0 { // 旧版本留下的，还没开始搜就停了
		if err = h.store.AddDiscoverySearches(job.ID, services.BuildProspectSearchQueries(job.Country, job.Region)); err == nil {
			searches, err = h.store.ListDiscoverySearches(job.ID)
		}
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取任务失败"})
		return
	}
	if err := h.discoveryReady(job.ID, searches); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if _, err := h.store.RequeueFailedSearches(job.ID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "没能继续，请再试一次"})
		return
	}
	h.health.RetryNow()
	if err := h.startDiscovery(job.ID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "没能继续，请再试一次"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "接着做了"})
}

// RetryDiscoveryLeads 重评没评成的店。
func (h *Handler) RetryDiscoveryLeads(c *gin.Context) {
	job, ok := h.discoveryJob(c)
	if !ok {
		return
	}
	if err := h.discoveryReady(job.ID, nil); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	rescore, restored, err := h.store.RetryFailedLeads(job.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "重试失败，请再试一次"})
		return
	}
	if rescore+restored == 0 {
		c.JSON(http.StatusConflict, gin.H{"error": "没有要重试的店"})
		return
	}
	if rescore > 0 {
		h.health.RetryNow()
		if err := h.startDiscovery(job.ID); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "重试失败，请再试一次"})
			return
		}
	}
	msg := ""
	if rescore > 0 {
		msg = "正在重评 " + strconv.FormatInt(rescore, 10) + " 家。"
	}
	if restored > 0 {
		msg += strconv.FormatInt(restored, 10) + " 家以前评过分，已放回待确认。"
	}
	c.JSON(http.StatusOK, gin.H{"message": msg})
}

// showSources 把来源换成页面上的名字。旧任务不管用哪家搜索都记成 serper，只能说是网页搜索。
func (h *Handler) showSources(leads []models.ProspectLead) {
	old := map[int64]bool{}
	for i := range leads {
		job := leads[i].JobID
		if _, ok := old[job]; !ok {
			searches, err := h.store.ListDiscoverySearches(job)
			old[job] = err == nil && len(searches) == 0
		}
		leads[i].DiscoverySource = sourceLabel(leads[i].DiscoverySource, old[job])
	}
}

func sourceLabel(source string, old bool) string {
	if source == "both" {
		return services.PlacesService + "、网页搜索"
	}
	var out []string
	for _, s := range strings.Split(source, "+") {
		switch {
		case s == "places":
			out = append(out, services.PlacesService)
		case old && s == "serper":
			out = append(out, "网页搜索")
		case s != "":
			out = append(out, services.SearchServiceLabel(s))
		}
	}
	return strings.Join(out, "、")
}
