package services

import (
	"errors"
	"strings"
	"sync"
	"time"

	"clanreach/internal/models"
)

// CustomerResearchMode documents scope: enrich existing customers only (no prospecting list export).
const CustomerResearchMode = "enrich_existing_customer"

var brandTextCache struct {
	sync.Mutex
	text      string
	url       string
	fetchedAt time.Time
}

// CustomerResearchOptions configures optional data sources for AI customer analysis.
type CustomerResearchOptions struct {
	// Health 记着哪个搜索服务坏了，可以为空。
	Health *ServiceHealth
	// Memo 记着刚搜到的结果，可以为空；只有补全店铺资料时用。
	Memo               *SearchMemo
	SearchProvider     string
	SerperAPIKey       string
	TavilyAPIKey       string
	DeepSeekSearchKey  string
	ExaAPIKey          string
	StoreLeadsAPIKey   string
	HunterAPIKey       string
	GooglePlacesAPIKey string
	BrandURL           string
	BrandProfile       string
	ProductContext     string
}

// CustomerResearchInput is passed to AI analysis.
type CustomerResearchInput struct {
	Mode           string             `json:"mode"`
	Customer       models.Customer    `json:"customer"`
	DBContacts     map[string]string  `json:"db_contacts"`
	ScrapedURLs    []string           `json:"scraped_urls"`
	WebsiteText    string             `json:"website_text,omitempty"`
	Extracted      ExtractedContacts  `json:"extracted_contacts"`
	SearchResults  []SearchResult     `json:"search_results,omitempty"`
	SearchUsed     bool               `json:"search_used"`
	SearchProvider string             `json:"search_provider,omitempty"`
	StoreLeads     *StoreLeadsProfile `json:"store_leads,omitempty"`
	StoreLeadsUsed bool               `json:"store_leads_used"`
	HunterUsed     bool               `json:"hunter_used"`
	PlacesResults  []PlaceResult      `json:"places_results,omitempty"`
	PlacesUsed     bool               `json:"places_used"`
	BrandURL       string             `json:"brand_url"`
	BrandText      string             `json:"brand_text"`
	BrandProfile   string             `json:"brand_profile"`
	ProductContext string             `json:"product_context"`
	// SavedReport 是之前存下的调研报告，只有按店评级时带上。
	SavedReport string `json:"saved_report,omitempty"`
	// SiteErr、SearchErrs 是官网没打开、搜索没成功的原因，不发给 AI。
	SiteErr    error   `json:"-"`
	SearchErrs []error `json:"-"`
	// SearchNotes 是哪几个搜索服务没用上、为什么，给用户看。
	SearchNotes []string `json:"-"`
}

// GatherCustomerResearch collects online data for AI customer analysis (enrich mode only).
// SearchWeb 搜一次，顺便记下这家服务好不好用；刚坏过的直接返回上次的原因。
func (o CustomerResearchOptions) SearchWeb(p WebSearchProvider, query string, num int) ([]SearchResult, error) {
	service := searchServiceName(p.Name())
	if err := o.Health.skip(service); err != nil {
		return nil, err
	}
	results, err := p.Search(query, num)
	o.Health.Report(service, err)
	return results, err
}

// SearchFailureText 用一句话说清楚哪家搜索、什么原因。
func SearchFailureText(p WebSearchProvider, err error) string {
	return failureText(searchServiceName(p.Name()), err)
}

func failureText(service string, err error) string {
	if ce := AsCallError(err); ce != nil {
		return ce.Text()
	}
	return service + "这次没查成"
}

func (r *CustomerResearchInput) searchFailed(service string, err error) {
	r.SearchErrs = append(r.SearchErrs, err)
	note := failureText(service, err)
	for _, n := range r.SearchNotes {
		if n == note {
			return
		}
	}
	r.SearchNotes = append(r.SearchNotes, note)
}

