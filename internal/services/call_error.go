package services

import (
	"errors"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// CallKind 说明一次外部请求失败后该怎么办。
type CallKind int

const (
	CallBusy  CallKind = iota + 1 // 请求太快或对方太忙：放慢，等一会儿再试
	CallLater                     // 只是这一家的官网暂时打不开：这家往后放，别家照跑
	CallStop                      // 额度用完、秘钥无效：等也没用，要停下来
)

// CallError 是能分清原因的失败；其余的错误都当固定错误，不重试。
type CallError struct {
	Kind       CallKind
	Limited    bool          // 对方明确说太快了（429）
	RetryAfter time.Duration // 对方要求等多久，没说为 0
	Service    string        // 哪个服务，店铺官网为空
	Reason     string        // CallStop 时给用户看的原因
	Advice     string        // CallStop 时告诉用户怎么处理
	Err        error
}

func (e *CallError) Error() string { return e.Err.Error() }
func (e *CallError) Unwrap() error { return e.Err }

// Text 是给用户看的一句话：哪个服务、什么原因、怎么处理。
func (e *CallError) Text() string {
	name := e.Service
	if n := len(name); n > 0 && name[n-1] < 0x80 {
		name += " " // 英文名和后面的中文隔开
	}
	switch {
	case e.Kind == CallStop && e.Advice != "":
		return name + e.Reason + "，" + e.Advice
	case e.Kind == CallStop:
		return name + e.Reason
	case e.Limited:
		return name + "太忙了"
	}
	return name + "暂时连不上"
}

// AsCallError 取出能分清原因的失败，没有返回 nil。
func AsCallError(err error) *CallError {
	var ce *CallError
	if errors.As(err, &ce) {
		return ce
	}
	return nil
}

var (
	noMoneyRe    = regexp.MustCompile(`(?i)insufficient[_ ]quota|insufficient[_ ]balance|credit balance is too low`)
	retryDelayRe = regexp.MustCompile(`"retryDelay"\s*:\s*"(\d+)`)
)

// apiFailure 按状态码给 AI、搜索这类接口的失败分类；err 是原来的错误，文字不变。
func apiFailure(service string, status int, header http.Header, body []byte, err error) error {
	if reason, advice := stopReason(service, status, body); reason != "" {
		return &CallError{Kind: CallStop, Service: service, Reason: reason, Advice: advice, Err: err}
	}
	switch {
	case status == http.StatusTooManyRequests, status == http.StatusRequestTimeout, status >= 500:
		wait := retryAfter(header, time.Now())
		if m := retryDelayRe.FindSubmatch(body); wait == 0 && m != nil { // Gemini 写在正文里
			n, _ := strconv.Atoi(string(m[1]))
			wait = time.Duration(n) * time.Second
		}
		return &CallError{Kind: CallBusy, Service: service, Limited: status == http.StatusTooManyRequests, RetryAfter: wait, Err: err}
	}
	return err
}

// apiUnreachable 是连接口都没连上或超时。
func apiUnreachable(service string, err error) error {
	return &CallError{Kind: CallBusy, Service: service, Err: err}
}

func retryAfter(h http.Header, now time.Time) time.Duration {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if n, err := strconv.Atoi(v); err == nil && n > 0 {
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}

// siteStatus 给店铺官网返回的状态码分类：404、403 这类是固定错误，再试也一样。
func siteStatus(resp *http.Response, err error) error {
	if s := resp.StatusCode; s == http.StatusTooManyRequests || s == http.StatusRequestTimeout || s >= 500 {
		return &CallError{Kind: CallLater, Limited: s == http.StatusTooManyRequests, RetryAfter: retryAfter(resp.Header, time.Now()), Err: err}
	}
	return err
}

// siteUnreachable 给连不上官网分类：超时、断线过会儿可能就好；域名不存在、拒绝连接、证书不对不会。
// 指向内网的只说原因，不带解析出来的内网地址。
func siteUnreachable(err error) error {
	if errors.Is(err, errPrivateHost) {
		return errPrivateHost
	}
	var dns *net.DNSError
	if errors.As(err, &dns) && dns.IsNotFound {
		return err
	}
	var ne net.Error
	if (errors.As(err, &ne) && ne.Timeout()) || (dns != nil && dns.IsTemporary) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) {
		return &CallError{Kind: CallLater, Err: err}
	}
	return err
}
