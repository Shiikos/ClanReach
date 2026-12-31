package handlers

import (
	"bytes"
	"strings"
	"testing"
)

func TestProspectingTemplateRenders(t *testing.T) {
	chdirToModuleRoot(t)
	tmpl, err := InitTemplates()
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	err = tmpl.ExecuteTemplate(&buf, "prospecting.html", map[string]interface{}{
		"Title": "自动获客",
		"Leads": nil,
		"Jobs":  nil,
	})
	if err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		"找新客户", "开始获客", "待人工确认", "添加到客户", "批准并发送",
		"品牌匹配度下限", "nav-link active",
		"/api/prospecting/leads/import",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
}
