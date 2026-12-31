package services

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"unicode"

	"clanreach/internal/models"
)

// 没评出来的原因，原样显示给用户看。
var (
	ErrGradeSiteDown = errors.New("官网打不开")
	ErrGradeNoInfo   = errors.New("没有官网，也没查到这家店的资料")
	ErrGradeAI       = errors.New("AI 暂时没有回应")
)

// GradeError 是没评出来的原因，连同哪个搜索服务没用上，原样显示给用户看。
type GradeError struct {
	Why   error
	Notes []string
}

func (e *GradeError) Error() string { return joinNotes(e.Why.Error(), e.Notes) }
func (e *GradeError) Unwrap() error { return e.Why }

func joinNotes(s string, notes []string) string {
	for _, n := range notes {
		if s != "" {
			s += "；"
		}
		s += n
	}
	return s
}

// GradeStore 按店评分：看官网、联网搜索和存下的调研报告，没有联系人也能评。
// 一点可靠的资料都没有时返回错误，不让 AI 凭店名猜。
// 搜索被限流时先不评，等会儿再来；last 为真（已经是最后一次）时，手上有资料就直接评。
func GradeStore(cust models.Customer, report string, opts CustomerResearchOptions, ds *DeepSeekClient, last bool) (models.ProspectScoreResult, error) {
	var empty models.ProspectScoreResult
	if strings.TrimSpace(cust.Website) == "" {
		// 没填官网时，公司邮箱的域名多半就是官网。
		if d := EmailDomain(cust.Email); d != "" && !IsFreeEmailDomain(d) {
			cust.Website = StoreDomain(d)
		}
	}
	research, err := GatherCustomerResearch(cust, opts)
	if err != nil {
		return empty, err
	}
	research.SavedReport = strings.TrimSpace(report)
	evidence := hasGradeEvidence(research)
	for _, e := range research.SearchErrs {
		ce := AsCallError(e)
		if ce == nil {
			continue
		}
		if ce.Kind == CallBusy && ((ce.Limited && !last) || !evidence) {
			return empty, ce
		}
	}
	if !evidence {
		switch ce := AsCallError(research.SiteErr); {
		case ce != nil:
			return empty, &CallError{Kind: ce.Kind, Limited: ce.Limited, RetryAfter: ce.RetryAfter, Err: errors.Join(ErrGradeSiteDown, ce.Err)}
		case errors.Is(research.SiteErr, errPrivateHost):
			return empty, &GradeError{Why: ErrGradeSiteDown, Notes: append([]string{errPrivateHost.Err}, research.SearchNotes...)}
		case cust.Website != "":
			return empty, &GradeError{Why: ErrGradeSiteDown, Notes: research.SearchNotes}
		}
		return empty, &GradeError{Why: ErrGradeNoInfo, Notes: research.SearchNotes}
	}
	payload, err := json.Marshal(research)
	if err != nil {
		return empty, err
	}
	score, err := ds.ScoreProspectFit(string(payload))
	if err != nil {
		return empty, errors.Join(ErrGradeAI, err)
	}
	score.SearchNote = joinNotes("", research.SearchNotes)
	return score, nil
}

// hasGradeEvidence 看手上有没有确实是这家店的资料。搜索结果要提到店名或域名才算。
func hasGradeEvidence(r CustomerResearchInput) bool {
	if strings.TrimSpace(r.WebsiteText) != "" || r.SavedReport != "" || len(r.PlacesResults) > 0 ||
		(r.StoreLeads != nil && r.StoreLeads.Found) {
		return true
	}
	name := plainWords(trimLegalSuffix(r.Customer.StoreName))
	domain := domainFromWebsite(r.Customer.Website)
	for _, s := range r.SearchResults {
		text := strings.ToLower(s.Title + " " + s.Link + " " + s.Snippet)
		if (name != "" && strings.Contains(" "+plainWords(text)+" ", " "+name+" ")) || (domain != "" && strings.Contains(text, domain)) {
			return true
		}
	}
	return false
}

var legalSuffixRe = regexp.MustCompile(`(?i)[\s,]+(inc|llc|ltd|corp|the)\.?\s*$`)

// trimLegalSuffix 去掉店名后面的 INC.、LLC 这些，网上一般不这么写；只剩一个词时不去，免得太泛。
func trimLegalSuffix(name string) string {
	name = strings.TrimSpace(name)
	short := strings.TrimSpace(legalSuffixRe.ReplaceAllString(name, ""))
	if len(strings.Fields(short)) < 2 {
		return name
	}
	return short
}

// plainWords 只留字母和数字，词之间一个空格，好比较店名。
func plainWords(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }), " ")
}
