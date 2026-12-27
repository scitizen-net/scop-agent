package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseHotkey(t *testing.T) {
	for _, value := range []string{defaultOverlayHotkey, "Ctrl+Alt+O", "Ctrl+Shift+9", "Alt+Shift+F11", "Ctrl+Alt+Shift+PageDown", "Ctrl+Alt+Home", "Home", "O", "F12", "F24", "Alt+F4", "Shift+Num0", "Ctrl+/", "Alt+NumPlus"} {
		if _, ok := parseHotkey(value); !ok {
			t.Errorf("%q rejected", value)
		}
	}
	for _, value := range []string{"", "Alt", "Alt+Ctrl+O", "Ctrl+Ctrl+O", "Ctrl+Alt+o", "Ctrl+Alt+", "Ctrl+Alt", "F0", "F25", "Escape", "Win+O", "Alt+ґ"} {
		if _, ok := parseHotkey(value); ok {
			t.Errorf("%q accepted", value)
		}
	}
}

func TestOverlayHotkeyIsKeptByTheAgent(t *testing.T) {
	for name, step := range map[string]struct{ config, want string }{
		"new player":                 {``, defaultOverlayHotkey},
		"agent before 0.13.0":        {`{"settings":{"position":"top-left"}}`, defaultOverlayHotkey},
		"old default":                {`{"settings":{"overlay_hotkey":"Ctrl+Alt+Home"}}`, defaultOverlayHotkey},
		"key chosen on the site":     {`{"settings":{"overlay_hotkey":"Ctrl+Shift+PageUp"}}`, "Ctrl+Shift+PageUp"},
		"key turned off on the site": {`{"settings":{"overlay_hotkey":""}}`, ""},
		"damaged":                    {`{"settings":{"overlay_hotkey":"Ctrl+Nothing"}}`, defaultOverlayHotkey},
	} {
		path := filepath.Join(t.TempDir(), "config.json")
		if step.config != "" {
			if err := os.WriteFile(path, []byte(step.config), 0600); err != nil {
				t.Fatal(err)
			}
		}
		load := func() string {
			a := &Application{configPath: path}
			a.loadOverlayHotkey()
			return a.savedOverlayHotkey()
		}
		if got := load(); got != step.want {
			t.Errorf("%s: key %q, want %q", name, got, step.want)
		}
		// The site's answer replaces config.json; the key does not depend on it.
		if err := os.WriteFile(path, []byte(`{"settings":{}}`), 0600); err != nil {
			t.Fatal(err)
		}
		if got := load(); got != step.want {
			t.Errorf("%s, next start: key %q, want %q", name, got, step.want)
		}
		for _, chosen := range []string{"Ctrl+Alt+Home", "F13", ""} {
			(&Application{configPath: path}).saveOverlayHotkey(chosen)
			if got := load(); got != chosen {
				t.Errorf("%s: saved %q, loaded %q", name, chosen, got)
			}
		}
	}
}

func TestHotkeyKeysAreDistinct(t *testing.T) {
	codes, vks := map[byte]string{}, map[byte]string{}
	for name, key := range hotkeyKeys {
		if other := codes[key.code]; other != "" || key.code == 0 {
			t.Errorf("%s and %q share code %d", name, other, key.code)
		}
		if other := vks[key.vk]; other != "" && key.vk != 0 {
			t.Errorf("%s and %s share virtual key %#x", name, other, key.vk)
		}
		codes[key.code], vks[key.vk] = name, name
	}
}
