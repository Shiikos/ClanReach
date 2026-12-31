package services

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"time"
)

// 域名能不能收信：查 MX，没有 MX 再查 A / AAAA（按邮件标准，没有 MX 时会投到 A 记录）。
// 只有 DNS 明确说「没有这个域名 / 没有记录」才算收不了；超时、网络出错都当能收，宁可多发也不误删。

type mxEntry struct {
	ok bool
	at time.Time
}

var (
	mxCacheMu sync.Mutex
	mxCache   = map[string]mxEntry{}
	// LookupMXFunc / LookupHostFunc 方便测试替换。
	LookupMXFunc   = net.DefaultResolver.LookupMX
	LookupHostFunc = net.DefaultResolver.LookupHost
)

const mxCacheTTL = 12 * time.Hour

// 常见邮箱服务商不用查。
var knownMailDomains = map[string]bool{
	"gmail.com": true, "googlemail.com": true, "outlook.com": true, "hotmail.com": true, "live.com": true,
	"yahoo.com": true, "icloud.com": true, "me.com": true, "aol.com": true, "msn.com": true,
	"qq.com": true, "163.com": true, "126.com": true, "proton.me": true, "protonmail.com": true,
	"gmx.de": true, "gmx.net": true, "web.de": true, "t-online.de": true, "libero.it": true, "orange.fr": true,
}

func isNotFound(err error) bool {
	var de *net.DNSError
	if errors.As(err, &de) {
		return de.IsNotFound
	}
	return false
}

// domainCanReceive 返回 false 只在 DNS 明确说没有。
func domainCanReceive(ctx context.Context, domain string) bool {
	c, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	mx, err := LookupMXFunc(c, domain)
	if err == nil {
		for _, m := range mx {
			// RFC 7505：MX 是 "." 表示这个域名不收信。
			if strings.TrimSuffix(m.Host, ".") != "" {
				return true
			}
		}
		if len(mx) > 0 {
			return false
		}
	} else if !isNotFound(err) {
		return true
	}
	c2, cancel2 := context.WithTimeout(ctx, 4*time.Second)
	defer cancel2()
	hosts, err := LookupHostFunc(c2, domain)
	if err != nil {
		return !isNotFound(err)
	}
	return len(hosts) > 0
}

// UndeliverableDomains 查一批邮箱的域名，返回确定收不了信的域名。整批最多查 budget 这么久，
// 来不及查的当能收。
func UndeliverableDomains(emails []string, budget time.Duration) map[string]bool {
	seen := map[string]bool{}
	var todo []string
	bad := map[string]bool{}
	now := time.Now()
	mxCacheMu.Lock()
	for _, e := range emails {
		at := strings.LastIndex(e, "@")
		if at < 0 {
			continue
		}
		d := strings.ToLower(strings.TrimSpace(e[at+1:]))
		if d == "" || seen[d] || knownMailDomains[d] {
			continue
		}
		seen[d] = true
		if ent, ok := mxCache[d]; ok && now.Sub(ent.at) < mxCacheTTL {
			if !ent.ok {
				bad[d] = true
			}
			continue
		}
		todo = append(todo, d)
	}
	mxCacheMu.Unlock()
	if len(todo) == 0 {
		return bad
	}
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	jobs := make(chan string)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for d := range jobs {
				ok := domainCanReceive(ctx, d)
				if ctx.Err() != nil {
					continue // 超时了，结果不可信，不记
				}
				mu.Lock()
				if !ok {
					bad[d] = true
				}
				mu.Unlock()
				mxCacheMu.Lock()
				mxCache[d] = mxEntry{ok: ok, at: time.Now()}
				mxCacheMu.Unlock()
			}
		}()
	}
feed:
	for _, d := range todo {
		select {
		case jobs <- d:
		case <-ctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()
	return bad
}
