package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWebviewProfileRootSeparatesInstances(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("LocalAppData", cache)
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("HOME", cache)
	cacheRoot, err := os.UserCacheDir()
	if err != nil || cacheRoot == "" {
		t.Fatal(err)
	}

	daily := webviewProfileRoot(filepath.Join(t.TempDir(), "daily"))
	dev := webviewProfileRoot(filepath.Join(t.TempDir(), "dev"))
	if daily == dev {
		t.Fatalf("daily and dev instances must not share a profile root: %q", daily)
	}
	for _, dir := range []string{daily, dev} {
		if dir == "" || !strings.HasPrefix(dir, filepath.Join(cacheRoot, "Sinan")) {
			t.Fatalf("profile root %q not under the user cache", dir)
		}
	}
}

// A confined dev instance may be unable to write the user cache; the plugin
// root is the host-owned fallback for the shared browser profile.
func TestWebviewProfileRootFallsBackToPluginRoot(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(blocked, []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LocalAppData", blocked)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(blocked, "cache"))
	t.Setenv("HOME", blocked)

	root := filepath.Join(t.TempDir(), "plugins")
	want := filepath.Join(root, ".sinan-state", "webview2")
	if got := webviewProfileRoot(root); got != want {
		t.Fatalf("profile root = %q, want %q", got, want)
	}
}
