package services

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

// 通话助手：打电话时把对方说的话一句一句认出来、翻译，再给两条建议回复。
//
// 声音来源：tracker 转发的两路声音，HiDeck → 浏览器是对方，浏览器 → HiDeck 是我（麦克风），
// 都是 8kHz μ-law，每 20ms 一帧。两路分开切句、识别，所以知道每句话是谁说的。
// 切句：按音量判断有没有人说话，对方停顿约 0.7 秒就算一句说完，这一句整段送去识别。
// 识别用 DeepSeek（不支持边说边出字，所以每句话说完一两秒后整句出现）。

// AssistLine 是对方说的一句话。
type AssistLine struct {
	ID     int    `json:"id"`
	AtMs   int64  `json:"at_ms"`  // 从开始听算起的毫秒数
	Text   string `json:"text"`   // 原话
	Trans  string `json:"trans"`  // 翻译：中文原话 → 英文；其他语言 → 中文
	Trans2 string `json:"trans2"` // 中英以外的语言再给一份英文
	Lang   string `json:"lang"`   // 语言代码：zh / en / es / ja …（AI 认出来的）
	Who    string `json:"who"`    // them 对方 / me 我
}

// AssistTranslation 是一句话的语言和中英两份翻译（原话本身是哪种就留空哪份）。
type AssistTranslation struct {
	Lang string `json:"lang"`
	Zh   string `json:"zh"`
	En   string `json:"en"`
}

const (
	SpeakerThem = "them"
	SpeakerMe   = "me"
)

type assistSeg struct {
	pcm []int16
	who string
	at  time.Duration
}

// AssistReply 是一条建议回复。
type AssistReply struct {
	Say  string `json:"say"`  // 照着说的话
	Mean string `json:"mean"` // 中文意思（说的就是中文时留空）
}

// AssistEvent 推给浏览器的事件。
type AssistEvent struct {
	Type    string        `json:"type"` // speaking / idle / line / thinking / suggest / error / end
	Line    *AssistLine   `json:"line,omitempty"`
	Replies []AssistReply `json:"replies,omitempty"`
	Message string        `json:"message,omitempty"`
}

// AssistDeps 是助手要用的外部服务，每通电话开始时按当时的设置取一次。
type AssistDeps struct {
	Transcribe func(wav []byte) (string, error)
	Translate  func(text string) (AssistTranslation, error)
	// Suggest 给建议回复；accountID 是这通电话打给哪家店（可能是 0）。
	Suggest func(accountID int64, purpose string, lines []AssistLine, avoid []AssistReply) ([]AssistReply, error)
	// Save 存下一句（翻译好以后调用一次）。
	Save func(logID, accountID int64, l AssistLine)
}

// CallAssist 管所有正在进行的通话助手。
type CallAssist struct {
	mu       sync.Mutex
	sessions map[string]*AssistSession
}

func NewCallAssist() *CallAssist { return &CallAssist{sessions: map[string]*AssistSession{}} }

// Start 给一条声音通道开助手，返回喂对方声音、我的声音的两个函数（马上返回，不阻塞转发）。
func (a *CallAssist) Start(mediaID, lease string, deps AssistDeps) (them, me func([]byte)) {
	s := &AssistSession{
		mediaID:  mediaID,
		lease:    lease,
		deps:     deps,
		frames:   make(chan []byte, 400),
		framesMe: make(chan []byte, 400),
		segs:     make(chan assistSeg, 8),
		segsMe:   make(chan assistSeg, 8),
		subs:     map[chan AssistEvent]struct{}{},
	}
	a.mu.Lock()
	if old := a.sessions[mediaID]; old != nil {
		old.finish()
	}
	a.sessions[mediaID] = s
	a.mu.Unlock()
	go s.vadLoop(s.frames, s.segs, SpeakerThem)
	go s.vadLoop(s.framesMe, s.segsMe, SpeakerMe)
	var ww sync.WaitGroup
	ww.Add(2)
	go func() { defer ww.Done(); s.worker(s.segs) }()
	go func() { defer ww.Done(); s.worker(s.segsMe) }()
	go func() {
		ww.Wait()
		s.mu.Lock()
		s.speaking = false
		s.emitLocked(AssistEvent{Type: "end"})
		s.mu.Unlock()
	}()
	return func(b []byte) { s.push(s.frames, b) }, func(b []byte) { s.push(s.framesMe, b) }
}

// Get 找到一通电话的助手；lease 不对就当没有。
func (a *CallAssist) Get(mediaID, lease string) *AssistSession {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.sessions[mediaID]
	if s == nil || s.lease != lease {
		return nil
	}
	return s
}

