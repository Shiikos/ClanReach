package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"clanreach/internal/models"
	"clanreach/internal/services"
	"clanreach/internal/store"
)

const (
	searchTries        = 3                // 搜索太忙时一次最多试几回
	searchMaxWait      = 2 * time.Minute  // 对方要求等得比这还久，就先当没查成
	searchFirstWait    = 10 * time.Second // 第一次重试前等多久
	researchBusyTries  = 2                // 评分前查资料时搜索被限流，最多重来几次
	discoveryBadInARow = 3                // 连着几家都评不出来，多半是设置有问题，先停下
)

// discoveryRuns 管正在跑的找新客户任务。改任务状态都要拿着 mu，免得「取消」「继续」和后台互相覆盖。
type discoveryRuns struct {
	mu sync.Mutex
	m  map[int64]*discoveryRun

	// 下面几个方便测试替换。
	sleep    func(ctx context.Context, d time.Duration)
	places   func(o services.CustomerResearchOptions, country, region string, n int) ([]services.PlaceResult, error)
	web      func(o services.CustomerResearchOptions, p services.WebSearchProvider, query string) ([]services.SearchResult, error)
	research func(lead models.ProspectLead, o services.CustomerResearchOptions) (services.CustomerResearchInput, error)
	score    func(r services.CustomerResearchInput, ds *services.DeepSeekClient) (models.ProspectScoreResult, error)
}

type discoveryRun struct {
	cancel context.CancelFunc
	again  bool // 这一遍结束后再来一遍：刚取消又点了继续，或者快结束时点了重试
}

func newDiscoveryRuns() *discoveryRuns {
	return &discoveryRuns{
		m: map[int64]*discoveryRun{},
		sleep: func(ctx context.Context, d time.Duration) {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-ctx.Done():
			case <-t.C:
			}
		},
		places: services.CustomerResearchOptions.SearchRegion,
		web: func(o services.CustomerResearchOptions, p services.WebSearchProvider, query string) ([]services.SearchResult, error) {
			return o.SearchWeb(p, query, 5)
		},
		research: services.GatherProspectResearch,
		score:    services.ScoreProspectResearch,
	}
}

func (d *discoveryRuns) live(id int64) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.m[id] != nil
}

// startDiscovery 开始或接着做一个任务。同一个任务同时只有一个在跑；已经在跑时，等这一遍结束再看一次有没有剩下的。
func (h *Handler) startDiscovery(id int64) error {
	d := h.discovery
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := h.store.SetDiscoveryStatus(id, store.DiscoveryRunning, ""); err != nil {
		return err
	}
	if run := d.m[id]; run != nil {
		run.again = true
		return nil
	}
	run := &discoveryRun{}
	d.m[id] = run
	ctx, cancel := context.WithCancel(context.Background())
	run.cancel = cancel
	go h.discoveryLoop(ctx, id, run)
	return nil
}

func (h *Handler) discoveryLoop(ctx context.Context, id int64, run *discoveryRun) {
	d := h.discovery
	for {
		h.discoveryPass(ctx, id)
		d.mu.Lock()
		run.cancel()
		if run.again {
			run.again = false
			err := h.store.SetDiscoveryStatus(id, store.DiscoveryRunning, "")
			if err == nil {
				ctx, run.cancel = context.WithCancel(context.Background())
				d.mu.Unlock()
				continue
			}
			log.Printf("[Discovery] 任务 #%d 接着做时出错: %v", id, err)
		}
		delete(d.m, id)
		d.mu.Unlock()
		return
	}
}

// cancelDiscovery 停下任务，已经找到的留着。没在跑返回 false。
func (h *Handler) cancelDiscovery(id int64) (bool, error) {
	d := h.discovery
	d.mu.Lock()
	defer d.mu.Unlock()
	job, err := h.store.GetDiscoveryJob(id)
	if err != nil {
		return false, err
	}
	if job.Status != store.DiscoveryPending && job.Status != store.DiscoveryRunning {
		return false, nil
	}
	if err := h.store.SetDiscoveryStatus(id, store.DiscoveryCancelled, ""); err != nil {
		return false, err
	}
	if run := d.m[id]; run != nil {
		run.again = false
		run.cancel()
	}
	return true, nil
}

