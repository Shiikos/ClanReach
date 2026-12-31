package services

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"
)

// fakeDNS 是假的解析器：没列出来的名字当作没有记录，errs 里的查询失败。
type fakeDNS struct {
	txt  map[string][]string
	errs map[string]error
	hang bool
}

func (f fakeDNS) LookupTXT(ctx context.Context, name string) ([]string, error) {
	if f.hang {
		time.Sleep(time.Hour) // 不理会超时的解析器
	}
	if err := f.errs[name]; err != nil {
		return nil, err
	}
	if v, ok := f.txt[name]; ok {
		return v, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
}

func check(f fakeDNS, domain, smtp, selector string) map[string]DomainItem {
	out := map[string]DomainItem{}
	for _, i := range CheckSendingDomain(context.Background(), f, domain, smtp, selector).Items {
		out[i.Name] = i
	}
	return out
}

func TestCheckSendingDomain(t *testing.T) {
	const d = "shop.test"
	timeout := &net.DNSError{Err: "i/o timeout", IsTimeout: true}
	refused := errors.New("server misbehaving")
	cases := []struct {
		name           string
		dns            fakeDNS
		domain, smtp   string
		selector       string
		item, state    string
		result, inText string // Result 里要有的；整项文字里要有的
	}{
		{"都没有", fakeDNS{}, d, "smtp.gmail.com", "", "SPF", DomainMissing, "没有 SPF 记录", "include:_spf.google.com"},
		{"SPF 查询失败不能说没有", fakeDNS{errs: map[string]error{d: timeout}}, d, "", "", "SPF", DomainUnknown, "查询失败", ""},
		{"SPF 正常", fakeDNS{txt: map[string][]string{d: {"other=1", "v=spf1 include:_spf.google.com ~all"}}}, d, "smtp.gmail.com", "", "SPF", DomainOK, "已设置", ""},
		{"SPF 少了服务商", fakeDNS{txt: map[string][]string{d: {"v=spf1 include:x.test -all"}}}, d, "smtp.office365.com", "", "SPF", DomainWarn, "Microsoft 365", "spf.protection.outlook.com"},
		{"SPF 谁都能发", fakeDNS{txt: map[string][]string{d: {"v=spf1 +all"}}}, d, "", "", "SPF", DomainWarn, "任何人", "~all"},
		{"SPF 两条", fakeDNS{txt: map[string][]string{d: {"v=spf1 ~all", "V=SPF1 -all"}}}, d, "", "", "SPF", DomainWarn, "有 2 条", ""},
		{"SPF 名字像但不是", fakeDNS{txt: map[string][]string{d: {"v=spf10 ~all"}}}, d, "", "", "SPF", DomainMissing, "没有", ""},
		{"SPF redirect", fakeDNS{txt: map[string][]string{d: {"v=spf1 redirect=_spf.x.test"}}}, d, "", "", "SPF", DomainOK, "已设置", ""},
		{"DMARC 没有", fakeDNS{}, d, "", "", "DMARC", DomainMissing, "没有 DMARC", "p=none"},
		{"DMARC 查询失败", fakeDNS{errs: map[string]error{"_dmarc." + d: refused}}, d, "", "", "DMARC", DomainUnknown, "查询失败", ""},
		{"DMARC none", fakeDNS{txt: map[string][]string{"_dmarc." + d: {"v=DMARC1; p=none"}}}, d, "", "", "DMARC", DomainOK, "none", ""},
		{"DMARC 用上级域名的", fakeDNS{txt: map[string][]string{"_dmarc." + d: {"v=DMARC1;p=reject"}}}, "mail." + d, "", "", "DMARC", DomainOK, "上级域名 shop.test", ""},
		{"DMARC 没写 p", fakeDNS{txt: map[string][]string{"_dmarc." + d: {"v=DMARC1; sp=none"}}}, d, "", "", "DMARC", DomainWarn, "p=", ""},
		{"DMARC 两条", fakeDNS{txt: map[string][]string{"_dmarc." + d: {"v=DMARC1; p=none", "v=DMARC1; p=reject"}}}, d, "", "", "DMARC", DomainWarn, "2 条", ""},
		{"DKIM 没找到只能说没法确认", fakeDNS{}, d, "", "", "DKIM", DomainUnknown, "没法确认", ""},
		{"DKIM 查询失败", fakeDNS{errs: map[string]error{"google._domainkey." + d: timeout}}, d, "", "", "DKIM", DomainUnknown, "查询失败", ""},
		{"DKIM 常见的", fakeDNS{txt: map[string][]string{"selector2._domainkey." + d: {"v=DKIM1; k=rsa; p=MIGf"}}}, d, "", "", "DKIM", DomainOK, "selector2", ""},
		{"DKIM 自己填的", fakeDNS{txt: map[string][]string{"abc._domainkey." + d: {"k=rsa; p=MIGf"}}}, d, "", "abc", "DKIM", DomainOK, "abc", ""},
		{"DKIM 自己填的没查到", fakeDNS{}, d, "", "abc", "DKIM", DomainUnknown, "没法确认", ""},
		{"DKIM 作废", fakeDNS{txt: map[string][]string{"google._domainkey." + d: {"v=DKIM1; p="}}}, d, "", "", "DKIM", DomainWarn, "作废", ""},
	}
	for _, c := range cases {
		got := check(c.dns, c.domain, c.smtp, c.selector)[c.item]
		if got.State != c.state || !strings.Contains(got.Result, c.result) || !strings.Contains(got.Result+got.Effect+got.Fix, c.inText) {
			t.Errorf("%s：%+v", c.name, got)
		}
		if got.Effect == "" || (got.State != DomainOK && got.Fix == "") {
			t.Errorf("%s：没说影响或怎么改 %+v", c.name, got)
		}
		if c.item == "DKIM" && strings.Contains(got.Result, "没有设置") {
			t.Errorf("%s：DKIM 查不到不能说没有设置", c.name)
		}
	}
}

// 解析器一直不回应时，到时间就返回「没查成」。
func TestCheckSendingDomainTimesOut(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	rep := CheckSendingDomain(ctx, fakeDNS{hang: true}, "shop.test", "", "")
	if time.Since(start) > 5*time.Second {
		t.Fatal("没有按时返回")
	}
	for _, i := range rep.Items {
		if i.State != DomainUnknown {
			t.Errorf("%+v", i)
		}
	}
}

func TestValidDKIMSelector(t *testing.T) {
	for s, want := range map[string]bool{"google": true, "s1.mail": true, "a_b-1": true, "": false, "a..b": false, "a b": false, "x\r\ny": false, "-a": false, "a/b": false, strings.Repeat("a", 101): false} {
		if ValidDKIMSelector(s) != want {
			t.Errorf("%q 应为 %v", s, want)
		}
	}
}
