package services

import (
	"strings"
	"testing"
)

func TestFormatPlacesAPIErrorRefererBlocked(t *testing.T) {
	body := []byte(`{"error":{"code":403,"message":"Requests from referer <empty> are blocked.","status":"PERMISSION_DENIED"}}`)
	err := formatPlacesAPIError(403, body)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "HTTP 引荐来源") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestFormatPlacesAPIErrorOther(t *testing.T) {
	body := []byte(`{"error":"invalid key"}`)
	err := formatPlacesAPIError(401, body)
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), "HTTP 引荐来源") {
		t.Fatalf("should not be referer hint: %v", err)
	}
	if !strings.Contains(err.Error(), "401") {
		t.Fatalf("unexpected error: %v", err)
	}
}
