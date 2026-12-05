//go:build windows && (amd64 || arm64) && !native_webview2loader

package uihost

import (
	"encoding/hex"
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

func TestWebviewEnvironmentDirPrefersHostRoot(t *testing.T) {
	host := t.TempDir()
	SetWebviewProfileRoot(host)
	defer SetWebviewProfileRoot("")

	dir, err := webviewEnvironmentDir()
	if err != nil {
		t.Fatal(err)
	}
	if dir != host {
		t.Fatalf("environment dir = %q, want host root %q", dir, host)
	}
}

func TestWebviewEnvironmentDirUsesUserCacheWithoutHostRoot(t *testing.T) {
	SetWebviewProfileRoot("")
	defer SetWebviewProfileRoot("")
	cache := t.TempDir()
	t.Setenv("LocalAppData", cache)
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("HOME", cache)

	dir, err := webviewEnvironmentDir()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(cache, "Sinan", "webview2")
	if dir != want {
		t.Fatalf("environment dir = %q, want user cache %q", dir, want)
	}
}

// An unwritable host root must not silently fall back to a shared cache path,
// which would let daily and dev instances contend for one profile.
func TestWebviewEnvironmentDirUsesTempInsteadOfSharedCache(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(blocked, []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	SetWebviewProfileRoot(filepath.Join(blocked, "root"))
	defer SetWebviewProfileRoot("")
	cache := t.TempDir()
	t.Setenv("LocalAppData", cache)
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("HOME", cache)
	temp := t.TempDir()
	t.Setenv("TMP", temp)
	t.Setenv("TEMP", temp)

	dir, err := webviewEnvironmentDir()
	if err != nil {
		t.Fatal(err)
	}
	if !inside(t, temp, dir) {
		t.Fatalf("environment dir = %q, want a directory under %q", dir, temp)
	}
}

func TestWebviewEnvironmentDirReportsUnwritableLocations(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(blocked, []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	SetWebviewProfileRoot(filepath.Join(blocked, "root"))
	defer SetWebviewProfileRoot("")
	t.Setenv("LocalAppData", blocked)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(blocked, "cache"))
	t.Setenv("HOME", blocked)
	t.Setenv("TMP", filepath.Join(blocked, "tmp"))
	t.Setenv("TEMP", filepath.Join(blocked, "tmp"))
	t.Setenv("TMPDIR", filepath.Join(blocked, "tmp"))

	if _, err := webviewEnvironmentDir(); err == nil {
		t.Fatal("environment dir created without a writable location")
	}
}

func TestWebviewProfileNameIsUniqueHex(t *testing.T) {
	first, second := webviewProfileName(), webviewProfileName()
	if first == second {
		t.Fatal("profile names must differ per view")
	}
	for _, name := range []string{first, second} {
		if len(name) != 17 || name[0] != 'v' {
			t.Fatalf("profile name %q must be v + 16 hex digits", name)
		}
		if _, err := hex.DecodeString(name[1:]); err != nil {
			t.Fatalf("profile name %q is not hex: %v", name, err)
		}
	}
}
