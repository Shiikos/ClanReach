package services

import (
	"strings"

	"clanreach/internal/models"
)

// ProspectDiscoveryMode marks research for new prospect discovery.
const ProspectDiscoveryMode = "prospect_discovery"

var noiseDomains = map[string]struct{}{
	"pinterest.com": {}, "instagram.com": {}, "facebook.com": {}, "linkedin.com": {},
	"yelp.com": {}, "tripadvisor.com": {}, "google.com": {}, "youtube.com": {},
	"twitter.com": {}, "x.com": {}, "wikipedia.org": {}, "amazon.com": {},
}

// ProspectCandidate is a discovered store before DB persistence.
type ProspectCandidate struct {
	StoreName       string
	Website         string
	Domain          string
	Phone           string
	Address         string
	State           string
	Country         string
	DiscoverySource string
}

// BuildProspectSearchQueries builds web search queries for a region.
func BuildProspectSearchQueries(country, region string) []string {
	country = strings.TrimSpace(country)
	region = strings.TrimSpace(region)
	loc := strings.TrimSpace(region + " " + country)
	if loc == "" {
		return nil
	}
	in := CurrentIndustry()
	return []string{
		`"` + loc + `" ` + in.Shop + ` wholesale contact`,
		`"` + loc + `" independent ` + in.Shop + ` email`,
		in.Shop + ` ` + loc + ` contact`,
	}
}

func IsNoiseDomain(domain string) bool {
	domain = strings.ToLower(strings.TrimSpace(domain))
	if domain == "" {
		return true
	}
	if _, ok := noiseDomains[domain]; ok {
		return true
	}
	for noise := range noiseDomains {
		if strings.HasSuffix(domain, "."+noise) {
			return true
		}
	}
	return false
}

// CandidateFromPlace converts a Places result to a prospect candidate.
func CandidateFromPlace(p PlaceResult, country, region string) ProspectCandidate {
	return ProspectCandidate{
		StoreName:       p.Name,
		Website:         p.Website,
		Domain:          NormalizeDomain(p.Website),
		Phone:           p.Phone,
		Address:         p.Address,
		State:           region,
		Country:         country,
		DiscoverySource: "places",
	}
}

// CandidateFromSearchResult extracts a candidate from a search hit. source 是真正用的搜索服务。
func CandidateFromSearchResult(r SearchResult, country, region, source string) ProspectCandidate {
	domain := NormalizeDomain(r.Link)
	title := strings.TrimSpace(r.Title)
	if title == "" {
		title = domain
	}
	website := r.Link
	if domain != "" && !strings.HasPrefix(strings.ToLower(website), "http") {
		website = "https://" + domain
	}
	return ProspectCandidate{
		StoreName:       title,
		Website:         website,
		Domain:          domain,
		Country:         country,
		State:           region,
		DiscoverySource: source,
	}
}

// MergeProspectCandidates merges serper into places list, places win on domain conflict.
func MergeProspectCandidates(places, serper []ProspectCandidate) []ProspectCandidate {
	byDomain := map[string]ProspectCandidate{}
	var order []string

	add := func(c ProspectCandidate) {
		if IsNoiseDomain(c.Domain) && c.StoreName == "" {
			return
		}
		key := StoreDomain(c.Domain) // 网址是 Facebook 主页的几家店不能当成一家
		if key == "" {
			key = strings.ToLower(strings.TrimSpace(c.Website))
		}
		if key == "" {
			key = strings.ToLower(strings.TrimSpace(c.StoreName))
		}
		if key == "" {
			return
		}
		if existing, ok := byDomain[key]; ok {
			if c.Website == "" {
				c.Website = existing.Website
			}
			if c.Phone == "" {
				c.Phone = existing.Phone
			}
			if c.Address == "" {
				c.Address = existing.Address
			}
			if existing.DiscoverySource != "" && c.DiscoverySource != "" && existing.DiscoverySource != c.DiscoverySource {
				c.DiscoverySource = "both"
			}
		}
		if _, ok := byDomain[key]; !ok {
			order = append(order, key)
		}
		byDomain[key] = c
	}

	for _, c := range places {
		add(c)
	}
	for _, c := range serper {
		if StoreDomain(c.Domain) != "" {
			if existing, ok := byDomain[c.Domain]; ok {
				c.StoreName = existing.StoreName
				if c.Phone == "" {
					c.Phone = existing.Phone
				}
				if c.Address == "" {
					c.Address = existing.Address
				}
				c.DiscoverySource = "both"
			}
		}
		add(c)
	}

	var out []ProspectCandidate
	for _, k := range order {
		out = append(out, byDomain[k])
	}
	return out
}

// SearchRegion 用 Google 地图找一个地区的店，顺便记下它好不好用；刚坏过的直接返回上次的原因。
func (o CustomerResearchOptions) SearchRegion(country, region string, maxResults int) ([]PlaceResult, error) {
	if err := o.Health.skip(svcPlaces); err != nil {
		return nil, err
	}
	places, err := (&GooglePlacesClient{APIKey: o.GooglePlacesAPIKey}).SearchStoresInRegion(country, region, maxResults)
	o.Health.Report(svcPlaces, err)
	return places, err
}

// PlacesFailureText 用一句话说清楚 Google 地图为什么没查成。
func PlacesFailureText(err error) string { return failureText(svcPlaces, err) }

// SearchServiceLabel 是搜索服务在页面上的名字，不认识的原样返回。
func SearchServiceLabel(provider string) string {
	if name := searchServiceName(provider); name != "" {
		return name
	}
	return provider
}

// GatherProspectResearch enriches a prospect candidate for AI scoring.
func GatherProspectResearch(lead models.ProspectLead, opts CustomerResearchOptions) (CustomerResearchInput, error) {
	cust := lead.ToCustomer()
	out, err := GatherCustomerResearch(cust, opts)
	if err != nil {
		return out, err
	}
	out.Mode = ProspectDiscoveryMode
	return out, nil
}

// PickBestEmail returns the first usable email from research.
func PickBestEmail(extracted ExtractedContacts) string {
	for _, e := range extracted.Emails {
		e = strings.TrimSpace(strings.ToLower(e))
		if IsPlausibleEmail(e) && !IsFreeEmailDomain(EmailDomain(e)) {
			return e
		}
	}
	for _, e := range extracted.Emails {
		e = strings.TrimSpace(strings.ToLower(e))
		if IsPlausibleEmail(e) {
			return e
		}
	}
	return ""
}

// MeetsProspectThreshold returns true when scores pass configured minimums.
func MeetsProspectThreshold(fit, worth, minFit, minWorth int) bool {
	if minFit <= 0 {
		minFit = 7
	}
	if minWorth <= 0 {
		minWorth = 7
	}
	return fit >= minFit && worth >= minWorth
}
