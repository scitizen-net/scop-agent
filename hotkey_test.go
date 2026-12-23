package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestParseHotkey(t *testing.T) {
	for _, value := range []string{defaultOverlayHotkey, "Ctrl+Alt+O", "Ctrl+Shift+9", "Alt+Shift+F11", "Ctrl+Alt+Shift+PageDown"} {
		if _, ok := parseHotkey(value); !ok {
			t.Errorf("%q rejected", value)
		}
	}
	for _, value := range []string{"", "Home", "Ctrl+C", "Alt+F4", "Alt+Ctrl+O", "Ctrl+Ctrl+O", "Ctrl+Alt+o", "Ctrl+Alt+", "Ctrl+Alt", "Ctrl+Alt+F12", "Ctrl+Alt+Delete", "Ctrl+Alt+Win+O", "Ctrl+Alt+ґ"} {
		if _, ok := parseHotkey(value); ok {
			t.Errorf("%q accepted", value)
		}
	}
}

func TestOverlayHotkeyFollowsSite(t *testing.T) {
	var value interface{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		encoded, _ := json.Marshal(defaultSettings())
		var payload map[string]interface{}
		_ = json.Unmarshal(encoded, &payload)
		delete(payload, "overlay_hotkey")
		if value != nil {
			payload["overlay_hotkey"] = value
		}
		_ = json.NewEncoder(w).Encode(payload)
	}))
	defer server.Close()
	a := &Application{config: AppConfig{Server: server.URL, Settings: defaultSettings()}, client: server.Client(), configPath: filepath.Join(t.TempDir(), "config.json")}
	for _, step := range []struct {
		sent interface{}
		want string
	}{{"Ctrl+Shift+F9", "Ctrl+Shift+F9"}, {"", ""}, {nil, defaultOverlayHotkey}, {"Ctrl+C", ""}} {
		value = step.sent
		if err := a.fetchSettings(); err != nil {
			t.Fatal(err)
		}
		if got := a.getConfig().Settings.OverlayHotkey; got != step.want {
			t.Errorf("site sent %v: key %q, want %q", step.sent, got, step.want)
		}
	}
}
