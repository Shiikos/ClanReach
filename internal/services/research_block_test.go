package services

import (
	"strings"
	"testing"
)

func TestResearchBlock(t *testing.T) {
	if ResearchBlock("  ") != "" {
		t.Fatal("empty report should add nothing")
	}
	b := ResearchBlock("卖叠戴金饰")
	if !strings.Contains(b, "卖叠戴金饰") || !strings.Contains(b, "do not invent") {
		t.Fatalf("block %q", b)
	}
	rep := "# 报告\n> 说明：数据来源\n## 联系方式汇总\n| 邮箱 | a@b.com |\n## 客户销售特征\n主卖叠戴金饰"
	b = ResearchBlock(rep)
	if strings.Contains(b, "a@b.com") || strings.Contains(b, "说明") || !strings.Contains(b, "主卖叠戴金饰") {
		t.Fatalf("conclusions only, got %q", b)
	}
}
