package services

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// GCP 服务账号认证：用服务账号密钥（JSON）签一个 JWT，换取访问令牌，用来调用 Vertex AI。
// 令牌约 1 小时有效，缓存到过期前 5 分钟。

type serviceAccountKey struct {
	Type        string `json:"type"`
	ProjectID   string `json:"project_id"`
	PrivateKey  string `json:"private_key"`
	ClientEmail string `json:"client_email"`
	TokenURI    string `json:"token_uri"`
}

// ParseServiceAccountKey 检查服务账号密钥 JSON 是否可用，返回其中的项目 ID。
func ParseServiceAccountKey(raw string) (projectID string, err error) {
	k, _, err := parseSAKey(raw)
	if err != nil {
		return "", err
	}
	return k.ProjectID, nil
}

func parseSAKey(raw string) (*serviceAccountKey, *rsa.PrivateKey, error) {
	var k serviceAccountKey
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &k); err != nil {
		return nil, nil, fmt.Errorf("服务账号密钥不是有效的 JSON: %w", err)
	}
	if k.ClientEmail == "" || k.PrivateKey == "" {
		return nil, nil, fmt.Errorf("服务账号密钥缺少 client_email 或 private_key，请上传从 GCP 下载的完整 JSON 文件")
	}
	block, _ := pem.Decode([]byte(k.PrivateKey))
	if block == nil {
		return nil, nil, fmt.Errorf("服务账号私钥格式不对")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		if pk, err2 := x509.ParsePKCS1PrivateKey(block.Bytes); err2 == nil {
			parsed = pk
		} else {
			return nil, nil, fmt.Errorf("解析服务账号私钥失败: %w", err)
		}
	}
	pk, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, nil, fmt.Errorf("服务账号私钥不是 RSA 密钥")
	}
	if k.TokenURI == "" {
		k.TokenURI = "https://oauth2.googleapis.com/token"
	}
	return &k, pk, nil
}

type cachedToken struct {
	token   string
	expires time.Time
}

var (
	gcpTokenMu    sync.Mutex
	gcpTokenCache = map[string]cachedToken{}
)

// GCPAccessToken 用服务账号密钥换取 cloud-platform 范围的访问令牌。
func GCPAccessToken(rawKey string, httpClient *http.Client) (string, error) {
	gcpTokenMu.Lock()
	defer gcpTokenMu.Unlock()
	sum := sha256.Sum256([]byte(rawKey))
	cacheKey := base64.RawURLEncoding.EncodeToString(sum[:])
	if t, ok := gcpTokenCache[cacheKey]; ok && time.Until(t.expires) > 5*time.Minute {
		return t.token, nil
	}

	k, pk, err := parseSAKey(rawKey)
	if err != nil {
		return "", err
	}
	now := time.Now()
	enc := func(v interface{}) string {
		b, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	signingInput := enc(map[string]string{"alg": "RS256", "typ": "JWT"}) + "." + enc(map[string]interface{}{
		"iss":   k.ClientEmail,
		"scope": "https://www.googleapis.com/auth/cloud-platform",
		"aud":   k.TokenURI,
		"iat":   now.Unix(),
		"exp":   now.Add(time.Hour).Unix(),
	})
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, pk, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	assertion := signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)

	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := httpClient.PostForm(k.TokenURI, url.Values{
		"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"},
		"assertion":  {assertion},
	})
	if err != nil {
		return "", fmt.Errorf("获取 GCP 访问令牌失败: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	_ = json.Unmarshal(body, &out)
	if resp.StatusCode != http.StatusOK || out.AccessToken == "" {
		msg := out.Description
		if msg == "" {
			msg = out.Error
		}
		if msg == "" {
			msg = strings.TrimSpace(string(body))
		}
		return "", fmt.Errorf("获取 GCP 访问令牌失败（%d）: %s", resp.StatusCode, msg)
	}
	if out.ExpiresIn <= 0 {
		out.ExpiresIn = 3600
	}
	gcpTokenCache[cacheKey] = cachedToken{token: out.AccessToken, expires: now.Add(time.Duration(out.ExpiresIn) * time.Second)}
	return out.AccessToken, nil
}
