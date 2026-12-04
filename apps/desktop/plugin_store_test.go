package main

import (
	"os"
	"path/filepath"
	"testing"

	"sinan/internal/kernel"
)

func TestWritableScratchDirPrefersWritableCandidate(t *testing.T) {
	root := t.TempDir()
	blocked := filepath.Join(root, "blocked")
	if err := os.WriteFile(blocked, []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	scratch := filepath.Join(root, "scratch")
	if got := writableScratchDir(filepath.Join(blocked, "store"), scratch); got != scratch {
		t.Fatalf("writableScratchDir = %q, want %q", got, scratch)
	}
	if info, err := os.Stat(scratch); err != nil || !info.IsDir() {
		t.Fatalf("chosen directory missing: %v", err)
	}
}

func TestWritableScratchDirPrefersFirstCandidate(t *testing.T) {
	first := filepath.Join(t.TempDir(), "first")
	second := filepath.Join(t.TempDir(), "second")
	if got := writableScratchDir(first, second); got != first {
		t.Fatalf("writableScratchDir = %q, want %q", got, first)
	}
	if _, err := os.Stat(second); !os.IsNotExist(err) {
		t.Fatal("later candidate created despite writable first")
	}
}

func TestWritableScratchDirRejectsEmptyCandidates(t *testing.T) {
	if got := writableScratchDir("", ""); got != "" {
		t.Fatalf("writableScratchDir = %q, want empty", got)
	}
}

// A confined dev instance may be unable to write the user cache directory;
// store downloads must still fall back to the writable plugin root.
func TestPluginStoreCacheFallsBackToPluginRoot(t *testing.T) {
	manager, err := kernel.New(filepath.Join(t.TempDir(), "plugins"))
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	blocked := filepath.Join(t.TempDir(), "blocked")
	if err = os.WriteFile(blocked, []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LocalAppData", blocked)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(blocked, "cache"))
	t.Setenv("HOME", blocked)

	h := &HostService{manager: manager}
	service, err := h.pluginStore()
	if err != nil {
		t.Fatal(err)
	}
	defer h.closePluginStore()
	want := filepath.Join(manager.Root(), ".sinan-state", "plugin-store")
	if service.CacheDir != want {
		t.Fatalf("store cache dir = %q, want %q", service.CacheDir, want)
	}
}