// settleDiscovery 写下这一遍的结果。已经被取消的不写。
func (h *Handler) settleDiscovery(ctx context.Context, id int64, status, message string) {
	h.discovery.mu.Lock()
	defer h.discovery.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	if err := h.store.SetDiscoveryStatus(id, status, message); err != nil {
		log.Printf("[Discovery] 记录任务 #%d 的结果失败: %v", id, err)
	}
	level := "info"
	if status != store.DiscoveryCompleted {
		level = "error"
	}
	text := map[string]string{store.DiscoveryCompleted: "完成", store.DiscoveryFailed: "失败", store.DiscoveryInterrupted: "中断"}[status]
	if message != "" {
		text += "：" + message
	}
	h.store.AddSystemLog(level, "prospecting", fmt.Sprintf("获客任务 #%d %s", id, text))
}

// ResumeDiscoveryJobs 在启动时接着做上次没做完的任务。接不上的标成中断，页面上可以点「继续」。
func (h *Handler) ResumeDiscoveryJobs() {
	ids, err := h.store.UnfinishedDiscoveryJobs()
	if err != nil {
		log.Printf("[Discovery] 读取没做完的任务失败: %v", err)
		return
	}
	for _, id := range ids {
		why := ""
		searches, err := h.store.ListDiscoverySearches(id)
		if err == nil && len(searches) == 0 {
			// 旧版本留下的，可能停了很久，不自己花钱接着做。
			why = "程序升级或重启前没有做完"
		} else if err == nil {
			err = h.discoveryReady(id, searches)
		}
		if err != nil {
			why = "程序重启后没能自动接着做：" + err.Error()
		} else if why == "" {
			if err = h.startDiscovery(id); err == nil {
				h.store.AddSystemLog("info", "prospecting", fmt.Sprintf("程序重启，接着做获客任务 #%d", id))
				continue
			}
			why = "程序重启后没能自动接着做"
			log.Printf("[Discovery] 接着做任务 #%d 失败: %v", id, err)
		}
		h.settleDiscovery(context.Background(), id, store.DiscoveryInterrupted, why)
	}
}

// discoverySettings 用发起人的设置。
func (h *Handler) discoverySettings(id int64) (*store.RuntimeSettings, error) {
	owner, err := h.store.DiscoveryOwner(id)
	if err != nil {
		return nil, err
	}
	return h.store.As(owner).ResolveSettings(h.cfg)
}

// discoveryReady 看设置够不够接着做：还要搜索的，搜索和 AI 都要；只剩评分的，有 AI 就行。
func (h *Handler) discoveryReady(id int64, searches []store.DiscoverySearch) error {
	rs, err := h.discoverySettings(id)
	if err != nil {
		return err
	}
	for _, x := range searches {
		if x.Status == store.SearchTodo || x.Status == store.SearchFailed {
			return h.validateProspectingSettings(rs)
		}
	}
	if rs.AIKey() == "" {
		return errors.New("请先配置 AI 秘钥")
	}
	return nil
}

