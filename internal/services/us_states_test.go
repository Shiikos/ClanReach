package services

import "testing"

func TestIsUSCountry(t *testing.T) {
	for _, c := range []string{"US", "USA", "United States", "America"} {
		if !IsUSCountry(c) {
			t.Fatalf("%q should be US", c)
		}
	}
	if IsUSCountry("UK") {
		t.Fatal("UK should not be US")
	}
}

func TestUSStatesCount(t *testing.T) {
	states := USStates()
	if len(states) < 50 {
		t.Fatalf("expected at least 50 states, got %d", len(states))
	}
}
