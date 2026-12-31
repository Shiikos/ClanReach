package services

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/url"
	"regexp"
	"strings"
	"sync"
)

// 点击追踪：发信前把正文里的 http(s) 链接换成 BASE_URL/c/<token>?u=<原链接>&s=<签名>。
// 签名用服务器自己的密钥算出，防止别人拿这个地址当跳板跳到任意网站。

var (
	clickSecretMu sync.RWMutex
	clickSecret   []byte
)

// SetClickSecret 在启动时设置签名密钥；为空时不改写链接。
func SetClickSecret(secret string) {
	clickSecretMu.Lock()
	clickSecret = []byte(secret)
	clickSecretMu.Unlock()
}

func currentClickSecret() []byte {
	clickSecretMu.RLock()
	defer clickSecretMu.RUnlock()
	return clickSecret
}

func clickSignature(secret []byte, token, target string) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(token + "|" + target))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))[:22]
}

// VerifyClickSignature 检查跳转链接是否由本系统生成。
func VerifyClickSignature(token, target, sig string) bool {
	secret := currentClickSecret()
	if len(secret) == 0 || sig == "" {
		return false
	}
	return hmac.Equal([]byte(clickSignature(secret, token, target)), []byte(sig))
}

func ClickTrackingURL(baseURL, token, target string) string {
	return strings.TrimRight(baseURL, "/") + "/c/" + url.PathEscape(token) +
		"?u=" + url.QueryEscape(target) + "&s=" + clickSignature(currentClickSecret(), token, target)
}

var anchorHrefRe = regexp.MustCompile(`(?i)(<a\b[^>]*?\bhref\s*=\s*)(["'])(https?://[^"']+)(["'])`)

// RewriteLinksForTracking 把 <a href="http(s)://..."> 换成点击追踪地址。
// mailto:、电话、本系统自己的地址（比如追踪像素）不改。
func RewriteLinksForTracking(htmlBody, baseURL, token string) string {
	if len(currentClickSecret()) == 0 || token == "" || IsLocalBaseURL(baseURL) {
		return htmlBody
	}
	base := strings.TrimRight(baseURL, "/")
	return anchorHrefRe.ReplaceAllStringFunc(htmlBody, func(m string) string {
		parts := anchorHrefRe.FindStringSubmatch(m)
		if len(parts) != 5 || parts[2] != parts[4] {
			return m
		}
		// HTML 属性里的 &amp; 先还原成 &，跳转时才是原来的地址。
		target := strings.ReplaceAll(parts[3], "&amp;", "&")
		if base != "" && strings.HasPrefix(target, base) {
			return m
		}
		tracked := strings.ReplaceAll(ClickTrackingURL(baseURL, token, target), "&", "&amp;")
		return parts[1] + parts[2] + tracked + parts[4]
	})
}
