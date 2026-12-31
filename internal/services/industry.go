package services

import (
	"strings"
	"sync/atomic"
	"time"
)

// Industry 是当前安装面向的行业。AI 提示词、搜索词和采购季都从这里取，代码里不写死某个行业。
type Industry struct {
	Key   string
	Label string // 给人看的名字

	Goods    string // 卖的东西，英文，用在搜索词里；空 = 不限行业
	Shop     string // 客户的店，例如 "jewelry store"
	Customer string // 客户是谁，例如 "jewelry retailer"
	Supplier string // 我们是谁，例如 "jewelry supplier"

	GoodsZh string // 中文提示词里用，例如「珠宝」
	ShopZh  string // 例如「珠宝店」

	PlaceType     string // Google 地图的店铺类型；空 = 不限
	OpenerExample string // 开头句的示范
	Seasons       []BuyingSeason
	storeTypes    []string // ClassifyStoreType 的哪些结果算同行业的店
}

const (
	IndustryGeneric = "generic"
	IndustryJewelry = "jewelry"
)

func genericIndustry() Industry {
	return Industry{
		Key: IndustryGeneric, Label: "通用",
		Shop: "store", Customer: "retailer", Supplier: "wholesale supplier",
		ShopZh:        "店铺",
		OpenerExample: "Loved how you mix local makers with everyday pieces at Example Store in Portland.",
	}
}

func jewelryIndustry() Industry {
	return Industry{
		Key: IndustryJewelry, Label: "珠宝",
		Goods: "jewelry", Shop: "jewelry store", Customer: "jewelry retailer", Supplier: "jewelry supplier",
		GoodsZh: "珠宝", ShopZh: "珠宝店",
		PlaceType:     "jewelry_store",
		OpenerExample: "Loved the curated pieces at Example Jewelry in Milan, especially your everyday gold stacking rings.",
		Seasons:       jewelrySeasons,
		storeTypes:    []string{storeTypeJewelry, storeTypeBridal},
	}
}

// NewIndustry 按设置生成行业：先取模板，再用使用者自己填的内容覆盖。
// goods 是卖的东西（例如 home decor），customer 是客户类型（例如 gift shop）。
func NewIndustry(template, goods, customer string) Industry {
	in := genericIndustry()
	if template == IndustryJewelry {
		in = jewelryIndustry()
	}
	goods = strings.Join(strings.Fields(goods), " ")
	customer = strings.Join(strings.Fields(customer), " ")
	if goods != "" && !strings.EqualFold(goods, in.Goods) {
		in.Goods, in.GoodsZh = goods, goods
		in.Shop, in.ShopZh = goods+" store", "卖 "+goods+" 的店"
		in.Customer, in.Supplier = goods+" retailer", goods+" supplier"
		// 换了行业，模板里的地图类型、采购季和示范句就不适用了。
		in.PlaceType, in.Seasons, in.storeTypes = "", nil, nil
		in.OpenerExample = genericIndustry().OpenerExample
	}
	if customer != "" {
		in.Shop, in.Customer, in.ShopZh = customer, customer, customer
	}
	return in
}

var currentIndustry atomic.Pointer[Industry]

// SetIndustry 换行业，启动和保存设置时调用，马上生效。
func SetIndustry(in Industry) { currentIndustry.Store(&in) }

// CurrentIndustry 返回当前行业，没设置过就是通用。
func CurrentIndustry() Industry {
	if p := currentIndustry.Load(); p != nil {
		return *p
	}
	return genericIndustry()
}

// strict 为真时，能可靠地认出同行业的店，核对时可以把别的行业排除掉。自己填的行业只能靠文字猜，不拿来排除。
func (in Industry) strict() bool { return len(in.storeTypes) > 0 }

// article 给英文名词加 a 或 an。
func article(s string) string {
	if s != "" && strings.ContainsRune("aeiouAEIOU", rune(s[0])) {
		return "an " + s
	}
	return "a " + s
}

// ownShop 判断一家店是不是同行业：先看识别出来的店铺类型，再看文字里有没有出现卖的东西。
func (in Industry) ownShop(storeType, text string) bool {
	for _, t := range in.storeTypes {
		if t == storeType {
			return true
		}
	}
	return len(in.storeTypes) == 0 && in.Goods != "" && strings.Contains(strings.ToLower(text), strings.ToLower(in.Goods))
}

// ownPlace 判断 Google 地图的一条结果是不是同行业。
func (in Industry) ownPlace(name string, types []string) bool {
	if in.PlaceType != "" {
		for _, t := range types {
			if t == in.PlaceType {
				return true
			}
		}
		return false
	}
	return in.Goods != "" && strings.Contains(strings.ToLower(name), strings.ToLower(in.Goods))
}

// BuyingSeason 是一个采购季：门店一般提前几周下单备货，开发信要赶在下单窗口之前到。
type BuyingSeason struct {
	Name     string
	Month    time.Month // 销售高峰所在月
	Day      int
	LeadDays int // 提前多少天是采购窗口开始
	Pitch    string
}

var jewelrySeasons = []BuyingSeason{
	{"情人节", time.February, 14, 70, "主推情侣款、心形和刻字款"},
	{"母亲节（美国、澳洲等）", time.May, 10, 70, "主推名字项链、生辰石和小件礼品款"},
	{"婚礼旺季", time.June, 1, 90, "主推婚戒、叠戴戒指和伴娘礼物"},
	{"返校季和秋季新品", time.September, 1, 60, "主推日常小件和秋季新色"},
	{"圣诞和年末假日季", time.December, 15, 100, "主推礼盒款、限量款和高客单价单品"},
}