// Bind 记下这通电话的通话记录和店铺（拨号成功后调用）。
func (a *CallAssist) Bind(mediaID string, logID, accountID int64, purpose string) {
	a.mu.Lock()
	s := a.sessions[mediaID]
	a.mu.Unlock()
	if s == nil {
		return
	}
	s.mu.Lock()
	s.logID, s.accountID, s.purpose = logID, accountID, purpose
	s.mu.Unlock()
}

// Finish 声音通道关了：把最后一句处理完，过两分钟再删掉。
func (a *CallAssist) Finish(mediaID string) {
	a.mu.Lock()
	s := a.sessions[mediaID]
	a.mu.Unlock()
	if s == nil {
		return
	}
	s.finish()
	time.AfterFunc(2*time.Minute, func() {
		a.mu.Lock()
		if a.sessions[mediaID] == s {
			delete(a.sessions, mediaID)
		}
		a.mu.Unlock()
	})
}

// AssistSession 是一通电话的助手。
type AssistSession struct {
	mediaID, lease string
	deps           AssistDeps
	frames         chan []byte // 对方
	framesMe       chan []byte // 我
	segs           chan assistSeg
	segsMe         chan assistSeg

	mu        sync.Mutex
	listening bool // 浏览器开始看文字稿后才听（拨号、响铃时的声音不算）
	startAt   time.Time
	closed    bool
	logID     int64
	accountID int64
	purpose   string // 拨号前写的通话目的
	lines     []AssistLine
	replies   []AssistReply
	speaking  bool // 浏览器上显示「对方在说话」
	vadActive bool // 正在说
	pending   int  // 说完了、还在识别的句子
	seq       int
	subs      map[chan AssistEvent]struct{}
	sugTimer  *time.Timer
	sugGen    int
	once      sync.Once
}

func (s *AssistSession) push(ch chan []byte, b []byte) {
	s.mu.Lock()
	ok := s.listening && !s.closed
	s.mu.Unlock()
	if !ok {
		return
	}
	select {
	case ch <- b:
	default: // 处理不过来就丢，不能拖慢通话声音
	}
}

func (s *AssistSession) finish() {
	s.once.Do(func() {
		s.mu.Lock()
		s.closed = true
		if s.sugTimer != nil {
			s.sugTimer.Stop()
		}
		s.mu.Unlock()
		close(s.frames)
		close(s.framesMe)
	})
}

// Subscribe 浏览器来看文字稿：先补发已有的句子和建议，之后有新的就推。
func (s *AssistSession) Subscribe() (chan AssistEvent, func()) {
	ch := make(chan AssistEvent, 64)
	s.mu.Lock()
	if !s.listening {
		s.listening = true
		s.startAt = time.Now()
		// 写了通话目的：一接通就先给两句开场白
		if strings.TrimSpace(s.purpose) != "" && len(s.replies) == 0 {
			go s.SuggestNow(false)
		}
	}
	for i := range s.lines {
		l := s.lines[i]
		ch <- AssistEvent{Type: "line", Line: &l}
	}
	if len(s.replies) > 0 {
		ch <- AssistEvent{Type: "suggest", Replies: append([]AssistReply(nil), s.replies...)}
	}
	if s.closed {
		ch <- AssistEvent{Type: "end"}
	}
	s.subs[ch] = struct{}{}
	s.mu.Unlock()
	return ch, func() {
		s.mu.Lock()
		delete(s.subs, ch)
		s.mu.Unlock()
	}
}

func (s *AssistSession) emit(ev AssistEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emitLocked(ev)
}

