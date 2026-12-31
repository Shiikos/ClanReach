package services

import "testing"

func TestCampaignSchedulerAcquireBlocksSecondBatch(t *testing.T) {
	cs := NewCampaignScheduler(nil, nil)

	if !cs.acquire(7) {
		t.Fatal("首次占用应成功")
	}
	if cs.acquire(7) {
		t.Fatal("同一活动在发送中时不应再次占用")
	}
	if !cs.acquire(8) {
		t.Fatal("其他活动不应被阻塞")
	}

	cs.release(7)
	if !cs.acquire(7) {
		t.Fatal("释放后应可再次占用")
	}
}

func TestThrottledInterval(t *testing.T) {
	tests := []struct {
		in   int
		want int
	}{
		{0, MinSendIntervalMs},
		{200, MinSendIntervalMs},
		{MinSendIntervalMs, MinSendIntervalMs},
		{5000, 5000},
	}
	for _, tt := range tests {
		if got := throttledInterval(tt.in); got != tt.want {
			t.Errorf("throttledInterval(%d) = %d, want %d", tt.in, got, tt.want)
		}
	}
}

// #5：手动发送以前按 200ms 一封发，会超过 Microsoft 365 每分钟 30 封的上限。
func TestManualSendIntervalIsThrottled(t *testing.T) {
	if got := throttledInterval(200); got < 2000 {
		t.Fatalf("默认 200ms 的发送间隔应被放慢到至少 2000ms，实际 %d", got)
	}
}
