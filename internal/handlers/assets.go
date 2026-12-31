package handlers

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

var (
	assetMu   sync.Mutex
	assetVers = map[string]string{}
)

// assetURL adds a content hash to a /static URL so browsers fetch the new
// file after a deploy instead of reusing a cached copy of the old one.
func assetURL(p string) string {
	assetMu.Lock()
	defer assetMu.Unlock()
	if v, ok := assetVers[p]; ok {
		return v
	}
	out := p
	if rel, ok := strings.CutPrefix(p, "/static/"); ok {
		if b, err := os.ReadFile(filepath.Join("web", "static", filepath.FromSlash(rel))); err == nil {
			sum := sha256.Sum256(b)
			out = p + "?v=" + hex.EncodeToString(sum[:])[:10]
		}
	}
	assetVers[p] = out
	return out
}
