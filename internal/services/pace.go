package services

import (
	"sync"
	"time"
)

// 同一个邮箱同时发几轮时，共用一个速度，免得超过邮箱服务商的上限。
var (
	paceMu   sync.Mutex
	paceNext = map[string]time.Time{}
)

// waitTurn 等到这个邮箱可以发下一封。
func waitTurn(m *Mailer, interval time.Duration) {
	if m == nil {
		return
	}
	key := m.Host + "|" + m.User + "|" + m.From
	paceMu.Lock()
	now := time.Now()
	at := paceNext[key]
	if at.Before(now) {
		at = now
	}
	paceNext[key] = at.Add(interval)
	paceMu.Unlock()
	time.Sleep(time.Until(at))
}
