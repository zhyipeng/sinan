//go:build windows && (amd64 || arm64) && !native_webview2loader

package uihost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func inside(t *testing.T, base, path string) bool {
	t.Helper()
	rel, err := filepath.Rel(base, path)
	return err == nil && rel != "." && !strings.HasPrefix(rel, "..")
}

func TestWebviewProfilePrefersUserCache(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("LocalAppData", cache)
	base := filepath.Join(t.TempDir(), "webview2")
	SetWebviewProfileBase(base)
	defer SetWebviewProfileBase("")

	folder, err := createWebviewProfileFolder()
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(folder)
	want := filepath.Join(cache, "Sinan", "webview2")
	if !inside(t, want, folder) {
		t.Fatalf("profile folder %q not under user cache %q", folder, want)
	}
}

// A confined dev instance may be unable to write the user cache directory; the
// host-provided writable base keeps isolated views available.
func TestWebviewProfileFallsBackToHostBase(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(blocked, []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LocalAppData", blocked)
	base := filepath.Join(t.TempDir(), "webview2")
	SetWebviewProfileBase(base)
	defer SetWebviewProfileBase("")

	folder, err := createWebviewProfileFolder()
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(folder)
	if !inside(t, base, folder) {
		t.Fatalf("profile folder %q not under host base %q", folder, base)
	}
}

func TestWebviewProfileReportsUnwritableLocations(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(blocked, []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LocalAppData", blocked)
	t.Setenv("TMP", filepath.Join(blocked, "tmp"))
	t.Setenv("TEMP", filepath.Join(blocked, "tmp"))
	SetWebviewProfileBase(filepath.Join(blocked, "webview2"))
	defer SetWebviewProfileBase("")

	if _, err := createWebviewProfileFolder(); err == nil {
		t.Fatal("profile folder created without any writable location")
	}
}
