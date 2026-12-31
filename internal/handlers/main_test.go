package handlers

import (
	"os"
	"testing"

	"clanreach/internal/services"
)

// 找店的测试都是按珠宝店写的，用珠宝模板跑。
func TestMain(m *testing.M) {
	services.SetIndustry(services.NewIndustry(services.IndustryJewelry, "", ""))
	os.Exit(m.Run())
}