func (s *AssistSession) emitLocked(ev AssistEvent) {
	for ch := range s.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

// ---------- 切句 ----------

const (
	vadFrame      = 160 // 20ms
	vadPreRoll    = 10  // 说话前多带 200ms
	vadStartRun   = 3   // 连续 60ms 有声音才算开口
	vadEndSilence = 35  // 停 700ms 算一句说完
	vadMinVoiced  = 15  // 有声音不到 300ms 的不送（咳嗽、杂音）
	vadMaxFrames  = 1250
)

func frameRMS(pcm []int16) float64 {
	if len(pcm) == 0 {
		return 0
	}
	var sum float64
	for _, v := range pcm {
		f := float64(v)
		sum += f * f
	}
	return math.Sqrt(sum / float64(len(pcm)))
}

// vadLoop 给一路声音切句；只有对方那一路会推「对方在说话」、挡住建议。
func (s *AssistSession) vadLoop(frames chan []byte, out chan assistSeg, who string) {
	defer close(out)
	them := who == SpeakerThem
	var (
		pending  []int16 // 不满一帧的余数
		pre      [][]int16
		seg      []int16
		inSpeech bool
		run      int
		silent   int
		voiced   int
		noise    = 150.0
	)
	setSpeaking := func(v bool) {
		if !them {
			return
		}
		s.mu.Lock()
		s.vadActive = v
		if v && s.sugTimer != nil {
			s.sugTimer.Stop() // 对方又开口了：等这句说完再给建议
		}
		s.refreshSpeakingLocked()
		s.mu.Unlock()
	}
	flush := func() {
		if voiced >= vadMinVoiced && len(seg) > 0 {
			// 去掉结尾大部分静音，留 200ms
			keep := len(seg) - (silent-10)*vadFrame
			if silent > 10 && keep > 0 && keep < len(seg) {
				seg = seg[:keep]
			}
			s.mu.Lock()
			at := time.Duration(0)
			if !s.startAt.IsZero() {
				at = time.Since(s.startAt) - time.Duration(len(seg)/8+silent*20)*time.Millisecond
			}
			if them {
				s.pending++
			}
			s.mu.Unlock()
			select {
			case out <- assistSeg{pcm: seg, who: who, at: at}:
			default:
				if them {
					s.mu.Lock()
					s.pending--
					s.mu.Unlock()
				}
			}
		}
		seg, voiced, silent = nil, 0, 0
	}
	for b := range frames {
		pending = append(pending, ULawToPCM(b)...)
		for len(pending) >= vadFrame {
			f := append([]int16(nil), pending[:vadFrame]...)
			pending = pending[vadFrame:]
			e := frameRMS(f)
			thr := math.Max(350, noise*3)
			speech := e > thr
			if !inSpeech {
				// 只在没人说话时慢慢跟着背景噪音走
				if e < noise {
					noise = noise*0.7 + e*0.3
				} else {
					noise = noise*0.995 + e*0.005
				}
				pre = append(pre, f)
				if len(pre) > vadPreRoll {
					pre = pre[1:]
				}
				if speech {
					run++
				} else {
					run = 0
				}
				if run >= vadStartRun {
					inSpeech = true
					for _, p := range pre {
						seg = append(seg, p...)
					}
					pre = nil
					voiced, silent, run = vadStartRun, 0, 0
					setSpeaking(true)
				}
				continue
			}
			seg = append(seg, f...)
			if speech {
				voiced++
				silent = 0
			} else {
				silent++
			}
			if silent >= vadEndSilence {
				inSpeech = false
				flush()
				setSpeaking(false)
			} else if len(seg) >= vadMaxFrames*vadFrame {
				// 一口气说太久：先切一段送去识别，接着听
				silent = 0
				flush()
			}
		}
	}
	if inSpeech {
		flush()
		setSpeaking(false)
	}
}

// refreshSpeakingLocked：对方在说话，或者有句子还在识别，就显示「对方在说话」。
func (s *AssistSession) refreshSpeakingLocked() {
	v := s.vadActive || s.pending > 0
	if v == s.speaking {
		return
	}
	s.speaking = v
	t := "idle"
	if v {
		t = "speaking"
	}
	s.emitLocked(AssistEvent{Type: t})
}

// ---------- 识别、翻译、建议 ----------

func (s *AssistSession) worker(segs chan assistSeg) {
	for seg := range segs {
		them := seg.who == SpeakerThem
		done := func() {
			if !them {
				return
			}
			s.mu.Lock()
			s.pending--
			s.refreshSpeakingLocked()
			s.mu.Unlock()
		}
		text, err := s.deps.Transcribe(PCMToWAV(seg.pcm, 8000))
		if err != nil {
			done()
			s.emit(AssistEvent{Type: "error", Message: err.Error()})
			continue
		}
		text = cleanASRText(text)
		if text == "" {
			done()
			continue
		}
		at := seg.at
		if at < 0 {
			at = 0
		}
		s.mu.Lock()
		s.seq++
		l := AssistLine{ID: s.seq, AtMs: at.Milliseconds(), Text: text, Lang: detectLang(text), Who: seg.who}
		s.lines = append(s.lines, l)
		s.emitLocked(AssistEvent{Type: "line", Line: &l})
		s.mu.Unlock()
		done()
		go s.translate(l)
		if them {
			s.scheduleSuggest()
		}
	}
}

func (s *AssistSession) translate(l AssistLine) {
	tr, err := s.deps.Translate(l.Text)
	if err != nil {
		s.emit(AssistEvent{Type: "error", Message: "翻译失败：" + err.Error()})
	}
	lang := strings.ToLower(strings.TrimSpace(tr.Lang))
	if lang == "" {
		lang = l.Lang
	}
	if strings.HasPrefix(lang, "zh") || lang == "yue" {
		if lang != "yue" {
			lang = "zh"
		}
	}
	zh, en := strings.TrimSpace(tr.Zh), strings.TrimSpace(tr.En)
	var t1, t2 string
	switch {
	case lang == "zh" || lang == "yue":
		t1 = en
	case lang == "en":
		t1 = zh
	default:
		t1, t2 = zh, en
	}
	s.mu.Lock()
	for i := range s.lines {
		if s.lines[i].ID == l.ID {
			s.lines[i].Lang, s.lines[i].Trans, s.lines[i].Trans2 = lang, t1, t2
			l = s.lines[i]
		}
	}
	logID, accountID := s.logID, s.accountID
	s.emitLocked(AssistEvent{Type: "line", Line: &l})
	s.mu.Unlock()
	if s.deps.Save != nil {
		s.deps.Save(logID, accountID, l)
	}
}

// scheduleSuggest：对方说完一句、停一下没再开口，就给建议。
func (s *AssistSession) scheduleSuggest() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if s.sugTimer != nil {
		s.sugTimer.Stop()
	}
	s.sugGen++
	gen := s.sugGen
	s.sugTimer = time.AfterFunc(600*time.Millisecond, func() {
		s.mu.Lock()
		busy := s.vadActive || gen != s.sugGen
		s.mu.Unlock()
		if !busy {
			s.SuggestNow(false)
		}
	})
}

