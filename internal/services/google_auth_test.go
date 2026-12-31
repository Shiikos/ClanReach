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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func testServiceAccount(t *testing.T, tokenURI string) (string, *rsa.PrivateKey) {
	t.Helper()
	pk, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(pk)
	pemKey := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	raw, _ := json.Marshal(map[string]string{
		"type": "service_account", "project_id": "demo-proj", "private_key": pemKey,
		"client_email": "bot@demo-proj.iam.gserviceaccount.com", "token_uri": tokenURI,
	})
	return string(raw), pk
}

func TestGCPAccessTokenSignsJWT(t *testing.T) {
	calls := 0
	var pub *rsa.PublicKey
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_ = r.ParseForm()
		parts := strings.Split(r.PostForm.Get("assertion"), ".")
		if len(parts) != 3 || r.PostForm.Get("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" {
			http.Error(w, `{"error":"bad"}`, 400)
			return
		}
		sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
		d := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
		if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, d[:], sig); err != nil {
			http.Error(w, `{"error":"bad signature"}`, 400)
			return
		}
		claims, _ := base64.RawURLEncoding.DecodeString(parts[1])
		if !strings.Contains(string(claims), "cloud-platform") {
			http.Error(w, `{"error":"bad scope"}`, 400)
			return
		}
		w.Write([]byte(`{"access_token":"tok-123","expires_in":3600}`))
	}))
	defer srv.Close()

	raw, pk := testServiceAccount(t, srv.URL)
	pub = &pk.PublicKey
	for i := 0; i < 2; i++ {
		tok, err := GCPAccessToken(raw, srv.Client())
		if err != nil || tok != "tok-123" {
			t.Fatalf("token=%q err=%v", tok, err)
		}
	}
	if calls != 1 {
		t.Fatalf("令牌应缓存，实际请求 %d 次", calls)
	}
	if p, err := ParseServiceAccountKey(raw); err != nil || p != "demo-proj" {
		t.Fatalf("project=%q err=%v", p, err)
	}
	if _, err := ParseServiceAccountKey(`{"client_email":"x"}`); err == nil {
		t.Fatal("缺私钥的 JSON 应报错")
	}
}

func TestAIProviderEndpointsAndModels(t *testing.T) {
	raw, _ := testServiceAccount(t, "https://oauth2.googleapis.com/token")
	cases := []struct {
		c          DeepSeekClient
		url, model string
	}{
		{DeepSeekClient{}, "https://api.deepseek.com/v1/chat/completions", "deepseek-chat"},
		{DeepSeekClient{AIProvider: AIProviderGemini}, "https://generativelanguage.googleapis.com/v1beta/openai/chat/completions", "gemini-2.5-flash"},
		{DeepSeekClient{AIProvider: AIProviderGemini, Model: "google/gemini-2.5-pro"}, "https://generativelanguage.googleapis.com/v1beta/openai/chat/completions", "gemini-2.5-pro"},
		{DeepSeekClient{AIProvider: AIProviderVertex, APIKey: raw}, "https://aiplatform.googleapis.com/v1/projects/demo-proj/locations/global/endpoints/openapi/chat/completions", "google/gemini-2.5-flash"},
		{DeepSeekClient{AIProvider: AIProviderVertex, APIKey: raw, VertexProject: "p2", VertexLocation: "us-central1", Model: "gemini-2.5-pro"}, "https://us-central1-aiplatform.googleapis.com/v1/projects/p2/locations/us-central1/endpoints/openapi/chat/completions", "google/gemini-2.5-pro"},
	}
	for i, tc := range cases {
		if got := tc.c.chatEndpoint(); got != tc.url {
			t.Errorf("#%d url %s", i, got)
		}
		if got := tc.c.modelName(); got != tc.model {
			t.Errorf("#%d model %s", i, got)
		}
	}
}
