package services

import (
	"fmt"
	"regexp"
	"strings"
)

// 「容易拿到回复」的开发信写法。所有 AI 写信的提示词都用这一套，
// 规则检查（CheckReplyReadiness）也按同样的标准打分。
const replyFocusedRules = `目标：让对方愿意回一句话（回复率），而不是点击或下单。请严格遵守：
- 主题：2–6 个英文单词，像同事之间的邮件；不要全大写、感叹号、emoji、价格或促销词（free, discount, % off, limited, guarantee, act now 等）
- 正文总长 50–120 个英文单词，2–4 个短段落；不要写 "I hope this email finds you well" 之类的客套开头
- 第一句就说对方：根据官网信息具体提到对方店铺/品类里的一个点，让对方看出这不是群发
- 只讲一个对对方有用的价值点，用对方能感受到的结果来说（比如帮他们的门店做什么），不要堆产品参数
- 结尾只问一个很容易回答的问题，对方用一句话或 yes/no 就能回（例如 "Would it be worth sending you a few samples?"）；不要直接约电话会议，不要给多个选择
- 首封信不放链接、不放图片、不提附件，签名只写名字和公司；这样更不容易进垃圾箱
- 语气平实、像真人写的，不要营销腔`

// ReplyCheck 是对一封邮件「容易拿到回复」程度的规则检查结果。
type ReplyCheck struct {
	Score  int      `json:"score"`  // 0–100
	Issues []string `json:"issues"` // 需要改的地方，中文
	Good   []string `json:"good"`   // 已经做得好的地方
	Words  int      `json:"words"`
}

var (
	reTag       = regexp.MustCompile(`(?s)<[^>]+>`)
	reLink      = regexp.MustCompile(`(?i)<a\s[^>]*href=`)
	reBareURL   = regexp.MustCompile(`(?i)https?://`)
	reImg       = regexp.MustCompile(`(?i)<img\s`)
	reWord      = regexp.MustCompile(`[A-Za-z0-9'’-]+|[\p{Han}]`)
	reEmoji     = regexp.MustCompile(`[\x{1F300}-\x{1FAFF}\x{2600}-\x{27BF}]`)
	reParaSplit = regexp.MustCompile(`(?i)</p>|<br\s*/?>|\n`)
	spamWords   = []string{"free", "discount", "% off", "limited time", "guarantee", "act now", "buy now", "order now",
		"click here", "best price", "cheap", "winner", "risk-free", "100%", "urgent", "special offer", "deal"}
	staleOpeners = []string{"i hope this email finds you well", "i hope you are doing well", "i hope this finds you well",
		"my name is", "i am writing to", "dear sir", "to whom it may concern"}
)

func htmlToPlain(html string) string {
	t := reParaSplit.ReplaceAllString(html, "\n")
	t = reTag.ReplaceAllString(t, " ")
	r := strings.NewReplacer("&nbsp;", " ", "&amp;", "&", "&lt;", "<", "&gt;", ">", "&#39;", "'", "&quot;", `"`)
	return r.Replace(t)
}

