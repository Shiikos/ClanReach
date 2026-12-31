package services

import (
	"context"
	"log"
	"sync"
	"time"
)

// PollMailbox 是要收信的一个邮箱。
type PollMailbox struct {
	UserID  int64
	Account string // 邮箱地址，自己发给自己的信要跳过
	Key     string // 收信账号的标识，换账号后要变，用来给回信去重
	Store   ReplyStore
	Open    func(ctx context.Context) (MailSession, error)
}

// ReplyPollers 定时读每个人的收件箱。各读各的，一个连不上不影响别人。
type ReplyPollers struct {
	List     func() ([]PollMailbox, error)
	Classify func(subject, body string, received time.Time) ReplyClass
	Interval time.Duration

	mu      sync.Mutex
	running map[int64]bool
	failing map[int64]bool
}

func (p *ReplyPollers) Start() {
	go func() {
		for {
			p.Tick()
			time.Sleep(p.Interval)
		}
	}()
}

// Tick 检查一遍所有邮箱。上一次还没读完的跳过。返回的 WaitGroup 只有测试会等。
func (p *ReplyPollers) Tick() *sync.WaitGroup {
	var wg sync.WaitGroup
	list, err := p.List()
	if err != nil {
		log.Printf("[Reply] 读取邮箱列表失败: %v", err)
		return &wg
	}
	slots := make(chan struct{}, 5)
	for _, m := range list {
		p.mu.Lock()
		if p.running == nil {
			p.running, p.failing = map[int64]bool{}, map[int64]bool{}
		}
		if p.running[m.UserID] {
			p.mu.Unlock()
			continue
		}
		p.running[m.UserID] = true
		was := p.failing[m.UserID]
		p.mu.Unlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			one := &ReplyPoller{Store: m.Store, Open: m.Open, Account: func() string { return m.Account }, Key: m.Key, Classify: p.Classify, failing: was}
			one.runOnce()
			p.mu.Lock()
			p.running[m.UserID], p.failing[m.UserID] = false, one.failing
			p.mu.Unlock()
		}()
	}
	return &wg
}
