package services

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"strings"
	"time"
)

// DeepSeek 语音识别：一次发一整段音频（16 位 PCM WAV，最长 120 秒），返回整段文字，自动认语言。
// 文档：https://api-docs.deepseek.com/zh-cn/guides/asr/
const deepSeekASREndpoint = "https://api.deepseek.com/v1/tools/asr"

// DeepSeekASR 是语音识别客户端。
type DeepSeekASR struct {
	APIKey   string
	Endpoint string // 留空用官方地址；测试时换成本地假服务
	HTTP     *http.Client
}

// Transcribe 识别一段 WAV，返回文字（没听清时可能是空字符串）。
func (a *DeepSeekASR) Transcribe(wav []byte) (string, error) {
	if strings.TrimSpace(a.APIKey) == "" {
		return "", fmt.Errorf("还没填语音识别用的 DeepSeek 密钥")
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", "speech.wav")
	if err != nil {
		return "", err
	}
	if _, err := fw.Write(wav); err != nil {
		return "", err
	}
	if err := mw.Close(); err != nil {
		return "", err
	}
	endpoint := a.Endpoint
	if endpoint == "" {
		endpoint = deepSeekASREndpoint
	}
	req, err := http.NewRequest(http.MethodPost, endpoint, &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(a.APIKey))
	req.Header.Set("Content-Type", mw.FormDataContentType())
	cl := a.HTTP
	if cl == nil {
		cl = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := cl.Do(req)
	if err != nil {
		return "", fmt.Errorf("调用 DeepSeek 语音识别失败: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out struct {
		Text  string `json:"text"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(data, &out)
	if resp.StatusCode != http.StatusOK {
		msg := out.Message
		if out.Error != nil && out.Error.Message != "" {
			msg = out.Error.Message
		}
		if msg == "" {
			msg = truncateForError(string(data))
		}
		switch resp.StatusCode {
		case http.StatusUnauthorized:
			return "", fmt.Errorf("DeepSeek 语音识别：密钥不对（HTTP 401）")
		case http.StatusPaymentRequired:
			return "", fmt.Errorf("DeepSeek 语音识别：账户余额不足（HTTP 402）")
		case http.StatusTooManyRequests:
			return "", fmt.Errorf("DeepSeek 语音识别：同时识别的太多了，稍后再试（HTTP 429）")
		}
		return "", fmt.Errorf("DeepSeek 语音识别出错（HTTP %d）: %s", resp.StatusCode, msg)
	}
	return strings.TrimSpace(out.Text), nil
}

// ulawTable：8 位 μ-law → 16 位 PCM。
var ulawTable = func() [256]int16 {
	var t [256]int16
	for i := 0; i < 256; i++ {
		u := ^byte(i)
		sign := u & 0x80
		exp := (u >> 4) & 7
		man := u & 0x0f
		s := ((int(man) << 3) + 0x84) << exp
		s -= 0x84
		if sign != 0 {
			s = -s
		}
		t[i] = int16(s)
	}
	return t
}()

// ULawToPCM 把 μ-law 字节解成 16 位样本。
func ULawToPCM(b []byte) []int16 {
	out := make([]int16, len(b))
	for i, v := range b {
		out[i] = ulawTable[v]
	}
	return out
}

// PCMToWAV 把 16 位单声道样本包成 WAV 文件。
func PCMToWAV(pcm []int16, rate int) []byte {
	dataLen := len(pcm) * 2
	var b bytes.Buffer
	b.Grow(44 + dataLen)
	w := func(v any) { _ = binary.Write(&b, binary.LittleEndian, v) }
	b.WriteString("RIFF")
	w(uint32(36 + dataLen))
	b.WriteString("WAVE")
	b.WriteString("fmt ")
	w(uint32(16))
	w(uint16(1)) // PCM
	w(uint16(1)) // 单声道
	w(uint32(rate))
	w(uint32(rate * 2))
	w(uint16(2))
	w(uint16(16))
	b.WriteString("data")
	w(uint32(dataLen))
	w(pcm)
	return b.Bytes()
}

// TestTone 生成一段 440Hz 的测试音（测试语音识别连不连得上）。
func TestTone(rate, ms int) []int16 {
	n := rate * ms / 1000
	out := make([]int16, n)
	for i := range out {
		out[i] = int16(3000 * math.Sin(2*math.Pi*440*float64(i)/float64(rate)))
	}
	return out
}
