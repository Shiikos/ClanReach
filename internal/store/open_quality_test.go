package store

import (
	"fmt"
	"testing"
	"time"
)

const chromeUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36"

func TestClassifyOpenEvent(t *testing.T) {
	sent := time.Now().Add(-time.Hour)
	justSent := time.Now().Add(-3 * time.Second)
	self := map[string]bool{"9.9.9.9": true}
	cases := []struct {
		name, ip, ua string
		sentAt       *time.Time
		want         string
	}{
		{"真人", "1.2.3.4", chromeUA, &sent, OpenKindHuman},
		{"Gmail 代理算真人", "66.1.1.1", "Mozilla/5.0 (via ggpht.com GoogleImageProxy)", &sent, OpenKindHuman},
		{"苹果预加载", "104.28.1.1", "Mozilla/5.0", &sent, OpenKindPrefetch},
		{"脚本", "3.3.3.3", "got (https://github.com/sindresorhus/got)", &sent, OpenKindScanner},
		{"发出几秒内", "1.2.3.4", chromeUA, &justSent, OpenKindScanner},
		{"自己这边", "9.9.9.9", chromeUA, &sent, OpenKindSelf},
		{"空 UA", "1.2.3.4", "", &sent, OpenKindScanner},
	}
	for _, c := range cases {
		if got := classifyOpenEvent(c.ip, c.ua, c.sentAt, time.Now(), self); got != c.want {
			t.Errorf("%s: got %s want %s", c.name, got, c.want)
		}
	}
}

func markSentHourAgo(t *testing.T, st *Store, campaignID int64) {
	t.Helper()
	if _, err := st.db.Exec(`UPDATE recipients SET status = 'sent', sent_at = datetime('now', '-1 hour') WHERE campaign_id = ?`, campaignID); err != nil {
		t.Fatal(err)
	}
}

// 苹果预加载只算「可能打开」，不算确认打开，也不加意向分。
func TestPrefetchIsOnlyPossibleOpen(t *testing.T) {
	st := newTestStore(t)
	id := newCampaignWithRecipients(t, st, "a@example.com")
	markSentHourAgo(t, st, id)
	list, _ := st.ListRecipients(id)
	res, err := st.RecordOpen(list[0].ID, "104.28.1.1", "Mozilla/5.0")
	if err != nil || !res.Recorded || res.Kind != OpenKindPrefetch || res.FirstConfirmed {
		t.Fatalf("unexpected: %+v %v", res, err)
	}
	stats, _ := st.GetCampaignStats(id)
	if stats.Read != 0 || stats.PossiblyRead != 1 {
		t.Fatalf("应为 0 确认打开、1 可能打开: %+v", stats)
	}
}

// 同一个 IP 打开了 5 个以上不同收件人的信，是自己这边在看，重算后不再算打开。
func TestSelfOpensExcludedAfterRecompute(t *testing.T) {
	st := newTestStore(t)
	var emails []string
	for i := 0; i < 6; i++ {
		emails = append(emails, fmt.Sprintf("c%d@example.com", i))
	}
	id := newCampaignWithRecipients(t, st, emails...)
	markSentHourAgo(t, st, id)
	list, _ := st.ListRecipients(id)
	for _, r := range list {
		if _, err := st.RecordOpen(r.ID, "113.80.146.97", chromeUA); err != nil {
			t.Fatal(err)
		}
	}
	// 一个真实客户从自己的网络打开。
	if _, err := st.db.Exec(`UPDATE read_events SET opened_at = datetime('now', '-2 hours') WHERE recipient_id = ?`, list[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordOpen(list[0].ID, "8.8.4.4", chromeUA); err != nil {
		t.Fatal(err)
	}

	if err := st.RecomputeOpenQuality(); err != nil {
		t.Fatal(err)
	}
	stats, _ := st.GetCampaignStats(id)
	if stats.Read != 1 {
		t.Fatalf("只有从客户自己网络打开的 1 个算确认打开: %+v", stats)
	}
	after, _ := st.ListRecipients(id)
	if after[1].Status != "sent" || after[1].FirstReadAt != nil {
		t.Fatalf("只被自己打开过的收件人应回到已发送: %+v", after[1])
	}
}

// 点击算确认打开（图片被屏蔽时也能统计到），发出几秒内的点击是安全扫描，不算。
func TestClickCountsAsOpen(t *testing.T) {
	st := newTestStore(t)
	id := newCampaignWithRecipients(t, st, "a@example.com", "b@example.com")
	markSentHourAgo(t, st, id)
	list, _ := st.ListRecipients(id)

	res, err := st.RecordClick(list[0].ID, "https://shop.example.com", "1.2.3.4", chromeUA)
	if err != nil || res.Kind != OpenKindHuman || !res.FirstClick {
		t.Fatalf("unexpected: %+v %v", res, err)
	}
	if _, err := st.db.Exec(`UPDATE recipients SET sent_at = datetime('now', '-2 seconds') WHERE id = ?`, list[1].ID); err != nil {
		t.Fatal(err)
	}
	if res, _ := st.RecordClick(list[1].ID, "https://shop.example.com", "40.1.1.1", chromeUA); res.Kind != OpenKindScanner {
		t.Fatalf("发出几秒内的点击应算扫描: %+v", res)
	}
	stats, _ := st.GetCampaignStats(id)
	if stats.Clicked != 1 || stats.Read != 1 {
		t.Fatalf("应为 1 点击、1 确认打开: %+v", stats)
	}
}
