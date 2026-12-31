package services

import "testing"

func TestTrackingPixelURL(t *testing.T) {
	got := TrackingPixelURL("https://example.com/", "abc-123")
	want := "https://example.com/track/abc-123.png"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestTrackingPixelHTML(t *testing.T) {
	got := TrackingPixelHTML("https://example.com", "tok-uuid")
	want := `<img src="https://example.com/track/tok-uuid.png" width="1" height="1" alt="" border="0" style="width:1px;height:1px;border:0;" />`
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestInjectTrackingPixelAppendsWhenNoBodyTag(t *testing.T) {
	body := "<p>Hello</p>"
	got := InjectTrackingPixel(body, "https://example.com", "tok")
	want := body + TrackingPixelHTML("https://example.com", "tok")
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestInjectTrackingPixelInsertsBeforeBodyClose(t *testing.T) {
	body := "<html><body><p>Hi</p></body></html>"
	got := InjectTrackingPixel(body, "https://example.com", "tok")
	pixel := TrackingPixelHTML("https://example.com", "tok")
	want := "<html><body><p>Hi</p>" + pixel + "</body></html>"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