// SuggestNow 马上给一批建议；more=true 表示「换一批」，避开刚给过的。
func (s *AssistSession) SuggestNow(more bool) {
	s.mu.Lock()
	s.sugGen++
	gen := s.sugGen
	lines := append([]AssistLine(nil), s.lines...)
	var avoid []AssistReply
	if more {
		avoid = append(avoid, s.replies...)
	}
	accountID, purpose := s.accountID, s.purpose
	s.emitLocked(AssistEvent{Type: "thinking"})
	s.mu.Unlock()
	replies, err := s.deps.Suggest(accountID, purpose, lines, avoid)
	s.mu.Lock()
	defer s.mu.Unlock()
	if gen != s.sugGen {
		return // 等的时候又有新的一批在想了
	}
	if err != nil {
		s.emitLocked(AssistEvent{Type: "error", Message: "建议回复没出来：" + err.Error()})
		if len(s.replies) > 0 {
			s.emitLocked(AssistEvent{Type: "suggest", Replies: append([]AssistReply(nil), s.replies...)})
		}
		return
	}
	s.replies = replies
	s.emitLocked(AssistEvent{Type: "suggest", Replies: append([]AssistReply(nil), replies...)})
}

// cleanASRText 去掉首尾空白和只有标点的结果。
func cleanASRText(t string) string {
	t = strings.TrimSpace(t)
	for _, r := range t {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return t
		}
	}
	return ""
}

// detectLang：汉字占多数算中文，否则按英文处理。
func detectLang(t string) string {
	var han, letters int
	for _, r := range t {
		if unicode.Is(unicode.Han, r) {
			han++
		} else if unicode.IsLetter(r) {
			letters++
		}
	}
	if han > 0 && han*2 >= letters/3 {
		return "zh"
	}
	return "en"
}

// ---------- 用 AI 翻译和出主意 ----------

// AssistTranslate 用聊天模型认出一句话是哪种语言，并翻成简体中文和英文。
func (c *DeepSeekClient) AssistTranslate(text string) (AssistTranslation, error) {
	prompt := `下面是电话里的一句话（语音识别结果，可能有小错），可能是任何语言。
1. 认出它是哪种语言，用 ISO 639-1 代码（中文 zh，粤语 yue，英语 en，西班牙语 es，葡萄牙语 pt，法语 fr……）。
2. 翻译成简体中文（zh）和自然的英文（en），口语化、意思准确。原话已经是中文就把 zh 留空，已经是英文就把 en 留空。
只输出 JSON，不要解释：{"lang":"es","zh":"…","en":"…"}

` + text
	out, err := c.chat(prompt, c.modelName())
	if err != nil {
		return AssistTranslation{}, err
	}
	return parseAssistTranslation(out), nil
}

