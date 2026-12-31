package services

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"
)

// HiDeck（https://github.com/yibaiba/hideck）是另外部署的网页电话（4G 模块 + VoLTE）。
// 浏览器不直接连 HiDeck：所有请求都经过 tracker 后台转一道，由后台登录 HiDeck，
// 这样 HiDeck 的账号密码只在服务器上，浏览器也不用信任 HiDeck 的自签证书。
//
// 声音走 HiDeck 网页默认的 WebSocket 通道：浏览器把麦克风采成 8kHz μ-law，
// 每 20ms 一帧（160 字节）发过去，对方的声音也按同样格式发回来。

// ErrHiDeckOff 表示没配置 HiDeck。
var ErrHiDeckOff = errors.New("还没接上网页电话：到「设置 → 网页电话」填好 HiDeck 地址和账号")

// HiDeckError 是 HiDeck 返回的错误，Message 尽量是能给人看的话。
type HiDeckError struct {
	Status  int
	Message string
}

func (e *HiDeckError) Error() string { return e.Message }

type HiDeckClient struct {
	BaseURL  string
	User     string
	Password string
	HTTP     *http.Client

	mu    sync.Mutex
	token string
}

func NewHiDeckClient(baseURL, user, password string) *HiDeckClient {
	if strings.TrimSpace(baseURL) == "" {
		return nil
	}
	return &HiDeckClient{
		BaseURL:  strings.TrimRight(baseURL, "/"),
		User:     user,
		Password: password,
		HTTP:     &http.Client{Timeout: 15 * time.Second},
	}
}

// Token 返回登录令牌，没有就先登录。
func (c *HiDeckClient) Token() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" {
		return c.token, nil
	}
	body, _ := json.Marshal(map[string]string{"username": c.User, "password": c.Password})
	resp, err := c.HTTP.Post(c.BaseURL+"/api/auth/login", "application/json", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("连不上网页电话：%w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", &HiDeckError{Status: resp.StatusCode, Message: "网页电话登录失败（" + hiDeckMessage(data, resp.Status) + "），请到「设置 → 网页电话」检查用户名和密码"}
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(data, &out); err != nil || out.Token == "" {
		return "", errors.New("网页电话登录返回里没有令牌")
	}
	c.token = out.Token
	return c.token, nil
}

// Forget 丢掉令牌，下次重新登录（令牌过期时用）。
func (c *HiDeckClient) Forget(token string) {
	c.mu.Lock()
	if c.token == token {
		c.token = ""
	}
	c.mu.Unlock()
}

// Do 调 HiDeck 的 JSON 接口。lease 不空时带上 X-Phone-Lease（挂断、按键、释放声音通道都要）。
// 令牌过期会自动重新登录一次。返回原始 JSON。
func (c *HiDeckClient) Do(method, path string, in any, lease string) (json.RawMessage, error) {
	for attempt := 0; attempt < 2; attempt++ {
		token, err := c.Token()
		if err != nil {
			return nil, err
		}
		var body io.Reader
		if in != nil {
			b, err := json.Marshal(in)
			if err != nil {
				return nil, err
			}
			body = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, c.BaseURL+path, body)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		if in != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if lease != "" {
			req.Header.Set("X-Phone-Lease", lease)
		}
		resp, err := c.HTTP.Do(req)
		if err != nil {
			return nil, fmt.Errorf("连不上网页电话：%w", err)
		}
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			c.Forget(token)
			continue
		}
		if resp.StatusCode >= 300 {
			return nil, &HiDeckError{Status: resp.StatusCode, Message: hiDeckMessage(data, resp.Status)}
		}
		if len(bytes.TrimSpace(data)) == 0 {
			data = []byte("{}")
		}
		return json.RawMessage(data), nil
	}
	return nil, &HiDeckError{Status: http.StatusUnauthorized, Message: "网页电话登录失效"}
}

// HiDeckDevice 是一个能打电话的模块。字段名照 HiDeck 网页的用法，没有的字段为空。
type HiDeckDevice struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Ready   *bool  `json:"isReady,omitempty"`
	Ready2  *bool  `json:"ready,omitempty"`
	Number  string `json:"phone_number,omitempty"`
	Network string `json:"network,omitempty"`
}

func (d HiDeckDevice) IsReady() bool {
	if d.Ready != nil {
		return *d.Ready
	}
	if d.Ready2 != nil {
		return *d.Ready2
	}
	return true
}

