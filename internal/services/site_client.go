package services

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"
)

// siteClient 用来抓所有网站：客户填的官网、邮箱域名、搜来的网址都一样，只准连公网，免得被引到本机或内网。
// 设置里填的 AI、HiDeck 这些接口不走这里，它们可以在内网。
var siteClient = publicOnlyClient()

const maxSiteRedirects = 10

var errPrivateHost = &net.AddrError{Err: "网址指向内网，不打开"}

// publicOnlyClient 在拨号时检查真正要连的 IP，所以每次跳转、域名解析到内网都拦得住。
func publicOnlyClient() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	// 走代理时拨号看到的是代理的地址，真正的目标由代理去连，拦不住，所以不用 HTTP_PROXY。
	t.Proxy = nil
	t.DialContext = (&net.Dialer{Timeout: 8 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return err
		}
		if !isPublicAddr(ap.Addr()) {
			return errPrivateHost
		}
		return nil
	}}).DialContext
	return &http.Client{Transport: t, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
			return errors.New("跳转的网址不是 http 或 https")
		}
		if len(via) >= maxSiteRedirects {
			return errors.New("跳转次数太多")
		}
		return nil
	}}
}

// siteClientWithin 是限了总时间的 siteClient，连接共用。
func siteClientWithin(d time.Duration) *http.Client {
	c := *siteClient
	c.Timeout = d
	return &c
}

// 公网的 IPv6 都在 2000::/3 里；本机、内网、NAT64（64:ff9b::/96）这些都在外面。
var publicIPv6 = netip.MustParsePrefix("2000::/3")

// specialNets 是 IsPrivate、IsGlobalUnicast 分不出来的特殊网段，不会有店铺官网。
var specialNets = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),        // 本机
	netip.MustParsePrefix("100.64.0.0/10"),    // 运营商内网，有的云把元数据放在这里
	netip.MustParsePrefix("168.63.129.16/32"), // Azure 的内部服务
	netip.MustParsePrefix("192.0.0.0/24"),     // 协议保留
	netip.MustParsePrefix("192.0.2.0/24"),     // 文档示例
	netip.MustParsePrefix("192.88.99.0/24"),   // 6to4 中继
	netip.MustParsePrefix("198.18.0.0/15"),    // 网络测试
	netip.MustParsePrefix("198.51.100.0/24"),  // 文档示例
	netip.MustParsePrefix("203.0.113.0/24"),   // 文档示例
	netip.MustParsePrefix("240.0.0.0/4"),      // 保留
	netip.MustParsePrefix("2001::/23"),        // Teredo 等，里面可以包着内网 IPv4
	netip.MustParsePrefix("2001:db8::/32"),    // 文档示例
	netip.MustParsePrefix("2002::/16"),        // 6to4，里面可以包着内网 IPv4
	netip.MustParsePrefix("3fff::/20"),        // 文档示例
}

func isPublicAddr(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("") // 带网卡名的地址，Prefix.Contains 一律说不在
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || (ip.Is6() && !publicIPv6.Contains(ip)) {
		return false
	}
	for _, n := range specialNets {
		if n.Contains(ip) {
			return false
		}
	}
	return true
}
