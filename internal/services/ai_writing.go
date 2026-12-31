package services

import (
	"encoding/json"
	"fmt"
	"strings"
)

// WriteOpener 按店名、城市和网站写一句英文个性化开头（分析用模型，便宜）。
func (c *DeepSeekClient) WriteOpener(store, city, country, website, brand, research string) (string, error) {
	if c.APIKey == "" {
		return "", fmt.Errorf("AI 没有配置")
	}
	in := CurrentIndustry()
	place := strings.TrimSpace(strings.Trim(strings.Join([]string{city, country}, ", "), ", "))
	prompt := fmt.Sprintf(`Write ONE short, natural English opening sentence for a cold email to %s.
It should sound like a real person who looked at their store, e.g. "%s"
Rules: max 30 words; mention the store name%s; no flattery clichés, no emojis, no greeting (no "Hi"), no sign-off; do not invent awards or facts you cannot infer.
Return only the sentence.

Store name: %s
Location: %s
Website: %s
Our brand (for context, do not pitch here): %s%s`, article(in.Customer), in.OpenerExample, map[bool]string{true: " and city", false: ""}[place != ""], store, place, website, truncateRunes(brand, 300), ResearchBlock(research))
	out, err := c.chat(prompt, c.modelName())
	if err != nil {
		return "", err
	}
	return cleanOneLine(out), nil
}

// RewriteAction 是写信页「让 AI 帮忙」的几种改法。
const (
	RewriteDraft     = "draft"     // 按由头起草一版
	RewriteNative    = "native"    // 改得更地道
	RewriteShorter   = "shorter"   // 缩短一点
	RewriteTranslate = "translate" // 中文写，翻成英文
	RewriteFollowup  = "followup"  // 按首封写一封跟进信
)

// RewriteEmail 用写信模型改主题和正文。正文是 HTML；保留 {名字} {店名} {国家} {个性化开头} 占位符。
func (c *DeepSeekClient) RewriteEmail(action, purpose, subject, htmlBody, brand, sender, note string) (string, string, error) {
	w := c.ForWriting()
	if w.APIKey == "" {
		return "", "", fmt.Errorf("AI 没有配置，请先到设置里填 AI 密钥")
	}
	var task string
	switch action {
	case RewriteDraft:
		task = "Draft a new cold email from scratch for this purpose: " + purpose + ". Use the current text (if any) only as reference."
	case RewriteNative:
		task = "Rewrite the email so it reads like a native English speaker wrote it. Keep the meaning, keep it about the same length."
	case RewriteShorter:
		task = "Make the email noticeably shorter (aim for under 90 words) while keeping the key point and the call to action."
	case RewriteTranslate:
		task = "The email is written in Chinese (or mixed). Translate it into natural, native-sounding business English. Keep the structure."
	case RewriteFollowup:
		task = "Write a short follow-up (under 70 words) to the email below, for people who have not replied. Do not repeat the whole pitch; add one new small reason to reply. Subject should be \"Re: \" plus the original subject. Do not include the {个性化开头} line in a follow-up."
	default:
		return "", "", fmt.Errorf("不认识的改法")
	}
	if strings.TrimSpace(note) != "" {
		task += " Extra instruction from the user: " + note
	}
	prompt := fmt.Sprintf(`You write B2B cold emails for %s. A typical recipient is %s.
%s

Hard rules:
- Start with "Hi {名字}," on its own paragraph, then "{个性化开头}" on its own paragraph (these are placeholders the system fills in per recipient; keep them exactly as written).
- You may also use {店名} (store name). Do not invent other placeholders, prices, booth numbers or facts; leave [展位号]-style brackets as they are.
- Plain, friendly, specific. One clear question as the call to action. No "I hope this email finds you well".
- Sign off with the sender name: %s
- Output JSON only: {"subject": "...", "html": "<p>...</p>"} using simple <p>, <br>, <b>, <a> tags.

Brand info: %s

Current subject: %s
Current body (HTML):
%s`, article(CurrentIndustry().Supplier), article(CurrentIndustry().Shop), task, firstNonEmptyStr(sender, "the sender"), truncateRunes(brand, 800), subject, htmlBody)
	raw, err := w.chat(prompt, w.modelName())
	if err != nil {
		return "", "", err
	}
	var out struct {
		Subject string `json:"subject"`
		HTML    string `json:"html"`
	}
	if err := json.Unmarshal([]byte(extractJSONObject(raw)), &out); err != nil || strings.TrimSpace(out.HTML) == "" {
		return "", "", fmt.Errorf("AI 返回的内容看不懂，请再试一次")
	}
	if strings.TrimSpace(out.Subject) == "" {
		out.Subject = subject
	}
	return strings.TrimSpace(out.Subject), strings.TrimSpace(out.HTML), nil
}

