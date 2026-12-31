package services

import "testing"

func TestFirstName(t *testing.T) {
	tests := []struct {
		raw  string
		want string
	}{
		{"Yuki", "Yuki"},
		{"Yuki Tanaka", "Yuki"},
		{"Mr. Yuki Tanaka", "Yuki"},
		{"YUKI", "Yuki"},
		{"Tanaka, Yuki", "Tanaka"},
		{"张三", "张三"},
		{"", ""},
		{"  ", ""},
		{"info@example.com", ""},
		{"Yuki Jewelry Inc", ""},
		{"Acme Team", ""},
		{"owner", ""},
		{"[First Name]", ""},
		{"J", ""},
	}
	for _, tt := range tests {
		if got := FirstName(tt.raw); got != tt.want {
			t.Errorf("FirstName(%q) = %q, want %q", tt.raw, got, tt.want)
		}
	}
}

func TestNormalizeGreeting(t *testing.T) {
	tests := []struct {
		name      string
		text      string
		firstName string
		want      string
	}{
		{
			name:      "公司称呼改为联系人名字",
			text:      "<p>Hi Yuki Team,</p><p>We love your work.</p>",
			firstName: "Yuki",
			want:      "<p>Hi Yuki,</p><p>We love your work.</p>",
		},
		{
			name:      "占位符称呼且有姓名",
			text:      "<p>Hi [First Name],</p><p>Hello.</p>",
			firstName: "Yuki",
			want:      "<p>Hi Yuki,</p><p>Hello.</p>",
		},
		{
			name:      "占位符称呼且无姓名",
			text:      "<p>Hi [First Name],</p><p>Hello.</p>",
			firstName: "",
			want:      "<p>Hi there,</p><p>Hello.</p>",
		},
		{
			name:      "无姓名时保留 AI 写的正常称呼",
			text:      "<p>Hello Acme Team,</p><p>Hello.</p>",
			firstName: "",
			want:      "<p>Hello Acme Team,</p><p>Hello.</p>",
		},
		{
			name:      "保留原有称呼词",
			text:      "<p>Dear Acme Team,</p>",
			firstName: "Yuki",
			want:      "<p>Dear Yuki,</p>",
		},
		{
			name:      "称呼已正确时不改动",
			text:      "<p>Hi Yuki,</p>",
			firstName: "Yuki",
			want:      "<p>Hi Yuki,</p>",
		},
		{
			name:      "正文靠后的称呼词不受影响",
			text:      "<p>" + longFiller + longFiller + longFiller + "Dear customers, we ship worldwide.</p>",
			firstName: "Yuki",
			want:      "<p>" + longFiller + longFiller + longFiller + "Dear customers, we ship worldwide.</p>",
		},
		{
			name:      "清理正文其余占位符",
			text:      "<p>Hi Yuki,</p><p>Thanks {{first_name}}.</p>",
			firstName: "Yuki",
			want:      "<p>Hi Yuki,</p><p>Thanks Yuki.</p>",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := NormalizeGreeting(tt.text, tt.firstName); got != tt.want {
				t.Errorf("NormalizeGreeting() = %q, want %q", got, tt.want)
			}
		})
	}
}

const longFiller = "We have been following your store for a while and wanted to reach out with a short note about our new collection, which we think matches your assortment well enough to be worth a look. "

func TestReplaceSenderPlaceholders(t *testing.T) {
	got := ReplaceSenderPlaceholders("<p>Best regards,<br>[My Name]</p><p>[Your Name]</p>", "Yuki")
	want := "<p>Best regards,<br>Yuki</p><p>Yuki</p>"
	if got != want {
		t.Errorf("ReplaceSenderPlaceholders() = %q, want %q", got, want)
	}
}
