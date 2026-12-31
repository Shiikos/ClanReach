package services

import (
	"regexp"
	"strings"

	"clanreach/internal/models"
)

var usZipInAddress = regexp.MustCompile(`\b(\d{5}(?:-\d{4})?)\b`)
var usStateBeforeZip = regexp.MustCompile(`,\s*([A-Z]{2})\s+\d{5}`)

// CustomerEnrichmentPatch holds candidate values from online research (not yet merged with DB).
type CustomerEnrichmentPatch struct {
	StoreName    string
	Website      string
	Phone        string
	Address      string
	State        string
	ZipCode      string
	Country      string
	ContactPhone string
	ManagerName  string
}

// AppliedFields returns non-empty patch field names (for logging/API).
func (p CustomerEnrichmentPatch) AppliedFields() []string {
	var out []string
	if p.StoreName != "" {
		out = append(out, "store_name")
	}
	if p.Website != "" {
		out = append(out, "website")
	}
	if p.Phone != "" {
		out = append(out, "phone")
	}
	if p.Address != "" {
		out = append(out, "address")
	}
	if p.State != "" {
		out = append(out, "state")
	}
	if p.ZipCode != "" {
		out = append(out, "zip_code")
	}
	if p.Country != "" {
		out = append(out, "country")
	}
	if p.ContactPhone != "" {
		out = append(out, "contact_phone")
	}
	return out
}

// BuildEnrichmentPatch derives fill candidates from gathered research.
func BuildEnrichmentPatch(cust models.Customer, research CustomerResearchInput) CustomerEnrichmentPatch {
	var patch CustomerEnrichmentPatch

	if len(research.PlacesResults) > 0 {
		place := research.PlacesResults[0]
		if patch.Website == "" {
			patch.Website = strings.TrimSpace(place.Website)
		}
		if patch.Phone == "" {
			patch.Phone = NormalizePhoneForMatch(place.Phone)
		}
		if patch.StoreName == "" {
			patch.StoreName = strings.TrimSpace(place.Name)
		}
		if patch.Address == "" && place.Address != "" {
			patch.Address = strings.TrimSpace(place.Address)
			state, zip, country := parseAddressHints(place.Address)
			if patch.State == "" {
				patch.State = state
			}
			if patch.ZipCode == "" {
				patch.ZipCode = zip
			}
			if patch.Country == "" {
				patch.Country = country
			}
		}
	}

	if research.StoreLeads != nil && research.StoreLeads.Found {
		sl := research.StoreLeads
		if patch.Website == "" && sl.Domain != "" {
			patch.Website = "https://" + strings.TrimPrefix(strings.ToLower(sl.Domain), "www.")
		}
		if patch.StoreName == "" {
			if sl.Title != "" {
				patch.StoreName = sl.Title
			} else if sl.MerchantName != "" {
				patch.StoreName = sl.MerchantName
			}
		}
		if patch.Country == "" && sl.CountryCode != "" {
			patch.Country = sl.CountryCode
		}
		if patch.Phone == "" {
			patch.Phone = pickStoreLeadsPhone(sl.Contacts)
		}
	}

	if patch.Phone == "" {
		patch.Phone = pickExtractedPhone(research.Extracted.Phones)
	}

	if patch.ContactPhone == "" {
		patch.ContactPhone = patch.Phone
	}

	return patch
}

func pickStoreLeadsPhone(contacts []StoreLeadsContact) string {
	for _, c := range contacts {
		if strings.EqualFold(strings.TrimSpace(c.Type), "phone") {
			p := NormalizePhoneForMatch(c.Value)
			if p != "" {
				return p
			}
		}
	}
	for _, c := range contacts {
		p := NormalizePhoneForMatch(c.Value)
		if p != "" && !strings.Contains(p, "@") {
			return p
		}
	}
	return ""
}

func pickExtractedPhone(phones []string) string {
	for _, p := range phones {
		p = NormalizePhoneForMatch(p)
		if p != "" {
			return p
		}
	}
	return ""
}

func parseAddressHints(addr string) (state, zip, country string) {
	if m := usZipInAddress.FindStringSubmatch(addr); len(m) > 1 {
		zip = m[1]
	}
	if m := usStateBeforeZip.FindStringSubmatch(addr); len(m) > 1 {
		state = m[1]
	}
	lower := strings.ToLower(addr)
	if strings.Contains(lower, "united states") || strings.Contains(addr, "USA") {
		country = "USA"
	}
	return state, zip, country
}

// MergeEnrichmentIfEmpty returns account/contact patches and applied field names (fill-if-empty only).
func MergeEnrichmentIfEmpty(cust models.Customer, contact models.Contact, account models.Account, patch CustomerEnrichmentPatch) (models.Account, models.Contact, []string) {
	var applied []string
	acc := models.Account{}
	ct := models.Contact{Email: contact.Email}

	if isEmptyStoreName(account.DisplayName) && patch.StoreName != "" {
		acc.DisplayName = patch.StoreName
		applied = append(applied, "store_name")
	}
	if strings.TrimSpace(account.Website) == "" && patch.Website != "" {
		acc.Website = patch.Website
		applied = append(applied, "website")
	}
	if strings.TrimSpace(account.Phone) == "" && patch.Phone != "" {
		acc.Phone = patch.Phone
		applied = append(applied, "phone")
	}
	if strings.TrimSpace(account.Address) == "" && patch.Address != "" {
		acc.Address = patch.Address
		applied = append(applied, "address")
	}
	if strings.TrimSpace(account.State) == "" && patch.State != "" {
		acc.State = patch.State
		applied = append(applied, "state")
	}
	if strings.TrimSpace(account.ZipCode) == "" && patch.ZipCode != "" {
		acc.ZipCode = patch.ZipCode
		applied = append(applied, "zip_code")
	}
	if strings.TrimSpace(account.Country) == "" && patch.Country != "" {
		acc.Country = patch.Country
		applied = append(applied, "country")
	}
	if strings.TrimSpace(contact.Phone) == "" && patch.ContactPhone != "" {
		ct.Phone = patch.ContactPhone
		applied = append(applied, "contact_phone")
	}

	_ = cust
	return acc, ct, applied
}

func isEmptyStoreName(name string) bool {
	n := strings.TrimSpace(name)
	return n == "" || n == "未命名店铺"
}
