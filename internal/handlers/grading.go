package handlers

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"clanreach/internal/models"
	"clanreach/internal/services"
	"clanreach/internal/store"

	"github.com/gin-gonic/gin"
)

const (
	gradeAutoEvery = 10 * time.Minute
	gradeIdle      = 30 * time.Second // 没有店要跑时，隔多久看一次

	// 对方太忙时一家最多试几次；官网暂时打不开的少试几次，隔开一点。
	gradeBusyTries  = 6
	gradeLaterTries = 3
	gradeLaterWait  = 2 * time.Minute
)

var errGradeBusy = errors.New("对方服务一直很忙")

// gradeStoreFunc 方便测试替换。
var gradeStoreFunc = services.GradeStore

// StartGrading 启动 AI 评级：评排着队的店，并定时给没评级的店自动补评。
func (h *Handler) StartGrading() {
	if err := h.store.RequeueInterruptedGrades(); err != nil {
		log.Printf("[Grade] 整理上次没评完的失败: %v", err)
	}
	for i := 0; i < paceMaxAtOnce; i++ {
		go func() {
			for {
				if wait := h.gradeStep(); wait > 0 {
					select {
					case <-h.gradeWake:
					case <-time.After(min(wait, gradeIdle)):
					}
				}
			}
		}()
	}
	go func() {
		t := time.NewTicker(gradeAutoEvery)
		defer t.Stop()
		for range t.C {
			h.autoGrade(time.Now())
		}
	}()
}

func (h *Handler) wakeGrading() {
	for i := 0; i < paceMaxAtOnce; i++ {
		select {
		case h.gradeWake <- struct{}{}:
		default:
		}
	}
}

// aiReady 看有没有设置 AI 秘钥。
func (h *Handler) aiReady() bool {
	rs, err := h.resolveSettings()
	return err == nil && h.deepseekFromSettings(rs).APIKey != ""
}

// autoGrade 给没评级的店排队，每天有上限。没设置 AI 秘钥时不排，免得白白用掉重试次数。
func (h *Handler) autoGrade(now time.Time) {
	rs, err := h.resolveSettings()
	if err != nil || rs.AutoGradeDaily <= 0 || !h.aiReady() {
		return
	}
	n, err := h.store.QueueGradeAuto(now, rs.AutoGradeDaily)
	if err != nil {
		log.Printf("[Grade] 自动补评排队失败: %v", err)
		return
	}
	if n > 0 {
		h.store.AddSystemLog("info", "customers", fmt.Sprintf("自动补评：%d 家没评级的店已排上", n))
		h.wakeGrading()
	}
}

// gradeStep 按现在的速度跑一家；还不能跑或没有店要跑时，返回要等多久。
func (h *Handler) gradeStep() time.Duration {
	start, wait := h.pace.begin()
	if wait > 0 {
		return wait
	}
	job, ok, err := h.store.ClaimGradeJob(h.pace.now())
	if err != nil {
		log.Printf("[Grade] 取任务失败: %v", err)
	}
	if err == nil && ok {
		h.doJob(job, start)
	}
	h.pace.end(ok)
	if !ok {
		return gradeIdle
	}
	return 0
}

// doJob 做一家：先补信息，再评级。
func (h *Handler) doJob(job store.GradeJob, start time.Time) {
	var err error
	usedAI := false
	if job.Fill {
		err = h.runFill(job)
	}
	if err == nil {
		if job.Fill && h.store.GradeJob(job.AccountID).NoGrade {
			err = h.store.FinishWithoutGrade(job)
		} else {
			usedAI = true
			err = h.runGrade(job)
		}
	}
	if err == nil {
		h.pace.success(usedAI)
		return
	}
	ce := services.AsCallError(err)
	if ce != nil && ce.Kind == services.CallStop {
		h.store.AddSystemLog("error", "customers", fmt.Sprintf("补全和 AI 评级停下来了，店铺 #%d: %v", job.AccountID, err))
		if err := h.store.StopGrades(job, ce.Text(), h.pace.now()); err != nil {
			log.Printf("[Grade] 停下来时出错: %v", err)
		}
		return
	}
	if ce != nil {
		wait := time.Duration(0)
		if ce.Kind == services.CallBusy {
			h.pace.slowDown(start, true, ce.RetryAfter)
		} else {
			wait = max(gradeLaterWait, ce.RetryAfter)
			if ce.Limited {
				h.pace.slowDown(start, false, 0)
			}
		}
		if !lastTry(job, ce) {
			log.Printf("[Grade] 店铺 #%d 第 %d 次没成，放回去再试: %v", job.AccountID, job.Tries+1, err)
			if err := h.store.RetryGrade(job, h.pace.now(), wait); err != nil {
				log.Printf("[Grade] 放回队列失败: %v", err)
			}
			return
		}
	}
	reason := "出了点问题"
	for _, known := range []error{services.ErrGradeSiteDown, services.ErrGradeNoInfo, services.ErrGradeAI, errNoAIKey} {
		if errors.Is(err, known) {
			reason = known.Error()
		}
	}
	if ce != nil && ce.Kind == services.CallBusy {
		reason = errGradeBusy.Error()
		if ce.Service != "" {
			reason = ce.Text()
		}
	}
	var ge *services.GradeError
	if errors.As(err, &ge) {
		reason = ge.Error()
	}
	h.store.AddSystemLog("error", "customers", fmt.Sprintf("AI 评级失败，店铺 #%d: %v", job.AccountID, err))
	if err := h.store.FailGrade(job, reason); err != nil {
		log.Printf("[Grade] 记录失败原因出错: %v", err)
	}
}

