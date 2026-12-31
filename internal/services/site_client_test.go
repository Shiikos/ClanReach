package services

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clanreach/internal/models"
)

// allowLocalSites 让测试能抓本机的假网站。
func allowLocalSites(t *testing.T) {
	t.Helper()
	old := siteClient
	siteClient = &http.Client{}
	t.Cleanup(func() { siteClient = old })
}

// insideServer 假装是内网里的设备，记下被访问了几次。
func insideServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`<html><title>secret</title></html>`))
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

// 每个抓网站的入口都不能打开本机和内网，不管网址写的是 IP 还是域名。
func TestSiteFetchersRefuseInside(t *testing.T) {
	srv, hits := insideServer(t)
	byName := strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)
	for name, open := range map[string]func(u string) error{
		"ScrapeWebsiteText":       func(u string) error { _, err := ScrapeWebsiteText(u); return err },
		"ScrapeWebsiteMultiPaths": func(u string) error { _, _, _, err := ScrapeWebsiteMultiPaths(u); return err },
		"GatherCustomerResearch": func(u string) error {
			r, _ := GatherCustomerResearch(models.Customer{Website: u}, CustomerResearchOptions{BrandURL: u})
			return r.SiteErr
		},
		"ProbeShopifyCatalog": func(u string) error { ProbeShopifyCatalog(u); return errPrivateHost },
		"FindStoreInfo": func(u string) error {
			if info := FindStoreInfo("", u); info.Note != errPrivateHost.Err || info.TryLater != nil {
				t.Errorf("提示不对：%+v", info)
			}
			return errPrivateHost
		},
	} {
		for _, u := range []string{srv.URL, byName} {
			hits.Store(0)
			err := open(u)
			if n := hits.Load(); n != 0 {
				t.Errorf("%s 打开了 %s，共 %d 次", name, u, n)
			}
			if !errors.Is(err, error(errPrivateHost)) || AsCallError(err) != nil {
				t.Errorf("%s %s 应该直接拒绝，也不重试：%v", name, u, err)
			} else if strings.Contains(err.Error(), "127.0.0.1") || strings.Contains(err.Error(), "::1") {
				t.Errorf("%s 的提示露出了内网地址：%v", name, err)
			}
		}
	}
}

func TestSpecialAddressesAreRefused(t *testing.T) {
	for _, host := range []string{
		"127.0.0.1", "127.8.8.8", "[::1]", "0.0.0.0", "0.1.2.3", "[::]",
		"10.0.0.1", "172.16.0.1", "192.168.1.10", "[fd00:ec2::254]", "[fec0::1]",
		"169.254.169.254", "[fe80::1]", "100.64.0.1", "100.100.100.200", "192.0.0.192", "192.0.2.1", "192.88.99.1",
		"198.18.0.1", "198.19.255.254", "198.51.100.1", "203.0.113.1", "224.0.0.1", "240.0.0.1", "255.255.255.255", "168.63.129.16",
		"[::ffff:127.0.0.1]", "[::ffff:192.168.1.10]", "[::ffff:169.254.169.254]", "[::ffff:100.64.0.1]", "[::127.0.0.1]",
		"[64:ff9b::7f00:1]", "[64:ff9b::a9fe:a9fe]", "[64:ff9b:1::a00:1]", "[2002:7f00:1::]", "[2002:c0a8:10a::1]",
		"[2001::1]", "[2001:db8::1]", "[3fff::1]", "[ff02::1]",
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+host+":9/", nil)
		if _, err := publicOnlyClient().Do(req); !errors.Is(err, error(errPrivateHost)) {
			t.Errorf("%s 应该拒绝：%v", host, err)
		}
		cancel()
	}
}

// 走代理时拨号看到的是代理的地址，拦不住内网，所以不用环境变量里的代理。
func TestSiteClientIgnoresProxy(t *testing.T) {
	if publicOnlyClient().Transport.(*http.Transport).Proxy != nil {
		t.Fatal("抓网站不能走代理")
	}
}

func TestPublicAddressesAreAllowed(t *testing.T) {
	for _, ip := range []string{"8.8.8.8", "100.63.0.1", "100.128.0.1", "172.32.0.1", "198.17.0.1", "198.20.0.1", "::ffff:8.8.8.8", "2606:4700::1111", "2a00:1450::1", "2001:4860::8888"} {
		if !isPublicAddr(netip.MustParseAddr(ip)) {
			t.Errorf("%s 是公网，应该能打开", ip)
		}
	}
	if isPublicAddr(netip.MustParseAddr("2002:7f00:1::%eth0")) {
		t.Error("带网卡名的地址也要拦")
	}
}

