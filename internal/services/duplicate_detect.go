package services

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
)

// ContactBrief is a lightweight contact row for duplicate scanning.
type ContactBrief struct {
	ID          int64  `json:"id"`
	Email       string `json:"email"`
	ManagerName string `json:"manager_name"`
	Phone       string `json:"phone"`
}

// DuplicateScanRow is an account plus its contacts for duplicate detection.
type DuplicateScanRow struct {
	AccountID   int64          `json:"id"`
	DisplayName string         `json:"display_name"`
	Website     string         `json:"website"`
	Domain      string         `json:"domain"`
	Phone       string         `json:"phone"`
	Address     string         `json:"address"`
	State       string         `json:"state"`
	ZipCode     string         `json:"zip_code"`
	Country     string         `json:"country"`
	Contacts    []ContactBrief `json:"contacts"`
}

// DuplicateGroup is a connected component of similar accounts.
type DuplicateGroup struct {
	GroupID  string             `json:"group_id"`
	Reasons  []string           `json:"reasons"`
	Accounts []DuplicateScanRow `json:"accounts"`
}

// NormalizeAddressForMatch lowercases and strips punctuation for address comparison.
func NormalizeAddressForMatch(address string) string {
	address = strings.ToLower(strings.TrimSpace(address))
	if address == "" {
		return ""
	}
	var b strings.Builder
	lastSpace := false
	for _, r := range address {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastSpace = false
			continue
		}
		if unicode.IsSpace(r) {
			if !lastSpace && b.Len() > 0 {
				b.WriteByte(' ')
				lastSpace = true
			}
		}
	}
	return strings.TrimSpace(b.String())
}

func normalizeManagerName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

type duplicateUnionFind struct {
	parent map[int64]int64
}

func newDuplicateUnionFind(ids []int64) *duplicateUnionFind {
	parent := make(map[int64]int64, len(ids))
	for _, id := range ids {
		parent[id] = id
	}
	return &duplicateUnionFind{parent: parent}
}

func (uf *duplicateUnionFind) find(x int64) int64 {
	for uf.parent[x] != x {
		uf.parent[x] = uf.parent[uf.parent[x]]
		x = uf.parent[x]
	}
	return x
}

func (uf *duplicateUnionFind) union(a, b int64) {
	ra, rb := uf.find(a), uf.find(b)
	if ra == rb {
		return
	}
	if ra < rb {
		uf.parent[rb] = ra
	} else {
		uf.parent[ra] = rb
	}
}

type pairKey struct {
	a, b int64
}

func makePairKey(x, y int64) pairKey {
	if x > y {
		x, y = y, x
	}
	return pairKey{a: x, b: y}
}

// FindDuplicateGroups clusters accounts by shared email, domain, manager name, or address.
func FindDuplicateGroups(rows []DuplicateScanRow) []DuplicateGroup {
	if len(rows) < 2 {
		return nil
	}

	ids := make([]int64, len(rows))
	byID := make(map[int64]DuplicateScanRow, len(rows))
	for i, row := range rows {
		ids[i] = row.AccountID
		byID[row.AccountID] = row
	}

	uf := newDuplicateUnionFind(ids)
	pairReasons := make(map[pairKey]map[string]struct{})

	addReason := func(a, b int64, reason string) {
		if a == b {
			return
		}
		uf.union(a, b)
		key := makePairKey(a, b)
		if pairReasons[key] == nil {
			pairReasons[key] = make(map[string]struct{})
		}
		pairReasons[key][reason] = struct{}{}
	}

	connectBucket := func(bucket map[string][]int64, reason string) {
		for _, accountIDs := range bucket {
			unique := dedupeInt64(accountIDs)
			if len(unique) < 2 {
				continue
			}
			for i := 0; i < len(unique); i++ {
				for j := i + 1; j < len(unique); j++ {
					addReason(unique[i], unique[j], reason)
				}
			}
		}
	}

	emailBucket := make(map[string][]int64)
	nameBucket := make(map[string][]int64)
	addressBucket := make(map[string][]int64)
	domainBucket := make(map[string][]int64)

	for _, row := range rows {
		for _, c := range row.Contacts {
			if email := SanitizeEmail(c.Email); email != "" {
				emailBucket[email] = append(emailBucket[email], row.AccountID)
			}
			if name := normalizeManagerName(c.ManagerName); name != "" {
				nameBucket[name] = append(nameBucket[name], row.AccountID)
			}
			if dom := EmailDomain(c.Email); dom != "" && !IsFreeEmailDomain(dom) {
				domainBucket[dom] = append(domainBucket[dom], row.AccountID)
			}
		}
		if dom := StoreDomain(row.Domain); dom != "" {
			domainBucket[dom] = append(domainBucket[dom], row.AccountID)
		} else if dom := StoreDomain(row.Website); dom != "" {
			domainBucket[dom] = append(domainBucket[dom], row.AccountID)
		}
		if addr := NormalizeAddressForMatch(row.Address); addr != "" {
			addressBucket[addr] = append(addressBucket[addr], row.AccountID)
		}
	}

	connectBucket(emailBucket, "email")
	connectBucket(domainBucket, "domain")
	connectBucket(nameBucket, "name")
	connectBucket(addressBucket, "address")

	groupMembers := make(map[int64][]int64)
	for _, id := range ids {
		root := uf.find(id)
		groupMembers[root] = append(groupMembers[root], id)
	}

	var groups []DuplicateGroup
	for root, members := range groupMembers {
		if len(members) < 2 {
			continue
		}
		sort.Slice(members, func(i, j int) bool { return members[i] < members[j] })

		reasonSet := make(map[string]struct{})
		for i := 0; i < len(members); i++ {
			for j := i + 1; j < len(members); j++ {
				key := makePairKey(members[i], members[j])
				for reason := range pairReasons[key] {
					reasonSet[reason] = struct{}{}
				}
			}
		}
		reasons := sortedReasons(reasonSet)
		accounts := make([]DuplicateScanRow, 0, len(members))
		for _, id := range members {
			accounts = append(accounts, byID[id])
		}
		groups = append(groups, DuplicateGroup{
			GroupID:  fmt.Sprintf("g%d", root),
			Reasons:  reasons,
			Accounts: accounts,
		})
	}

	sort.Slice(groups, func(i, j int) bool {
		return groups[i].GroupID < groups[j].GroupID
	})
	return groups
}

func dedupeInt64(in []int64) []int64 {
	seen := make(map[int64]struct{}, len(in))
	var out []int64
	for _, v := range in {
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

func sortedReasons(set map[string]struct{}) []string {
	order := []string{"email", "domain", "name", "address"}
	var out []string
	for _, r := range order {
		if _, ok := set[r]; ok {
			out = append(out, r)
		}
	}
	return out
}

// GroupContainsAccounts returns true when every account ID is in the same duplicate group.
func GroupContainsAccounts(groups []DuplicateGroup, accountIDs []int64) bool {
	if len(accountIDs) < 2 {
		return false
	}
	want := make(map[int64]struct{}, len(accountIDs))
	for _, id := range accountIDs {
		want[id] = struct{}{}
	}
	for _, g := range groups {
		inGroup := make(map[int64]struct{})
		for _, a := range g.Accounts {
			inGroup[a.AccountID] = struct{}{}
		}
		allFound := true
		for id := range want {
			if _, ok := inGroup[id]; !ok {
				allFound = false
				break
			}
		}
		if allFound {
			return true
		}
	}
	return false
}
