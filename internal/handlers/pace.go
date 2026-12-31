package handlers

import (
	"math/rand"
	"sync"
	"time"
)

const (
	paceMaxAtOnce = 2                // 最快同时跑几家
	paceBaseGap   = 3 * time.Second  // 两家之间至少隔多久
	paceMaxGap    = time.Minute      // 放慢后最多隔多久
	paceFirstWait = 15 * time.Second // 第一次被限流等多久，之后每次加倍
	paceMaxWait   = 15 * time.Minute
	paceSpeedUp   = 5 // 连续成功几家后快一档
)

// pace 管补信息和 AI 评级的速度：从一次一家开始，顺利就加到两家；对方说太快就停一会儿、放慢，顺利了再慢慢恢复。
type pace struct {
	mu       sync.Mutex
	now      func() time.Time
	jitter   func() float64 // 0 到 1
	running  int
	atOnce   int
	gap      time.Duration
	last     time.Time // 上一家开始或结束的时间
	until    time.Time // 停到什么时候
	slowedAt time.Time
	fails    int // 连续被限流几次
	ok       int // 连续成功几家
}

func newPace() *pace {
	return &pace{now: time.Now, jitter: rand.Float64, atOnce: 1, gap: paceBaseGap}
}

// begin 看现在能不能开始下一家；不能时返回要等多久。
func (p *pace) begin() (start time.Time, wait time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	if p.running >= p.atOnce {
		return now, time.Second
	}
	if d := p.until.Sub(now); d > 0 {
		return now, d
	}
	if d := p.last.Add(p.gap).Sub(now); !p.last.IsZero() && d > 0 {
		return now, d
	}
	p.running++
	return now, 0
}

// end 结束一家；worked 为假表示其实没有要跑的店。
func (p *pace) end(worked bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.running--
	if worked {
		p.last = p.now()
	}
}

// success 记一次成功。usedAI 为假（只补了信息）时，不能说明 AI 已经不忙了。
func (p *pace) success(usedAI bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if usedAI {
		p.fails = 0
	}
	if p.fails > 0 {
		return
	}
	if p.ok++; p.ok < paceSpeedUp {
		return
	}
	p.ok = 0
	if p.gap > paceBaseGap {
		p.gap = max(p.gap/2, paceBaseGap)
	} else if p.atOnce < paceMaxAtOnce {
		p.atOnce++
	}
}

// slowDown 放慢：一次只跑一家，间隔加倍。pause 为真时整个停一会儿，对方说了等多久就照它等，没说就每次加倍。
func (p *pace) slowDown(start time.Time, pause bool, retryAfter time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	p.ok, p.atOnce = 0, 1
	// 同时跑的另一家是放慢之前就开始的，不重复加倍。
	if p.slowedAt.IsZero() || !start.Before(p.slowedAt) {
		p.slowedAt = now
		p.gap = min(p.gap*2, paceMaxGap)
		if pause {
			p.fails++
		}
	}
	if !pause {
		return
	}
	wait := paceMaxWait
	if n := p.fails - 1; n < 6 {
		wait = min(paceFirstWait<<max(n, 0), paceMaxWait)
	}
	wait = max(wait, retryAfter)
	wait += time.Duration(p.jitter() * 0.25 * float64(wait))
	if t := now.Add(wait); t.After(p.until) {
		p.until = t
	}
}

// slow 为真时比正常慢，页面上要说一声。
func (p *pace) slow() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.gap > paceBaseGap || p.until.After(p.now())
}