// publicSite 把 public.test 当成公网网站（其实是本机的假服务器），别的地址照常走真正的检查。
func publicSite(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewServer(h)
	c := publicOnlyClient()
	tr := c.Transport.(*http.Transport)
	guarded := tr.DialContext
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == "public.test:80" {
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		}
		return guarded(ctx, network, addr)
	}
	old := siteClient
	siteClient = c
	t.Cleanup(func() { siteClient = old; tr.CloseIdleConnections(); srv.Close() })
	return "http://public.test"
}

// 公网网站跳转到内网，也不能跟过去。
func TestRedirectInsideIsRefused(t *testing.T) {
	inside, hits := insideServer(t)
	for _, target := range []string{inside.URL, strings.Replace(inside.URL, "127.0.0.1", "localhost", 1), "http://169.254.169.254/latest/meta-data/"} {
		site := publicSite(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hop" { // 跳两次才到内网
				http.Redirect(w, r, target, http.StatusFound)
				return
			}
			http.Redirect(w, r, "/hop", http.StatusFound)
		})
		if _, err := ScrapeWebsiteText(site); err != error(errPrivateHost) {
			t.Errorf("%s: %v", target, err)
		}
		if _, _, _, err := ScrapeWebsiteMultiPaths(site); !errors.Is(err, errPrivateHost) {
			t.Errorf("%s: %v", target, err)
		}
		if _, ok := ProbeShopifyCatalog(site); ok {
			t.Errorf("%s: 跟着跳转读到了内容", target)
		}
	}
	// 首页正常，只有联系页跳到内网：首页照常用。
	site := publicSite(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			_, _ = w.Write([]byte("<html><title>Moon Shop</title></html>"))
			return
		}
		http.Redirect(w, r, inside.URL, http.StatusFound)
	})
	if info := FindStoreInfo("", site); info.StoreName != "Moon Shop" || info.Note != "" {
		t.Errorf("%+v", info)
	}
	if text, _, urls, err := ScrapeWebsiteMultiPaths(site); err != nil || len(urls) != 1 || !strings.Contains(text, "Moon Shop") {
		t.Errorf("%q %v %v", text, urls, err)
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("内网被访问了 %d 次", n)
	}
}

func TestBadRedirectsStop(t *testing.T) {
	var hops atomic.Int32
	site := publicSite(t, func(w http.ResponseWriter, r *http.Request) {
		hops.Add(1)
		to := "/loop"
		if r.URL.Path == "/file" {
			to = "file:///etc/passwd"
		}
		w.Header().Set("Location", to)
		w.WriteHeader(http.StatusFound)
	})
	if _, err := fetchHTML(site + "/loop"); err == nil || !strings.Contains(err.Error(), "跳转次数太多") || AsCallError(err) != nil || hops.Load() != maxSiteRedirects {
		t.Errorf("跳了 %d 次：%v", hops.Load(), err)
	}
	if _, err := fetchHTML(site + "/file"); err == nil || !strings.Contains(err.Error(), "不是 http 或 https") || AsCallError(err) != nil {
		t.Error(err)
	}
}

// 指向内网的网址不交给搜索服务代抓，评级时说清原因，也不排队重试。
func TestInsideSiteIsNotSentToFetcher(t *testing.T) {
	inside, hits := insideServer(t)
	fetched := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/fetch") {
			fetched++
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}, "title": "x", "content": "x"})
	}))
	defer api.Close()
	old := deepseekToolsURL
	deepseekToolsURL = api.URL
	defer func() { deepseekToolsURL = old }()
	o := CustomerResearchOptions{SearchProvider: SearchDeepSeek, DeepSeekSearchKey: "fake", Health: NewServiceHealth("", nil, nil, nil)}

	_, err := GradeStore(models.Customer{StoreName: "Moon Shop", Website: inside.URL}, "", o, &DeepSeekClient{}, false)
	if !errors.Is(err, ErrGradeSiteDown) || AsCallError(err) != nil || err.Error() != "官网打不开；网址指向内网，不打开" {
		t.Errorf("%v", err)
	}
	if info := FindStoreInfoWith("", inside.URL, o.PageFetcher()); info.Note != errPrivateHost.Err || info.TryLater != nil {
		t.Errorf("%+v", info)
	}
	if fetched != 0 || hits.Load() != 0 {
		t.Errorf("代抓 %d 次，内网被访问 %d 次", fetched, hits.Load())
	}
}