func GatherCustomerResearch(cust models.Customer, opts CustomerResearchOptions) (CustomerResearchInput, error) {
	out := CustomerResearchInput{
		Mode:           CustomerResearchMode,
		Customer:       cust,
		DBContacts:     map[string]string{"email": cust.Email, "phone": cust.Phone},
		BrandURL:       opts.BrandURL,
		BrandProfile:   opts.BrandProfile,
		ProductContext: opts.ProductContext,
	}

	brandText, _ := getCachedBrandText(opts.BrandURL)
	out.BrandText = brandText

	if cust.Website != "" {
		text, contacts, urls, err := ScrapeWebsiteMultiPaths(cust.Website)
		if err == nil {
			out.WebsiteText = text
			out.Extracted = contacts
			out.ScrapedURLs = urls
		} else {
			out.SiteErr = err
			// 自己打不开时，让 DeepSeek 抓一次首页（每家最多一次）；指向内网的不抓。
			if fetch := opts.PageFetcher(); fetch != nil && !errors.Is(err, errPrivateHost) {
				if title, page, err := fetch(cust.Website); err == nil {
					out.SiteErr = nil
					out.WebsiteText = clipRunes(title+"\n"+page, 12000)
					out.Extracted = ExtractContactsFromHTML(page)
					out.ScrapedURLs = []string{cust.Website}
				}
			}
		}
	}

	domain := domainFromWebsite(cust.Website)
	if domain == "" && cust.Email != "" {
		domain = EmailDomain(cust.Email)
		if IsFreeEmailDomain(domain) {
			domain = ""
		}
	}

	if opts.HunterAPIKey != "" && domain != "" && !HasBusinessEmail(out.Extracted.Emails) {
		hunter := &HunterClient{APIKey: opts.HunterAPIKey}
		if emails, err := hunter.DomainSearch(domain, 5); err == nil && len(emails) > 0 {
			out.Extracted.Emails = MergeEmails(out.Extracted.Emails, emails)
			out.HunterUsed = true
		}
	}

	if opts.StoreLeadsAPIKey != "" && domain != "" {
		sl := &StoreLeadsClient{APIKey: opts.StoreLeadsAPIKey}
		profile, err := sl.LookupDomain(domain)
		if err == nil {
			out.StoreLeadsUsed = true
			if profile.Found || profile.Error != "" {
				out.StoreLeads = &profile
			}
		}
	}

	if opts.GooglePlacesAPIKey != "" && customerHasLocationHints(cust) {
		gp := &GooglePlacesClient{APIKey: opts.GooglePlacesAPIKey}
		var places []PlaceResult
		err := opts.Health.skip(svcPlaces)
		if err == nil {
			places, err = gp.SearchStore(cust, 3)
			opts.Health.Report(svcPlaces, err)
		}
		if err == nil && len(places) > 0 {
			out.PlacesUsed = true
			out.PlacesResults = places
		} else if err != nil {
			out.searchFailed(svcPlaces, err)
		}
	}

	searcher := NewWebSearchProvider(opts)
	if name := searchServiceName(opts.SearchProvider); searcher == nil && name != "" && opts.SearchProvider != "serper" {
		out.SearchNotes = append(out.SearchNotes, name+"还没填秘钥，到设置页填上")
	}
	if searcher != nil {
		out.SearchProvider = searcher.Name()
		queries := buildSearchQueries(cust)
		seen := map[string]bool{}
		for _, q := range queries {
			service := searchServiceName(searcher.Name())
			results, err := opts.SearchWeb(searcher, q, 3)
			if err != nil {
				out.searchFailed(service, err)
				if ce := AsCallError(err); ce != nil && ce.Kind != CallLater {
					break // 太忙或额度用完，接着搜也一样
				}
				continue
			}
			out.SearchUsed = true
			for _, r := range results {
				key := r.Link + r.Title
				if seen[key] {
					continue
				}
				seen[key] = true
				out.SearchResults = append(out.SearchResults, r)
				if len(out.SearchResults) >= 8 {
					break
				}
			}
			if len(out.SearchResults) >= 8 {
				break
			}
		}
	}

	return out, nil
}

func buildSearchQueries(cust models.Customer) []string {
	in := CurrentIndustry()
	var qs []string
	name := trimLegalSuffix(cust.StoreName)
	domain := domainFromWebsite(cust.Website)

	if name != "" {
		qs = append(qs, `"`+name+`" `+in.Shop+` contact email`)
		qs = append(qs, `"`+name+`" wholesale `+in.Goods)
	}
	if domain != "" {
		qs = append(qs, "site:"+domain+" contact email phone")
	}
	if name == "" && domain != "" {
		qs = append(qs, domain+" "+in.Shop+" contact")
	}
	return qs
}

func domainFromWebsite(website string) string {
	return StoreDomain(website)
}

func getCachedBrandText(brandURL string) (string, error) {
	if strings.TrimSpace(brandURL) == "" {
		return "", nil // 没填品牌官网
	}
	brandTextCache.Lock()
	defer brandTextCache.Unlock()

	if brandTextCache.text != "" && brandTextCache.url == brandURL && time.Since(brandTextCache.fetchedAt) < 24*time.Hour {
		return brandTextCache.text, nil
	}

	text, err := ScrapeWebsiteText(brandURL)
	if err != nil {
		return "", err
	}
	brandTextCache.text = text
	brandTextCache.url = brandURL
	brandTextCache.fetchedAt = time.Now()
	return text, nil
}

func clipRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