// discoveryPass 从停下的地方往后做一遍：没查的搜索、没存的线索、没评的店。
func (h *Handler) discoveryPass(ctx context.Context, id int64) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[Discovery] 任务 #%d 出错: %v", id, r)
			h.settleDiscovery(ctx, id, store.DiscoveryInterrupted, "程序出了点问题，详细情况看日志")
		}
	}()
	broken := func(what string, err error) {
		log.Printf("[Discovery] 任务 #%d %s: %v", id, what, err)
		h.settleDiscovery(ctx, id, store.DiscoveryInterrupted, what)
	}
	job, err := h.store.GetDiscoveryJob(id)
	if err != nil {
		broken("读取任务失败", err)
		return
	}
	rs, err := h.discoverySettings(id)
	if err != nil {
		broken("读取设置失败", err)
		return
	}
	opts := h.researchOptions(rs)
	if err := h.discoverySearch(ctx, job, opts); err != nil {
		broken("保存搜索结果失败", err)
		return
	}
	// 取消了也把已经找到的存下来。
	searches, err := h.saveDiscovered(job)
	if err != nil {
		broken("保存找到的店失败", err)
		return
	}
	if ctx.Err() != nil {
		return
	}
	if trouble, all := searchTrouble(searches); all {
		h.settleDiscovery(ctx, id, store.DiscoveryFailed, trouble)
		return
	}
	if why := h.scoreDiscovered(ctx, job, opts, h.deepseekFromSettings(rs)); why != "" {
		h.settleDiscovery(ctx, id, store.DiscoveryInterrupted, why)
		return
	}
	trouble, _ := searchTrouble(searches)
	h.settleDiscovery(ctx, id, store.DiscoveryCompleted, trouble)
}

