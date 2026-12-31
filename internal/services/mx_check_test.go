package services

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

func TestUndeliverableDomains(t *testing.T) {
	oldMX, oldHost := LookupMXFunc, LookupHostFunc
	defer func() { LookupMXFunc, LookupHostFunc = oldMX, oldHost }()
	nf := &net.DNSError{Err: "no such host", IsNotFound: true}
	LookupMXFunc = func(_ context.Context, d string) ([]*net.MX, error) {
		switch d {
		case "good-shop.test":
			return []*net.MX{{Host: "mx.good-shop.test."}}, nil
		case "flaky-shop.test":
			return nil, errors.New("i/o timeout")
		case "nullmx-shop.test":
			return []*net.MX{{Host: "."}}, nil
		}
		return nil, nf
	}
	LookupHostFunc = func(_ context.Context, d string) ([]string, error) {
		if d == "aonly-shop.test" {
			return []string{"1.2.3.4"}, nil
		}
		return nil, nf
	}
	bad := UndeliverableDomains([]string{"a@good-shop.test", "b@flaky-shop.test", "c@dead-shop.test", "d@aonly-shop.test", "e@nullmx-shop.test", "f@gmail.com"}, 5*time.Second)
	if !bad["dead-shop.test"] || !bad["nullmx-shop.test"] || len(bad) != 2 {
		t.Fatalf("got %v", bad)
	}
}
