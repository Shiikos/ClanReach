package store

import (
	"fmt"
	"testing"

	"clanreach/internal/models"
)

// 容易并错的店：网址都是 Facebook 主页，或者店名相近。店名、网址、电话都是编的。
type mergeCase struct{ name, website, phone, address, state string }

var facebookStores = []mergeCase{
	{"Shoreline Jewelry, Inc.", "https://www.facebook.com/sampleshoreline/", "2125550100", "100 Sample Rd G2, Sarasota, FL 34233", "FL"},
	{"Pines Mountain Gifts & Books", "https://www.facebook.com/p/Pines-mountain-Gifts-and-Books-100000000000011/", "2125550101", "", "NY"},
	{"Zia's Elevated Jewelry & Gifts", "https://www.facebook.com/profile.php?id=100000000000012", "2125550102", "", "NM"},
	{"Hartwell Jewelers, Inc.", "https://www.facebook.com/Hartwell-Jewelers-Inc-200000000000013/", "2125550103", "", "GA"},
	{"Bluebird Cards & Gifts", "https://www.facebook.com/samplebluebird/", "2125550104", "", "NY"},
	{"QRS Tattoo", "https://www.facebook.com/profile.php?id=100000000000014", "2125550105", "", "IL"},
	{"Walden's Jewelers", "https://www.facebook.com/sample.walden.jewelers/", "2125550106", "", "GA"},
	{"Lovely Avenue", "https://www.facebook.com/samplelovelyavenue/", "2125550107", "", "WA"},
	{"The Maple Tree", "https://www.facebook.com/samplemapletree/", "2125550108", "", "MS"},
	{"Orville Originals Fine Jewelry", "http://www.facebook.com/100000000015", "2125550109", "", "TX"},
	{"McTavish's Jewelry", "https://www.facebook.com/samplemctavish/", "2125550110", "", "AL"},
	{"Goodwin Jewelers", "https://www.facebook.com/SampleGoodwin/", "2125550111", "", "SD"},
	{"Rowan's Jewelry", "https://www.facebook.com/p/Rowans-Jewelry-100000000000016/", "2125550112", "", "MT"},
	{"Moss & Company / We Frame Art", "https://www.facebook.com/samplemosscompany/", "2125550113", "", "MS"},
	{"Quill's Jewelry", "https://www.facebook.com/SampleQuills/", "2125550114", "200 Sample Ave, Lubbock, TX 79401", "TX"},
}

var similarNameStores = []mergeCase{
	{"Robert's Jewelers", "https://robertsjewelers.test", "2135550100", "", "GA"},
	{"Alberts & Co. Jewelers", "https://albertsco.test", "2135550101", "", "GA"},
	{"Marlow Jeweler", "https://marlowjeweler.test", "2135550102", "", "OH"},
	{"Marlow Jewelers", "https://marlowjewelersnm.test", "2135550103", "", "NM"},
	{"EASTON JEWELERS INC.", "https://www.eastonjewelers.test/", "2135550104", "", "FL"},
	{"East End Jewelers", "https://eastendjewelers.test", "2135550105", "", "KY"},
	{"Daniel & Son's Jewelers", "https://danielandsonsjewelers.test", "2135550106", "", "NV"},
	{"Daniel's Fine Jewelers", "https://danielsfinejewelers.test/", "2135550107", "", "LA"},
}