// DraftReplyTo 按客户回信起草一封回复（纯文本，英文），写信模型。
func (c *DeepSeekClient) DraftReplyTo(customerMsg, ourOriginal, brand, sender, note, research string) (string, error) {
	w := c.ForWriting()
	if w.APIKey == "" {
		return "", fmt.Errorf("AI 没有配置")
	}
	prompt := fmt.Sprintf(`You are replying to %s who answered our cold email. Write a short, warm, specific reply in English (plain text, no markdown).
Answer what they asked; if they want prices, catalogues or samples, say we will send them (do not invent numbers); if they are not interested, thank them politely.
Use their first name if it is clear from their message. Sign off as: %s
%s
Return only the reply text.

Their message:
%s

Our original email (for context):
%s

Brand info: %s%s`, article(CurrentIndustry().Customer), firstNonEmptyStr(sender, "the team"), map[bool]string{true: "Extra instruction: " + note, false: ""}[strings.TrimSpace(note) != ""],
		truncateRunes(customerMsg, 3000), truncateRunes(stripTags(ourOriginal), 1500), truncateRunes(brand, 500), ResearchBlock(research))
	out, err := w.chat(prompt, w.modelName())
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// ComposeForOne 按一句话的意思给一家店写一封信（纯文本，英文），写信模型。
func (c *DeepSeekClient) ComposeForOne(intent, store, name, history, brand, sender, style, research string) (string, string, error) {
	w := c.ForWriting()
	if w.APIKey == "" {
		return "", "", fmt.Errorf("AI 没有配置")
	}
	greet := "Hi " + firstNonEmptyStr(FirstName(name), "there") + ","
	prompt := fmt.Sprintf(`Write a short English email to %s.
What I want to say (may be Chinese): %s
%s
The recipient's store (they are the retailer, not us): %s
Start with: %s
Recent history with them: %s
Our own brand, which we write on behalf of (never call ourselves by the store's name): %s
Sign off as: %s
Keep it under 120 words, plain and specific, one clear question at the end. No markdown.
Output JSON only: {"subject": "...", "body": "plain text with \n line breaks"}%s`, article(CurrentIndustry().Customer), intent, style, store, greet, firstNonEmptyStr(history, "none"), truncateRunes(brand, 600), firstNonEmptyStr(sender, "the team"), ResearchBlock(research))
	raw, err := w.chat(prompt, w.modelName())
	if err != nil {
		return "", "", err
	}
	var out struct {
		Subject string `json:"subject"`
		Body    string `json:"body"`
	}
	if err := json.Unmarshal([]byte(extractJSONObject(raw)), &out); err != nil || strings.TrimSpace(out.Body) == "" {
		return "", "", fmt.Errorf("AI 返回的内容看不懂，请再试一次")
	}
	return strings.TrimSpace(out.Subject), strings.TrimSpace(out.Body), nil
}

func extractJSONObject(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	if i := strings.Index(s, "{"); i >= 0 {
		if j := strings.LastIndex(s, "}"); j > i {
			return s[i : j+1]
		}
	}
	return s
}

func cleanOneLine(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "\"“”")
	if i := strings.Index(s, "\n"); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	return s
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func firstNonEmptyStr(v ...string) string {
	for _, s := range v {
		if strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func stripTags(s string) string {
	var b strings.Builder
	in := false
	for _, r := range s {
		switch {
		case r == '<':
			in = true
		case r == '>':
			in = false
			b.WriteRune(' ')
		case !in:
			b.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// ResearchBlock 把这家店存下的调研结论放进写信提示里。只许用里面写明的事实，不许编。
func ResearchBlock(report string) string {
	report = researchConclusions(report)
	if report == "" {
		return ""
	}
	return "\n\nWhat we learned when we researched this store earlier (may be in Chinese). Use it to make the email specific to them: what they sell, their style, and the angle it suggests. " +
		"Only use facts that are stated here; do not invent anything, and do not mention that we researched them.\n" +
		truncateRunes(report, 2500)
}

// researchConclusions 去掉调研报告里的联系方式表和说明行，只留对写信有用的结论（卖什么、风格、匹配度、怎么切入）。
func researchConclusions(report string) string {
	var out []string
	skip := false
	for _, line := range strings.Split(strings.ReplaceAll(report, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "#") {
			skip = strings.Contains(t, "联系方式") || strings.Contains(strings.ToLower(t), "contact")
			if strings.HasPrefix(t, "# ") {
				continue
			}
		}
		if skip || strings.HasPrefix(t, ">") {
			continue
		}
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
