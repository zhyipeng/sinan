package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
)

// webviewProfileRoot is the host-owned user data folder for the shared WebView2
// browser process. The suffix separates the daily and development instances so
// both can run at once; the plugin root is only a fallback when the user cache
// is unwritable (for example a confined terminal).
func webviewProfileRoot(pluginRoot string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(pluginRoot))))
	candidates := []string{}
	if cache, err := os.UserCacheDir(); err == nil && cache != "" {
		candidates = append(candidates, filepath.Join(cache, "Sinan", "webview2-"+hex.EncodeToString(sum[:4])))
	}
	candidates = append(candidates, filepath.Join(pluginRoot, ".sinan-state", "webview2"))
	return writableScratchDir(candidates...)
}
