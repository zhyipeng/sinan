package uihost

import "sync/atomic"

// webviewProfileRoot is the host-provided directory for the shared WebView2
// environment. It is used only when that directory can accept new entries;
// otherwise the platform falls back to the user cache and the temp directory.
// Platforms without the embedded Windows WebView2 ignore it.
var webviewProfileRoot atomic.Value

// SetWebviewProfileRoot records the host-owned directory for the shared
// WebView2 browser profile. Call it before embedded views are created; later
// calls affect only environments created afterwards.
func SetWebviewProfileRoot(dir string) { webviewProfileRoot.Store(dir) }

func webviewProfileRootDir() string {
	dir, _ := webviewProfileRoot.Load().(string)
	return dir
}