// Devices 列出 HiDeck 里能打电话的模块。
func (c *HiDeckClient) Devices() ([]HiDeckDevice, error) {
	raw, err := c.Do(http.MethodGet, "/api/phone/devices", nil, "")
	if err != nil {
		return nil, err
	}
	var out struct {
		Devices []HiDeckDevice `json:"devices"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("看不懂网页电话的模块列表：%w", err)
	}
	return out.Devices, nil
}

// PickDevice 选一个模块：指定了就用指定的，否则用第一个能用的。
func (c *HiDeckClient) PickDevice(want string) (string, error) {
	if want != "" {
		return want, nil
	}
	devs, err := c.Devices()
	if err != nil {
		return "", err
	}
	for _, d := range devs {
		if d.ID != "" && d.IsReady() {
			return d.ID, nil
		}
	}
	if len(devs) > 0 && devs[0].ID != "" {
		return devs[0].ID, nil
	}
	return "", errors.New("网页电话里没有能打电话的模块（SIM 卡没插好或模块没上线）")
}

// HiDeckCall 是一通电话的状态。status：calling / ringing / waiting / connected 表示还在打；
// completed / missed / rejected / busy / failed 表示结束了。
type HiDeckCall struct {
	ID              int64  `json:"id,omitempty"`
	CallID          string `json:"call_id"`
	DeviceID        string `json:"device_id"`
	Direction       string `json:"direction"`
	Peer            string `json:"peer"`
	Status          string `json:"status"`
	MediaID         string `json:"media_id,omitempty"`
	StartedAt       string `json:"started_at,omitempty"`
	AnsweredAt      string `json:"answered_at,omitempty"`
	EndedAt         string `json:"ended_at,omitempty"`
	DurationSeconds int    `json:"duration_seconds,omitempty"`
	EndReason       string `json:"end_reason,omitempty"`
}

// CallActive 表示这通电话还没结束。
func CallActive(status string) bool {
	switch status {
	case "calling", "ringing", "waiting", "connected":
		return true
	}
	return false
}

// History 读 HiDeck 最近的通话记录（结束后的状态、时长都在这里）。
func (c *HiDeckClient) History(limit int) ([]HiDeckCall, error) {
	raw, err := c.Do(http.MethodGet, fmt.Sprintf("/api/phone/history?limit=%d", limit), nil, "")
	if err != nil {
		return nil, err
	}
	var out struct {
		Records []HiDeckCall `json:"records"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("看不懂网页电话的通话记录：%w", err)
	}
	return out.Records, nil
}

// Proxy 返回一个把请求原样转给 HiDeck 的反向代理，带上 HiDeck 令牌，去掉浏览器自己的登录信息。
// 用于声音通道的 WebSocket（Go 的反向代理会自己处理协议升级）。
func (c *HiDeckClient) Proxy() *httputil.ReverseProxy {
	target, _ := url.Parse(c.BaseURL)
	return &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			r.Out.Host = target.Host
			r.Out.Header.Del("Authorization")
			r.Out.Header.Del("Cookie")
			r.Out.Header.Del("Origin")
			if token, err := c.Token(); err == nil {
				r.Out.Header.Set("Authorization", "Bearer "+token)
			}
		},
		FlushInterval: -1,
		Transport:     tapTransport(),
		ModifyResponse: func(resp *http.Response) error {
			if resp.StatusCode == http.StatusUnauthorized {
				c.mu.Lock()
				c.token = ""
				c.mu.Unlock()
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "连不上网页电话：" + err.Error()})
		},
	}
}

// tapTransport：请求的 context 里带了 WithAudioTap 时，把到 HiDeck 的连接包一层，
// 读到的 WebSocket 二进制帧（对方的声音）复制给通话助手。连接不复用，免得包过的连接被别的请求拿去。
func tapTransport() *http.Transport {
	d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	wrap := func(ctx context.Context, c net.Conn) net.Conn {
		if t, ok := audioTapFrom(ctx); ok {
			tc := &tapConn{Conn: c}
			if t.them != nil {
				tc.in = &wsFrameTap{fn: t.them}
			}
			if t.me != nil {
				tc.out = &wsFrameTap{fn: t.me}
			}
			return tc
		}
		return c
	}
	return &http.Transport{
		Proxy:             nil,
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := d.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			return wrap(ctx, c), nil
		},
		DialTLSContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			raw, err := d.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			host, _, _ := net.SplitHostPort(addr)
			tc := tls.Client(raw, &tls.Config{ServerName: host, NextProtos: []string{"http/1.1"}})
			if err := tc.HandshakeContext(ctx); err != nil {
				raw.Close()
				return nil, err
			}
			return wrap(ctx, tc), nil
		},
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
	}
}

func hiDeckMessage(data []byte, fallback string) string {
	var e struct {
		Message string `json:"message"`
		Error   string `json:"error"`
		Code    string `json:"code"`
	}
	if json.Unmarshal(data, &e) == nil {
		if e.Message != "" {
			return e.Message
		}
		if e.Error != "" {
			return e.Error
		}
		if e.Code != "" {
			return e.Code
		}
	}
	if s := strings.TrimSpace(string(data)); s != "" && len(s) < 200 {
		return s
	}
	return fallback
}

// CallNumber 按推出来的区号拼成拨号用的完整号码（+区号号码）；推不出区号时返回空，要用户自己选。
func CallNumber(phone, country string) string {
	return DialNumber(phone, GuessDialCode(phone, country))
}

// SameNumber 判断两个号码是不是同一个（只比数字，美国号码有没有前面的 1 都算同一个）。
func SameNumber(a, b string) bool {
	da, db := extractDigits(a), extractDigits(b)
	if da == "" || db == "" {
		return false
	}
	if len(da) == 10 {
		da = "1" + da
	}
	if len(db) == 10 {
		db = "1" + db
	}
	return da == db
}
