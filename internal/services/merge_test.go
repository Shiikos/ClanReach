package services

import "testing"

func TestMergePlaceholders(t *testing.T) {
	tests := []struct {
		input string
		name  string
		want  string
	}{
		{"尊敬的[Name]您好", "张三", "尊敬的张三您好"},
		{"Hi [name]", "李四", "Hi 李四"},
		{"[NAME] welcome", "王五", "王五 welcome"},
		{"[Name]和[name]和[NAME]", "赵六", "赵六和赵六和赵六"},
		{"无占位符", "张三", "无占位符"},
		{"[Name]您好", "", "您好"},
	}
	for _, tt := range tests {
		got := MergePlaceholders(tt.input, tt.name)
		if got != tt.want {
			t.Errorf("MergePlaceholders(%q, %q) = %q, want %q", tt.input, tt.name, got, tt.want)
		}
	}
}
