package services

import (
	"net"
	"strings"
)

// ResolveProvider checks MX records for a domain and attempts to map it to a known provider.
func ResolveProvider(domain string) string {
	domain = strings.TrimSpace(domain)
	if domain == "" {
		return "Unknown"
	}

	mxs, err := net.LookupMX(domain)
	if err != nil || len(mxs) == 0 {
		// If MX lookup fails, we can fall back to checking the domain itself
		return classifyHost(domain)
	}

	for _, mx := range mxs {
		host := strings.ToLower(mx.Host)
		if provider := classifyHost(host); provider != "Others" {
			return provider
		}
	}

	return "Others"
}

func classifyHost(host string) string {
	if strings.Contains(host, "google.com") || strings.Contains(host, "googlemail.com") {
		return "Google"
	}
	if strings.Contains(host, "outlook.com") || strings.Contains(host, "protection.outlook.com") || strings.Contains(host, "hotmail.com") || strings.Contains(host, "live.com") {
		return "Microsoft"
	}
	if strings.Contains(host, "mxhichina.com") || strings.Contains(host, "aliyun.com") {
		return "Aliyun"
	}
	if strings.Contains(host, "qq.com") || strings.Contains(host, "tencent.com") || strings.Contains(host, "foxmail.com") {
		return "Tencent"
	}
	if strings.Contains(host, "netease.com") || strings.Contains(host, "163.com") || strings.Contains(host, "126.com") || strings.Contains(host, "qiye.163.com") || strings.Contains(host, "ym.163.com") {
		return "Netease"
	}
	if strings.Contains(host, "zoho.com") || strings.Contains(host, "zohomail.com") {
		return "Zoho"
	}
	if strings.Contains(host, "yahoodns.net") || strings.Contains(host, "yahoo.com") {
		return "Yahoo"
	}
	if strings.Contains(host, "apple.com") || strings.Contains(host, "icloud.com") || strings.Contains(host, "mac.com") || strings.Contains(host, "me.com") {
		return "Apple"
	}
	if strings.Contains(host, "larksuite.com") || strings.Contains(host, "feishu.cn") || strings.Contains(host, "bytedance.com") {
		return "Feishu/Lark"
	}
	if strings.Contains(host, "protonmail.ch") || strings.Contains(host, "protonmail.com") {
		return "ProtonMail"
	}

	return "Others"
}