// lastTry 看这一家是不是已经试够了。
func lastTry(job store.GradeJob, ce *services.CallError) bool {
	if ce.Kind == services.CallLater {
		return job.Tries+1 >= gradeLaterTries
	}
	return job.Tries+1 >= gradeBusyTries
}

// runFill 查官网、用店名和地址搜，补信息。官网暂时打不开、搜索太忙时返回错误，等会儿再来；试够了、查不到、出错都不要紧，接着评级。
func (h *Handler) runFill(job store.GradeJob) (retry error) {
	found := false
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[Grade] 补信息出错 account=%d: %v", job.AccountID, r)
		}
		if retry != nil {
			return
		}
		if err := h.store.FinishFill(job, found); err != nil {
			log.Printf("[Grade] 记录补信息结果失败: %v", err)
		}
	}()
	filled, info, _, err := h.fillStoreInfo(job.AccountID, false, false)
	if ce := info.TryLater; err == nil && ce != nil {
		if !lastTry(job, ce) {
			return ce
		}
		// 官网一直超时的当作坏了，改用店名、地址搜，记成查过；说我们太快的不记，以后还能再点「补全」。
		if ce.Kind == services.CallLater && !ce.Limited {
			filled, info, _, err = h.fillStoreInfo(job.AccountID, true, true)
			if ce := info.TryLater; err == nil && ce != nil && ce.Kind == services.CallBusy && !lastTry(job, ce) {
				return ce
			}
		}
	}
	if err != nil {
		h.store.AddSystemLog("error", "customers", fmt.Sprintf("补全店铺 #%d 的信息失败: %v", job.AccountID, err))
		return nil
	}
	found = len(filled) > 0
	if !found && info.Note != "" && !info.Unsettled {
		h.store.AddSystemLog("info", "customers", fmt.Sprintf("补全店铺 #%d：%s，没补上", job.AccountID, info.Note))
	}
	return nil
}

var errNoAIKey = errors.New("还没设置 AI 秘钥")

func (h *Handler) runGrade(job store.GradeJob) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	rs, err := h.resolveSettings()
	if err != nil {
		return err
	}
	ds := h.deepseekFromSettings(rs)
	if ds.APIKey == "" {
		return errNoAIKey
	}
	account, err := h.store.GetAccountByID(job.AccountID)
	if err != nil {
		return err
	}
	cust := models.Customer{
		AccountID: account.ID, StoreName: account.DisplayName, Website: firstNonBlank(account.Website, account.Domain),
		Phone: account.Phone, Address: account.Address, State: account.State, ZipCode: account.ZipCode, Country: account.Country,
	}
	primary := h.primaryContact(account.ID)
	if primary != nil {
		cust.ID, cust.Email, cust.ManagerName = primary.ID, primary.Email, primary.ManagerName
	}
	report, _ := h.store.ResearchReport(account.ID)
	score, err := gradeStoreFunc(cust, report, h.researchOptions(rs), ds, job.Tries+1 >= gradeBusyTries)
	if err != nil {
		return err
	}
	grade := store.GradeFromScores(score.FitScore, score.WorthScore)
	job.Note = score.SearchNote
	saved, err := h.store.FinishGrade(job, grade)
	if err != nil {
		return err
	}
	if !saved {
		h.store.AddSystemLog("info", "customers", fmt.Sprintf("店铺 #%d 评的过程中已经手动选了评级，AI 的结果没有写入", account.ID))
		return nil
	}
	// 顺手把看法存下来。只有点名重评时才换掉原来的看法。
	if primary != nil && score.SummaryMarkdown != "" {
		if err := h.store.SaveGradeView(primary.ID, score.FitScore, score.WorthScore, score.SummaryMarkdown, job.Kind != store.GradeJobOne); err != nil {
			log.Printf("[Grade] 保存 AI 看法失败 account=%d: %v", account.ID, err)
		}
	}
	note := ""
	if job.Note != "" {
		note = "（这次没用上：" + job.Note + "）"
	}
	h.store.AddSystemLog("info", "customers", fmt.Sprintf("AI 给店铺 #%d (%s) 评为 %s：匹配 %d / 价值 %d%s",
		account.ID, account.DisplayName, grade, score.FitScore, score.WorthScore, note))
	return nil
}

