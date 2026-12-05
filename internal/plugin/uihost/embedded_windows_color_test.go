//go:build windows && (amd64 || arm64) && !native_webview2loader

package uihost

import (
	"testing"

	protocol "sinan/packages/plugin-protocol"
)

// themeBackgroundColour packs COREWEBVIEW2_COLOR{A,R,G,B} as a little-endian
// 32-bit struct: A | R<<8 | G<<16 | B<<24.
func TestThemeBackgroundColour(t *testing.T) {
	state := protocol.ThemeState{
		Light: protocol.ThemeDefinition{Tokens: map[string]string{"background": "#112233"}},
		Dark:  protocol.ThemeDefinition{Tokens: map[string]string{"background": "#0a0b0c"}},
	}
	for _, tc := range []struct {
		mode string
		want uint32
	}{
		{"light", 0x332211ff},
		{"dark", 0x0c0b0aff},
	} {
		state.Mode = tc.mode
		if got := themeBackgroundColour(state); got != tc.want {
			t.Fatalf("mode %s: got %#x want %#x", tc.mode, got, tc.want)
		}
	}
	for _, invalid := range []string{"", "not-a-colour", "#12345", "#xyzxyz"} {
		state.Mode = "light"
		state.Light.Tokens["background"] = invalid
		if got := themeBackgroundColour(state); got != 0xffffffff {
			t.Fatalf("invalid %q: got %#x want opaque white", invalid, got)
		}
	}
}
