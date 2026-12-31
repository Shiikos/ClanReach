package services

import "testing"

func TestStoreDomain(t *testing.T) {
	for in, want := range map[string]string{
		"https://www.facebook.com/SampleJewelry/":     "",
		"http://m.facebook.com/profile.php?id=1":      "",
		"https://www.instagram.com/samplebodyart?x=1": "",
		"https://linktr.ee/shop":                      "",
		"https://sites.google.com/view/shop":          "",
		"https://facebook.com:443/shop":               "",
		"https://myshopify.com":                       "",
		"https://my-shop.myshopify.com/pages/x":       "my-shop.myshopify.com",
		"https://www.Example.com/path":                "example.com",
		"https://notfacebook.com":                     "notfacebook.com",
		"https://xx.com":                              "xx.com",
		"":                                            "",
	} {
		if got := StoreDomain(in); got != want {
			t.Errorf("StoreDomain(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSameAddress(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"209 Ohio Ave N", "209 Ohio Ave N, Live Oak, FL 32064, USA", true},
		{"201 E STUART AVE,LAKE WALES,FL 33853", "201 E Stuart Ave, Lake Wales", true},
		{"209 Ohio Ave N", "210 Ohio Ave N", false},
		{"209", "209 Ohio Ave N", false},
		{"", "", false},
	} {
		if got := SameAddress(c.a, c.b); got != c.want {
			t.Errorf("SameAddress(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

func TestDuplicateGroupsIgnoreSharedPlatforms(t *testing.T) {
	rows := []DuplicateScanRow{
		{AccountID: 1, DisplayName: "A", Website: "https://facebook.com/a"},
		{AccountID: 2, DisplayName: "B", Website: "https://facebook.com/b", Domain: "facebook.com"},
	}
	if g := FindDuplicateGroups(rows); len(g) != 0 {
		t.Fatalf("Facebook 主页不该算重复: %+v", g)
	}
}

func TestProspectCandidatesOnFacebookStaySeparate(t *testing.T) {
	got := MergeProspectCandidates([]ProspectCandidate{
		{StoreName: "A", Website: "https://facebook.com/a", Domain: "facebook.com"},
		{StoreName: "B", Website: "https://facebook.com/b", Domain: "facebook.com"},
	}, nil)
	if len(got) != 2 {
		t.Fatalf("应留下 2 家，实际 %d", len(got))
	}
}
