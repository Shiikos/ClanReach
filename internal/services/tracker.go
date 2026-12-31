package services

import (
	"fmt"
	"strings"

	"github.com/google/uuid"
)

func NewTrackingToken() string {
	return uuid.New().String()
}

func TrackingPixelHTML(baseURL, token string) string {
	return fmt.Sprintf(
		`<img src="%s" width="1" height="1" alt="" border="0" style="width:1px;height:1px;border:0;" />`,
		TrackingPixelURL(baseURL, token),
	)
}

func InjectTrackingPixel(htmlBody, baseURL, token string) string {
	pixel := TrackingPixelHTML(baseURL, token)
	body := strings.TrimSpace(htmlBody)
	if strings.Contains(strings.ToLower(body), "</body>") {
		return strings.Replace(body, "</body>", pixel+"</body>", 1)
	}
	return body + pixel
}

func TrackingPixelURL(baseURL, token string) string {
	return fmt.Sprintf("%s/track/%s.png", strings.TrimRight(baseURL, "/"), token)
}

func IsLocalBaseURL(baseURL string) bool {
	u := strings.ToLower(strings.TrimSpace(baseURL))
	return strings.Contains(u, "localhost") || strings.Contains(u, "127.0.0.1")
}

// Transparent1x1GIF is a standard 43-byte transparent GIF.
var Transparent1x1GIF = []byte{
	0x47, 0x49, 0x46, 0x38, 0x39, 0x61, 0x01, 0x00, 0x01, 0x00,
	0x80, 0x00, 0x00, 0xff, 0xff, 0xff, 0x00, 0x00, 0x00, 0x21,
	0xf9, 0x04, 0x01, 0x00, 0x00, 0x00, 0x00, 0x2c, 0x00, 0x00,
	0x00, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00, 0x02, 0x02, 0x44,
	0x01, 0x00, 0x3b,
}