// CheckReplyReadiness 按 replyFocusedRules 给一封信打分，不调用 AI。
func CheckReplyReadiness(subject, html string) ReplyCheck {
	var c ReplyCheck
	score := 100
	bad := func(pts int, msg string) {
		score -= pts
		c.Issues = append(c.Issues, msg)
	}

	subj := strings.TrimSpace(subject)
	subjLower := strings.ToLower(subj)
	subjWords := len(strings.Fields(subj))
	switch {
	case subj == "":
		bad(15, "还没有主题")
	case subjWords > 8 || len([]rune(subj)) > 60:
		bad(10, fmt.Sprintf("主题太长（%d 个词），建议 2–6 个词，像同事之间的邮件", subjWords))
	default:
		c.Good = append(c.Good, "主题长度合适")
	}
	if strings.Contains(subj, "!") || reEmoji.MatchString(subj) || (len(subj) > 4 && subj == strings.ToUpper(subj) && strings.ToLower(subj) != subj) {
		bad(10, "主题里有感叹号、emoji 或全大写，看起来像广告")
	}

	plain := htmlToPlain(html)
	lower := strings.ToLower(plain)
	c.Words = len(reWord.FindAllString(plain, -1))
	switch {
	case c.Words > 180:
		bad(20, fmt.Sprintf("正文太长（约 %d 词），建议 50–120 词，对方一眼能看完", c.Words))
	case c.Words > 120:
		bad(10, fmt.Sprintf("正文偏长（约 %d 词），建议压到 120 词以内", c.Words))
	case c.Words < 30:
		bad(5, "正文太短，对方看不出你能帮他什么")
	default:
		c.Good = append(c.Good, "正文长度合适")
	}

	var spam []string
	for _, w := range spamWords {
		if strings.Contains(subjLower, w) || strings.Contains(lower, w) {
			spam = append(spam, w)
		}
	}
	if len(spam) > 0 {
		bad(min(20, 5*len(spam)), "有容易被当成推销或进垃圾箱的词："+strings.Join(spam, "、"))
	}
	for _, o := range staleOpeners {
		if strings.Contains(lower, o) {
			bad(5, "开头是套话（"+o+"），建议第一句直接说对方店铺的具体情况")
			break
		}
	}

	links := len(reLink.FindAllString(html, -1))
	if links == 0 {
		links = len(reBareURL.FindAllString(plain, -1))
	}
	if links > 0 {
		bad(min(15, 8*links), fmt.Sprintf("首封信里有 %d 个链接，容易进垃圾箱，也会让对方去点链接而不是回信", links))
	}
	if n := len(reImg.FindAllString(html, -1)); n > 0 {
		bad(10, fmt.Sprintf("有 %d 张图片，首封信建议纯文字", n))
	}

	// 结尾要有一个容易回答的问题。
	lines := strings.Split(strings.TrimSpace(plain), "\n")
	tail := ""
	for i := len(lines) - 1; i >= 0 && len(tail) < 400; i-- {
		tail = lines[i] + "\n" + tail
	}
	questions := strings.Count(plain, "?")
	switch {
	case !strings.Contains(tail, "?"):
		bad(20, "结尾没有提问。最好用一个对方一句话就能回答的问题收尾，比如 “Would it be worth sending you a few samples?”")
	case questions > 2:
		bad(5, fmt.Sprintf("问题太多（%d 个），只留结尾一个", questions))
	default:
		c.Good = append(c.Good, "结尾有一个问题，方便对方回复")
	}
	if strings.Contains(lower, "call") && (strings.Contains(lower, "schedule") || strings.Contains(lower, "book") || strings.Contains(lower, "minutes")) {
		bad(5, "直接约电话会议门槛太高，首封信先问一个简单问题")
	}
	if !strings.Contains(subj+html, "[Name]") {
		c.Issues = append(c.Issues, "没有用 [Name] 称呼对方（可选，有名字时更像真人写的）")
	}

	c.Score = max(0, min(100, score))
	return c
}

// RewriteForReplies 让 AI 按 replyFocusedRules 改写一封信，返回新主题和 HTML 正文。
func (c *DeepSeekClient) RewriteForReplies(subject, html, productContext, senderName string) (string, string, error) {
	if strings.TrimSpace(c.APIKey) == "" {
		return "", "", fmt.Errorf("未配置 AI 秘钥")
	}
	check := CheckReplyReadiness(subject, html)
	prompt := fmt.Sprintf(`你是一位擅长写 B2B 外贸开发信的销售。请把下面这封英文开发信改写成更容易收到回复的版本。

%s

其他要求：
- 保留原信的核心卖点和事实，不要编造原文和产品介绍里没有的数据、价格、客户名
- 原文里的 [Name] 占位符要保留（用于称呼对方）；没有的话在开头用 "Hi [Name]," 称呼
- 规则检查发现的问题：%s
- 落款发信人：%s

输出格式（不要用 Markdown 代码块，不要任何解释）：
第一行 "Subject: xxx"
第二行起是正文 HTML，只用 <p> 和 <br>

我的产品介绍（参考，可为空）：
%s

原主题：%s
原正文 HTML：
%s`, replyFocusedRules, strings.Join(check.Issues, "；"), fallbackSender(senderName), productContext, subject, html)
	w := c.ForWriting()
	out, err := w.chat(prompt, w.modelName())
	if err != nil {
		return "", "", err
	}
	out = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(out), "```html"), "```"))
	out = strings.TrimSpace(strings.TrimPrefix(out, "```"))
	newSubject, body := ParseColdEmailSubjectBody(out, subject)
	if !strings.Contains(body, "<p") {
		body = plainParagraphs(body)
	}
	return newSubject, body, nil
}

func fallbackSender(name string) string {
	if strings.TrimSpace(name) == "" {
		return "（保留原信的落款）"
	}
	return name
}

func plainParagraphs(text string) string {
	var b strings.Builder
	for _, p := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n\n") {
		if p = strings.TrimSpace(p); p != "" {
			b.WriteString("<p>" + strings.ReplaceAll(p, "\n", "<br>") + "</p>")
		}
	}
	return b.String()
}