// searchTrouble 说清楚哪部分没查成；all 为真表示一次都没查成。
func searchTrouble(searches []store.DiscoverySearch) (text string, all bool) {
	var parts []string
	failed, web, webFailed := 0, 0, 0
	var webWhy []string
	for _, x := range searches {
		if x.Kind == "web" {
			web++
		}
		if x.Status != store.SearchFailed {
			continue
		}
		failed++
		if x.Kind != "web" {
			parts = append(parts, x.Error)
			continue
		}
		webFailed++
		seen := false
		for _, w := range webWhy {
			seen = seen || w == x.Error
		}
		if !seen {
			webWhy = append(webWhy, x.Error)
		}
	}
	if webFailed > 0 {
		s := strings.Join(webWhy, "；")
		if webFailed < web {
			s += fmt.Sprintf("（网页搜索 %d 次里有 %d 次没查成）", web, webFailed)
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, "；"), failed > 0 && failed == len(searches)
}

// discoverySearch 做还没做的搜索，每次查完马上存。没查成的记下原因，不影响别的。
func (h *Handler) discoverySearch(ctx context.Context, job models.DiscoveryJob, opts services.CustomerResearchOptions) error {
	searches, err := h.store.ListDiscoverySearches(job.ID)
	if err != nil {
		return err
	}
	searcher := services.NewWebSearchProvider(opts)
	webBusy := false
	for _, x := range searches {
		if x.Status != store.SearchTodo {
			continue
		}
		var found []services.ProspectCandidate
		var why string
		for try := 1; ; try++ {
			if ctx.Err() != nil {
				return nil
			}
			found, why, err = h.searchOnce(job, opts, searcher, &x)
			ce := services.AsCallError(err)
			if ce == nil || ce.Kind != services.CallBusy || try >= searchTries || ce.RetryAfter > searchMaxWait || (webBusy && x.Kind == "web") {
				webBusy = webBusy || (x.Kind == "web" && ce != nil && ce.Kind == services.CallBusy)
				break
			}
			h.discovery.sleep(ctx, max(ce.RetryAfter, time.Duration(try)*searchFirstWait))
		}
		x.Status, x.Error, x.Found = store.SearchDone, "", ""
		if err != nil {
			x.Status, x.Error = store.SearchFailed, why
			h.store.AddSystemLog("warning", "prospecting", fmt.Sprintf("任务 #%d 有一次搜索没查成：%s", job.ID, why))
		} else {
			raw, err := json.Marshal(found)
			if err != nil {
				return err
			}
			x.Found = string(raw)
		}
		if err := h.store.SaveDiscoverySearch(job.ID, x); err != nil {
			return err
		}
	}
	return nil
}

func (h *Handler) searchOnce(job models.DiscoveryJob, opts services.CustomerResearchOptions, searcher services.WebSearchProvider, x *store.DiscoverySearch) ([]services.ProspectCandidate, string, error) {
	var found []services.ProspectCandidate
	if x.Kind == "places" {
		x.Provider = "places"
		places, err := h.discovery.places(opts, job.Country, job.Region, job.MaxResults)
		if err != nil {
			return nil, services.PlacesFailureText(err), err
		}
		for _, p := range places {
			found = append(found, clipCandidate(services.CandidateFromPlace(p, job.Country, job.Region)))
		}
		return found, "", nil
	}
	if searcher == nil {
		return nil, "网页搜索还没填秘钥，到设置页填上", errors.New("没有搜索服务")
	}
	x.Provider = searcher.Name()
	results, err := h.discovery.web(opts, searcher, x.Query)
	if err != nil {
		return nil, services.SearchFailureText(searcher, err), err
	}
	for _, r := range results {
		c := services.CandidateFromSearchResult(r, job.Country, job.Region, searcher.Name())
		if !services.IsNoiseDomain(c.Domain) { // 空域名也算
			found = append(found, clipCandidate(c))
		}
	}
	return found, "", nil
}

// clipCandidate 外来的文字不可信，太长的截断。
func clipCandidate(c services.ProspectCandidate) services.ProspectCandidate {
	for _, p := range []*string{&c.StoreName, &c.Phone, &c.Address} {
		*p = snippet(*p, 300)
	}
	if len(c.Website) > 1000 { // 截断的网址打不开，只留域名
		c.Website = ""
		if c.Domain != "" {
			c.Website = "https://" + c.Domain
		}
	}
	return c
}

// discoveredStores 把各次搜索找到的店合在一起，同一家只留一个。
func discoveredStores(searches []store.DiscoverySearch) ([]services.ProspectCandidate, error) {
	var places, web []services.ProspectCandidate
	webSource := map[string]string{}
	for _, x := range searches {
		if x.Found == "" {
			continue
		}
		var found []services.ProspectCandidate
		if err := json.Unmarshal([]byte(x.Found), &found); err != nil {
			return nil, err
		}
		if x.Kind == "places" {
			places = append(places, found...)
			continue
		}
		for _, c := range found {
			if webSource[c.Domain] == "" {
				webSource[c.Domain] = c.DiscoverySource
				web = append(web, c)
			}
		}
	}
	merged := services.MergeProspectCandidates(places, web)
	for i := range merged {
		if merged[i].DiscoverySource == "both" {
			merged[i].DiscoverySource = "places+" + webSource[merged[i].Domain]
		}
	}
	return merged, nil
}

func storeKey(domain, name, address string) string {
	if d := services.StoreDomain(domain); d != "" {
		return d
	}
	return strings.ToLower(strings.TrimSpace(name) + "|" + strings.TrimSpace(address))
}

// saveDiscovered 把刚找到的店存成线索，已经是客户的、任务里已有的不存。返回最新的搜索记录。
func (h *Handler) saveDiscovered(job models.DiscoveryJob) ([]store.DiscoverySearch, error) {
	searches, err := h.store.ListDiscoverySearches(job.ID)
	if err != nil {
		return nil, err
	}
	fresh := false
	for _, x := range searches {
		fresh = fresh || x.Status == store.SearchDone
	}
	if !fresh {
		return searches, nil
	}
	merged, err := discoveredStores(searches)
	if err != nil {
		return nil, err
	}
	have, err := h.store.ListProspectLeads("", job.ID)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, l := range have {
		seen[storeKey(l.Domain, l.StoreName, l.Address)] = true
	}
	var leads []models.ProspectLead
	for _, c := range merged {
		if job.MaxResults > 0 && len(have)+len(leads) >= job.MaxResults {
			break
		}
		domain, key := services.StoreDomain(c.Domain), storeKey(c.Domain, c.StoreName, c.Address)
		if seen[key] {
			continue
		}
		seen[key] = true
		if domain != "" {
			if exists, err := h.store.AccountDomainExists(domain); err != nil {
				return nil, err
			} else if exists {
				continue
			}
		}
		leads = append(leads, models.ProspectLead{StoreName: c.StoreName, Website: c.Website, Domain: domain, Phone: c.Phone,
			Address: c.Address, State: c.State, Country: c.Country, DiscoverySource: c.DiscoverySource})
	}
	if err := h.store.SaveDiscoveredLeads(job.ID, leads); err != nil {
		return nil, err
	}
	return searches, nil
}

// scoreDiscovered 一家一家评分，和 AI 评级共用一个速度。返回为什么停下，空就是评完了或被取消。
// 限流、余额不足时，这家和剩下的都留着没评，不记成失败。
func (h *Handler) scoreDiscovered(ctx context.Context, job models.DiscoveryJob, opts services.CustomerResearchOptions, ds *services.DeepSeekClient) string {
	d := h.discovery
	var (
		current                   int64
		research                  *services.CustomerResearchInput
		aiBusy, searchBusy, inRow int
	)
	stop := func(why string, err error) string {
		h.store.AddSystemLog("error", "prospecting", fmt.Sprintf("任务 #%d 停下来了: %v", job.ID, err))
		return why
	}
	for ctx.Err() == nil {
		lead, ok, err := h.store.NextUnscoredLead(job.ID)
		if err != nil {
			return stop("读取线索失败", err)
		}
		if !ok {
			return ""
		}
		if ds.APIKey == "" {
			return "还没设置 AI 秘钥"
		}
		start, wait := h.pace.begin()
		if wait > 0 {
			d.sleep(ctx, wait)
			continue
		}
		if lead.ID != current {
			current, research, aiBusy, searchBusy = lead.ID, nil, 0, 0
		}
		why := func() string {
			defer h.pace.end(true)
			if research == nil {
				r, err := d.research(lead, opts)
				if err != nil {
					return stop("查店铺资料时出错", err)
				}
				for _, e := range r.SearchErrs {
					if ce := services.AsCallError(e); ce != nil && ce.Kind == services.CallBusy && ce.Limited && searchBusy < researchBusyTries {
						searchBusy++
						h.pace.slowDown(start, true, ce.RetryAfter)
						return ""
					}
				}
				research = &r
			}
			score, err := d.score(*research, ds)
			if ce := services.AsCallError(err); ce != nil && ce.Kind == services.CallStop {
				return stop(ce.Text(), err)
			} else if ce != nil {
				aiBusy++
				h.pace.slowDown(start, true, ce.RetryAfter)
				if aiBusy >= gradeBusyTries {
					return stop(ce.Text()+"，试了几次都没成", err)
				}
				return ""
			}
			if err != nil {
				inRow++
				h.store.AddSystemLog("error", "prospecting", fmt.Sprintf("评分失败 %s: %v", lead.StoreName, err))
				if err := h.store.FailProspectScore(lead.ID, "AI 没有给出能用的评分"); err != nil {
					return stop("保存评分失败", err)
				}
				if inRow >= discoveryBadInARow {
					return stop(fmt.Sprintf("连着 %d 家都没评出来，请到设置里点「测试 AI」看看", inRow), err)
				}
				return ""
			}
			inRow = 0
			h.pace.success(true)
			email := services.PickBestEmail(research.Extracted)
			status := "below_threshold"
			if services.MeetsProspectThreshold(score.FitScore, score.WorthScore, job.MinFitScore, job.MinWorthScore) {
				status = "pending_review"
			}
			raw, _ := json.Marshal(score)
			if err := h.store.SaveProspectScore(lead.ID, score.FitScore, score.WorthScore, float64(score.FitScore+score.WorthScore)/2,
				score.SummaryMarkdown, string(raw), email, status); err != nil {
				return stop("保存评分失败", err) // 不停下的话，会对着同一家反复花钱
			}
			return ""
		}()
		if why != "" {
			return why
		}
	}
	return ""
}
