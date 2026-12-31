package services

import "testing"

func TestRegionOf(t *testing.T) {
	cases := []struct{ country, state, address, wantC, wantS string }{
		{"USA", "FL", "", "US", "FL"},
		{"US", "fl", "", "US", "FL"},
		{"United States", "Florida", "", "US", "FL"},
		{"U.S.A.", "", "1 Main St, Miami, FL 33101", "US", "FL"},
		{"美国", "FL-R2", "", "US", "FL"},
		{"USA", "PR", "", "US", "PR"},
		{"Puerto Rico", "", "", "US", "PR"},
		{"USA", "", "Philipsburg, Sint Maarten", "US", ""},
		{"", "NY", "", "US", "NY"},
		{"", "", "", "", ""},
		{"Canada", "ON", "", "CA", "ON"},
		{"Australia", "WA", "", "AU", "WA"},
		{"UK", "", "", "GB", ""},
		{"Atlantis", "x  y", "", "ATLANTIS", "X Y"},
	}
	for _, c := range cases {
		gc, gs := RegionOf(c.country, c.state, c.address)
		if gc != c.wantC || gs != c.wantS {
			t.Errorf("RegionOf(%q, %q, %q) = %q, %q，应为 %q, %q", c.country, c.state, c.address, gc, gs, c.wantC, c.wantS)
		}
	}
}
