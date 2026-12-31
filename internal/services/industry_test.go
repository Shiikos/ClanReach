package services

import (
	"os"
	"strings"
	"testing"

	"clanreach/internal/models"
)

// 老测试都是按珠宝店写的，统一用珠宝模板跑；要测别的行业用 withIndustry。
func TestMain(m *testing.M) {
	SetIndustry(NewIndustry(IndustryJewelry, "", ""))
	os.Exit(m.Run())
}

func withIndustry(t *testing.T, in Industry) {
	t.Helper()
	old := CurrentIndustry()
	SetIndustry(in)
	t.Cleanup(func() { SetIndustry(old) })
}

func TestGenericIndustryHasNoJewelry(t *testing.T) {
	withIndustry(t, NewIndustry("", "", ""))
	cust := models.Customer{StoreName: "Blue Door", Website: "https://bluedoor.test", Address: "1 Main St", Country: "US"}
	texts := append(buildSearchQueries(cust), BuildProspectSearchQueries("USA", "Texas")...)
	texts = append(texts, buildPlacesTextQuery(cust))
	s := &storeSearch{c: StoreClues{Name: "Blue Door", Address: "1 Main St, Reno, NV 89501"}}
	s.k = s.c.keys()
	texts = append(texts, s.queries()...)
	texts = append(texts, s.placeQuery(), s.note())
	texts = append(texts, buildPersonalizedCampaignEmailPrompt(PersonalizedCampaignEmailOpts{CampaignBrief: "b"}))
	for _, q := range texts {
		if strings.TrimSpace(q) == "" || strings.Contains(strings.ToLower(q), "jewel") || strings.Contains(q, "珠宝") {
			t.Errorf("通用行业里不该有珠宝，也不该是空的: %q", q)
		}
	}
	if CurrentIndustry().PlaceType != "" || len(CurrentIndustry().Seasons) != 0 {
		t.Error("通用行业不该限制地图类型，也没有采购季")
	}
}

func TestCustomIndustry(t *testing.T) {
	in := NewIndustry(IndustryJewelry, " home  decor ", "gift shop")
	if in.Goods != "home decor" || in.Shop != "gift shop" || in.Customer != "gift shop" || in.Supplier != "home decor supplier" || in.PlaceType != "" || in.Seasons != nil {
		t.Fatalf("%+v", in)
	}
	if !in.ownPlace("Reno Home Decor", nil) || in.ownPlace("Reno Bakery", nil) {
		t.Fatal("应按店名里有没有卖的东西判断")
	}
	if article("independent shop") != "an independent shop" || article("gift shop") != "a gift shop" {
		t.Fatal("冠词不对")
	}
}

func TestScheduleTimezone(t *testing.T) {
	t.Cleanup(func() { _ = SetScheduleTimezone("") })
	if ScheduleZoneLabel() != "北京时间" || STODefaultHour() != 22 {
		t.Fatal(ScheduleZoneLabel(), STODefaultHour())
	}
	for _, bad := range []string{"Mars/Base", "Local"} {
		if SetScheduleTimezone(bad) == nil || ScheduleLocation().String() != DefaultTimezone {
			t.Fatalf("%s 应报错，而且不改原来的时区", bad)
		}
	}
	if err := SetScheduleTimezone("Asia/Kolkata"); err != nil {
		t.Fatal(err)
	}
	if ScheduleZoneLabel() != "Asia/Kolkata 时间" || STODefaultHour() != 19 {
		t.Fatal(ScheduleZoneLabel(), STODefaultHour())
	}
	at, err := ParseScheduledAt("2026-01-02T09:00")
	if err != nil || at.UTC().Format("15:04") != "03:30" {
		t.Fatal(at, err)
	}
}