func parseAssistTranslation(raw string) AssistTranslation {
	raw = strings.TrimSpace(raw)
	if i, j := strings.Index(raw, "{"), strings.LastIndex(raw, "}"); i >= 0 && j > i {
		var t AssistTranslation
		if json.Unmarshal([]byte(raw[i:j+1]), &t) == nil {
			return t
		}
	}
	// 没按格式回：整段当中文翻译（中文原话那边会再按 detectLang 处理）
	return AssistTranslation{Zh: strings.Trim(raw, "\"“”"), En: strings.Trim(raw, "\"“”")}
}

// AssistSuggest 根据对方说过的话和这家店的资料，给两条建议回复。
func (c *DeepSeekClient) AssistSuggest(storeContext, sender, brand, purpose string, lines []AssistLine, avoid []AssistReply) ([]AssistReply, error) {
	var tb strings.Builder
	start := 0
	if len(lines) > 16 {
		start = len(lines) - 16
	}
	ordered := append([]AssistLine(nil), lines[start:]...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].AtMs < ordered[j].AtMs })
	for _, l := range ordered {
		sec := l.AtMs / 1000
		who := "Store"
		if l.Who == SpeakerMe {
			who = "Salesperson"
		}
		fmt.Fprintf(&tb, "[%02d:%02d] %s: %s\n", sec/60, sec%60, who, l.Text)
	}
	transcript := tb.String()
	if transcript == "" {
		transcript = "（对方还没开口，电话刚接通）\n"
	}
	avoidText := ""
	if len(avoid) > 0 {
		var ab strings.Builder
		for _, r := range avoid {
			ab.WriteString("- " + r.Say + "\n")
		}
		avoidText = "\nThe salesperson wants different options. Do NOT repeat these earlier suggestions:\n" + ab.String()
	}
	prompt := fmt.Sprintf(`You are coaching a salesperson during a LIVE phone call with %s (a potential wholesale customer).
The call is transcribed by speech recognition below (may contain small errors). "Store" is the customer, "Salesperson" is the person you are coaching.

Salesperson: %s
About our company (from the salesperson's settings): %s

Goal of THIS call (written by the salesperson before dialing; this matters most):
%s

Store info (introduction, research, past emails):
%s

Conversation so far (oldest first):
%s%s
Write exactly 2 different replies the salesperson could say right now. Always write "say" in English, whatever language the store speaks (the store may speak Spanish, Chinese or anything else).
- Spoken style, short (max 35 words), friendly and confident. Reply to the store's latest words; don't repeat what the salesperson already said.
- Every reply must serve the goal of this call above: answer the store, then steer back toward that goal and its concrete next step. Don't push products or offers the goal doesn't mention.
- Use the store info and our company info to make the reply specific to this store (its style, location, what it sells), not generic.
- Be friendly and natural, never pushy.
- Never invent facts. Only when the store asks about prices, minimum order, lead time, discounts or other facts not given above, put a short Chinese placeholder in square brackets where the number goes, e.g. [起订量], [交期天数]. Do not use placeholders otherwise.
- "mean" must be a faithful Simplified Chinese translation of "say", sentence by sentence (not a summary or explanation).
Output JSON only: {"replies":[{"say":"...","mean":"..."},{"say":"...","mean":"..."}]}`,
		article(CurrentIndustry().Shop), firstNonEmptyStr(sender, "the salesperson"), truncateRunes(firstNonEmptyStr(brand, article(CurrentIndustry().Supplier)), 2000),
		firstNonEmptyStr(strings.TrimSpace(purpose), "(not given: aim for sending our catalog and a follow-up)"),
		firstNonEmptyStr(storeContext, "(no details)"), transcript, avoidText)
	out, err := c.chat(prompt, c.modelName())
	if err != nil {
		return nil, err
	}
	return parseAssistReplies(out)
}

func parseAssistReplies(raw string) ([]AssistReply, error) {
	raw = strings.TrimSpace(raw)
	i, j := strings.Index(raw, "{"), strings.LastIndex(raw, "}")
	if i < 0 || j <= i {
		return nil, fmt.Errorf("AI 返回的不是 JSON: %s", truncateForError(raw))
	}
	var out struct {
		Replies []AssistReply `json:"replies"`
	}
	if err := json.Unmarshal([]byte(raw[i:j+1]), &out); err != nil {
		return nil, fmt.Errorf("看不懂 AI 返回的建议: %w", err)
	}
	var res []AssistReply
	for _, r := range out.Replies {
		r.Say, r.Mean = strings.TrimSpace(r.Say), strings.TrimSpace(r.Mean)
		if r.Say != "" {
			res = append(res, r)
		}
		if len(res) == 2 {
			break
		}
	}
	if len(res) == 0 {
		return nil, fmt.Errorf("AI 没给出建议")
	}
	return res, nil
}
