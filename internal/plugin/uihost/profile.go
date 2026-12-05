package uihost

import "sync/atomic"

// webviewProfileBase is an optional host-provided writable directory for
// per-view WebView2 user data. It is used only when the user cache directory
// cannot accept a new profile (for example a confined dev instance). Platforms
// without the embedded Windows WebView2 ignore it.
var webviewProfileBase atomic.Value

// SetWebviewProfileBase records the fallback base for isolated WebView2 user
// data. Call it before embedded views are created; later calls affect only
// views created afterwards.
func SetWebviewProfileBase(dir string) { webviewProfileBase.Store(dir) }

func webviewProfileBaseDir() string {
	dir, _ := webviewProfileBase.Load().(string)
	return dir
}