func seedStores(t *testing.T, s *Store, list []mergeCase) []int64 {
	t.Helper()
	var ids []int64
	for i, c := range list {
		// 和正式库一样：域名列是空的（表格直接导入的老数据）。
		res, err := s.db.Exec(`INSERT INTO accounts (display_name, website, phone, address, state, country, match_status) VALUES (?, ?, ?, ?, ?, 'USA', 'imported')`,
			c.name, c.website, c.phone, c.address, c.state)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		if _, err := s.CreateContact(&models.Contact{AccountID: id, Email: fmt.Sprintf("p%d@gmail.com", i), ManagerName: fmt.Sprintf("P%d", i), Score: 50}); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

func checkStoresApart(t *testing.T, s *Store, list []mergeCase, ids []int64) {
	t.Helper()
	for i, c := range list {
		a, err := s.GetAccountByID(ids[i])
		if err != nil {
			t.Fatalf("%s 被删了: %v", c.name, err)
		}
		if a.DisplayName != c.name || a.Website != c.website || a.Phone != c.phone || a.Address != c.address || a.State != c.state {
			t.Errorf("%s 的资料被改了: %+v", c.name, a)
		}
		ct, err := s.GetContactByEmail(fmt.Sprintf("p%d@gmail.com", i))
		if err != nil || ct.AccountID != ids[i] {
			t.Errorf("%s 的联系人跑到店 %d 去了 (%v)", c.name, ct.AccountID, err)
		}
	}
}

func TestExistingStoresNeverMerge(t *testing.T) {
	for name, list := range map[string][]mergeCase{"facebook": facebookStores, "similar names": similarNameStores} {
		t.Run(name, func(t *testing.T) {
			row := func(i int, c mergeCase) ImportRowInput {
				return ImportRowInput{RowNum: i + 1, Email: fmt.Sprintf("p%d@gmail.com", i), StoreName: c.name, Website: c.website,
					Phone: c.phone, Address: c.address, State: c.state, Country: "USA"}
			}
			s := newTestStore(t)
			ids := seedStores(t, s, list)
			// 新建轮次：每个收件人都会走一遍 UpsertCustomer，正反两种顺序都不能并。
			for n := 0; n < 2*len(list); n++ {
				i := n
				if n >= len(list) {
					i = 2*len(list) - 1 - n
				}
				r := row(i, list[i])
				if err := s.UpsertCustomer(&models.Customer{Email: r.Email, StoreName: r.StoreName, Website: r.Website, Phone: r.Phone, Address: r.Address, State: r.State, Country: r.Country}); err != nil {
					t.Fatal(err)
				}
			}
			checkStoresApart(t, s, list, ids)
			// 客户表导入、在客户页保存资料也一样。
			var rows []ImportRowInput
			for i, c := range list {
				rows = append(rows, row(i, c))
				if err := s.EnrichAccount(ids[i], models.Account{DisplayName: c.name, Website: c.website}); err != nil {
					t.Fatal(err)
				}
			}
			if _, _, err := s.ImportContacts(rows); err != nil {
				t.Fatal(err)
			}
			checkStoresApart(t, s, list, ids)
		})
	}
}

// 名单里的新店：网址是 Facebook，或者店名和老店相近，都要各自新建。
func TestNewListRowsStayApart(t *testing.T) {
	for name, list := range map[string][]mergeCase{"facebook": facebookStores, "similar names": similarNameStores} {
		t.Run(name, func(t *testing.T) {
			s := newTestStore(t)
			seen := map[int64]string{}
			for i, c := range list {
				e := fmt.Sprintf("n%d@gmail.com", i)
				// 只有店名和网址，最容易误判。
				if err := s.UpsertCustomer(&models.Customer{Email: e, StoreName: c.name, Website: c.website, Country: "USA"}); err != nil {
					t.Fatal(err)
				}
				ct, _ := s.GetContactByEmail(e)
				if other := seen[ct.AccountID]; other != "" {
					t.Errorf("%s 并进了 %s", c.name, other)
				}
				seen[ct.AccountID] = c.name
			}
		})
	}
}

func TestUpsertFillsBlanksOnly(t *testing.T) {
	s := newTestStore(t)
	ids := seedStores(t, s, []mergeCase{{"Old Name", "", "2125550100", "", "NY"}})
	if err := s.UpsertCustomer(&models.Customer{Email: "p0@gmail.com", StoreName: "New Name", ManagerName: "Someone", Website: "https://old-name.com", Phone: "3105550199", State: "CA"}); err != nil {
		t.Fatal(err)
	}
	a, _ := s.GetAccountByID(ids[0])
	if a.DisplayName != "Old Name" || a.Phone != "2125550100" || a.State != "NY" || a.Website != "https://old-name.com" || a.Domain != "old-name.com" {
		t.Fatalf("已有资料应不变，只补网址: %+v", a)
	}
	if c, _ := s.GetContactByEmail("p0@gmail.com"); c.ManagerName != "P0" || c.Phone != "3105550199" {
		t.Fatalf("联系人已有的名字不该改，空着的电话该补: %+v", c)
	}
}

func TestResolveStoreForNewContact(t *testing.T) {
	s := newTestStore(t)
	id, err := s.CreateAccount(&models.Account{DisplayName: "Golden Boutique", Website: "https://golden-test.com", Phone: "2125550100", Address: "12 Main St, Albany, NY 12207", State: "NY", Country: "USA"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		why  string
		in   models.Customer
		same bool
	}{
		{"官网一样", models.Customer{Email: "a@gmail.com", Website: "www.golden-test.com/about"}, true},
		{"公司邮箱", models.Customer{Email: "a@golden-test.com"}, true},
		{"电话一样", models.Customer{Email: "a@gmail.com", Phone: "(212) 555-0100"}, true},
		{"店名相近且地址一样", models.Customer{Email: "a@gmail.com", StoreName: "Goldens Boutique", Address: "12 Main St."}, true},
		{"只有店名", models.Customer{Email: "a@gmail.com", StoreName: "Golden Boutique"}, false},
		{"店名地址一样但电话不同", models.Customer{Email: "a@gmail.com", StoreName: "Golden Boutique", Address: "12 Main St", Phone: "3105550199"}, false},
		{"官网一样但州不同（分店）", models.Customer{Email: "a@gmail.com", Website: "https://golden-test.com", State: "FL"}, false},
		{"电话一样但官网不同", models.Customer{Email: "a@gmail.com", Phone: "2125550100", Website: "https://other-test.com"}, false},
	} {
		acc, ok := s.FindStoreForCustomer(c.in)
		if ok != c.same || (ok && acc.ID != id) {
			t.Errorf("%s: 得到 %v (店 %d)，应为 %v", c.why, ok, acc.ID, c.same)
		}
	}
	// 分店照建，网址保留，两家分开。
	if err := s.UpsertCustomer(&models.Customer{Email: "branch@gmail.com", StoreName: "Golden Boutique", Website: "https://golden-test.com", State: "FL", Country: "USA"}); err != nil {
		t.Fatal(err)
	}
	c, _ := s.GetCustomerByEmail("branch@gmail.com")
	if c.AccountID == id || c.Website != "https://golden-test.com" {
		t.Fatalf("分店应该单独建店并保留网址: %+v", c)
	}
}

// 当初只有一个邮箱的占位店，后来对上了真店：人搬过去，占位店删掉。有评级或备注的不删。
func TestPlaceholderStoreJoinsRealStore(t *testing.T) {
	s := newTestStore(t)
	real, _ := s.CreateAccount(&models.Account{DisplayName: "Real Store", Website: "https://real-test.com"})
	for i, keep := range []bool{false, true} {
		e := fmt.Sprintf("x%d@gmail.com", i)
		if err := s.UpsertCustomer(&models.Customer{Email: e}); err != nil {
			t.Fatal(err)
		}
		before, _ := s.GetContactByEmail(e)
		if keep {
			if _, err := s.db.Exec(`UPDATE accounts SET notes = '展会上聊过' WHERE id = ?`, before.AccountID); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.UpsertCustomer(&models.Customer{Email: e, Website: "https://real-test.com"}); err != nil {
			t.Fatal(err)
		}
		if after, _ := s.GetContactByEmail(e); after.AccountID != real {
			t.Fatalf("应搬到真店，实际 %d", after.AccountID)
		}
		if _, err := s.GetAccountByID(before.AccountID); (err == nil) != keep {
			t.Fatalf("占位店 keep=%v err=%v", keep, err)
		}
	}
}