// primaryContact 返回详情页「AI 看法」对应的那个联系人：TO 优先，没有 TO 就第一个。
func (h *Handler) primaryContact(accountID int64) *models.Contact {
	contacts, err := h.store.ListContactsByAccountID(accountID)
	if err != nil || len(contacts) == 0 {
		return nil
	}
	if g, err := h.store.AccountMailGroup(accountID); err == nil {
		for _, m := range g {
			for i := range contacts {
				if m.Role == store.RolePrimary && m.ContactID == contacts[i].ID {
					return &contacts[i]
				}
			}
		}
	}
	return &contacts[0]
}

// GradeCustomerByAI 是「AI 评级」：重评这一家，评好了替换原来的，包括手动固定的。
func (h *Handler) GradeCustomerByAI(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	if _, err := h.store.GetAccountByID(id); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "找不到这家店"})
		return
	}
	if !h.aiReady() {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请先在「设置」里填 AI 秘钥"})
		return
	}
	h.health.RetryNow()
	if err := h.store.QueueGradeOne(id); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	h.wakeGrading()
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// CustomerGradeStatus 告诉页面这家店评完没有。
func (h *Handler) CustomerGradeStatus(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	j := h.store.GradeJob(id)
	c.JSON(http.StatusOK, gin.H{"busy": j.Busy(), "failed": j.Status == "failed", "grade": h.store.AccountGrade(id)})
}

// FillMissing 是「补全这 N 家」：缺资料的补信息，没评级的由 AI 评级，在后台一家一家来。
// 已经有评级的不动；没设置 AI 秘钥时只补信息。
func (h *Handler) FillMissing(c *gin.Context) {
	ai := h.aiReady()
	h.health.RetryNow()
	n, err := h.store.QueueFillAndGrade(ai, h.canSearch())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	out := h.fillProgress()
	if !ai && out["active"] == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请先在「设置」里填 AI 秘钥，才能给没评级的店评级"})
		return
	}
	h.wakeGrading()
	out["queued"] = n
	c.JSON(http.StatusOK, out)
}

// FillProgress 返回「补全」的进度。
func (h *Handler) FillProgress(c *gin.Context) {
	c.JSON(http.StatusOK, h.fillProgress())
}

func (h *Handler) fillProgress() gin.H {
	b := h.store.CurrentGradeBatch()
	return gin.H{"trouble": strings.Join(h.health.Troubles(), "；"), "slow": b.Active > 0 && h.pace.slow(), "stopped": b.Stopped, "stop_reason": b.StopReason,
		"total": b.Total, "done": b.Done(), "active": b.Active, "failed": b.Failed, "filled": b.Filled, "graded": b.Graded}
}

const keyServiceTrouble = "service_trouble"

// newHealth 记着哪个搜索服务坏了；存进设置表，重启后提示还在。
func newHealth(st *store.Store) *services.ServiceHealth {
	saved, _ := st.GetSetting(keyServiceTrouble)
	return services.NewServiceHealth(saved,
		func(saved string) {
			if err := st.SetSetting(keyServiceTrouble, saved); err != nil {
				log.Printf("[Grade] 保存搜索服务状态失败: %v", err)
			}
		},
		func(text, detail string) { st.AddSystemLog("error", "customers", text+"。详细："+detail) },
		func(service string) {
			st.AddSystemLog("info", "customers", service+"恢复正常了")
			if err := st.ResetGradeTries(); err != nil {
				log.Printf("[Grade] 重新排没评出来的店失败: %v", err)
			}
		})
}
