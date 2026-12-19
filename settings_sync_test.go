package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestSettingsStillApplyWhenWebsiteCatalogIsInvalid(t *testing.T) {
	var serverCatalog []MetricSpec
	// Simulate a website returning a new format the client cannot decode.
	serverCatalog = []MetricSpec{{Key: "sample", Group: "ship", Kind: "float", Path: []int{3, 2}, Display: "future_display"}}
	response := Settings{
		Position: "bottom-left", Revision: 51, RemoteMFD: false,
		Overlay: map[string]bool{"speed": true, "health": false},
		Catalog: serverCatalog,
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/wp-json/sccnc/v1/copilot/settings" {
			t.Errorf("bad path: %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer fake-test-token" {
			t.Error("auth token missing")
		}
		w.Header().Set("Content-Type", "application/json")
		// A website that predates these settings omits both fields.
		encoded, _ := json.Marshal(response)
		var legacy map[string]interface{}
		_ = json.Unmarshal(encoded, &legacy)
		delete(legacy, "tile_borders")
		delete(legacy, "auto_fallback_theme")
		_ = json.NewEncoder(w).Encode(legacy)
	}))
	defer server.Close()

	app := &Application{
		config: AppConfig{Server: server.URL, Token: "fake-test-token", Settings: defaultSettings()},
		client: server.Client(), configPath: filepath.Join(t.TempDir(), "config.json"),
	}
	initialCatalog := app.config.Settings.Catalog
	if err := app.fetchSettings(); err != nil {
		t.Fatal(err)
	}
	got := app.getConfig().Settings
	if got.Position != "bottom-left" || got.Revision != 51 || got.RemoteMFD || !got.Overlay["speed"] || got.Overlay["health"] || !got.TileBorders || got.AutoFallbackTheme != "classic" {
		t.Fatalf("website settings were not applied: %+v", got)
	}
	if len(got.Catalog) != len(initialCatalog) || !validCatalog(got.Catalog) {
		t.Fatal("invalid site catalog replaced last valid")
	}
	if !strings.Contains(app.catalogIssue, "unsupported display mode") {
		t.Fatalf("missing diagnostic: %q", app.catalogIssue)
	}
	// Successful repeated polls do not undo the valid settings.
	if err := app.fetchSettings(); err != nil {
		t.Fatal(err)
	}
	if got := app.getConfig().Settings; got.Revision != 51 || got.Position != "bottom-left" {
		t.Fatalf("settings undone: %+v", got)
	}
}

func TestWebsiteCatalogRecoversAndUpdates(t *testing.T) {
	response := Settings{Position: "top-left", Revision: 99, Overlay: map[string]bool{"speed": true}, RemoteMFD: true,
		Catalog: []MetricSpec{{Key: "speed", Group: "ship", Kind: "float", Path: []int{3, 2, 8, 3, 1}, Display: "speed_mps"}},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _ = json.NewEncoder(w).Encode(response) }))
	defer server.Close()
	app := &Application{config: AppConfig{Server: server.URL, Settings: defaultSettings()}, client: server.Client(), configPath: filepath.Join(t.TempDir(), "config.json"), catalogIssue: "catalog item count 0 outside 1..120"}
	if err := app.fetchSettings(); err != nil {
		t.Fatal(err)
	}
	got := app.getConfig().Settings
	if len(got.Catalog) != 1 || got.Catalog[0].Key != "speed" || app.catalogIssue != "" {
		t.Fatalf("catalog not updated: %+v, issue=%q", got.Catalog, app.catalogIssue)
	}
}

func TestCatalogUnicodeLabelLengthUsesCharacters(t *testing.T) {
	item := MetricSpec{Key: "temperature", Group: "character", Kind: "float", Path: []int{6, 1, 5}, Label: strings.Repeat("Ж", 40), Short: "Темп"}
	if err := catalogValidationError([]MetricSpec{item}); err != nil {
		t.Fatalf("valid localized label rejected: %v", err)
	}
	item.Label = strings.Repeat("Ж", 51)
	if err := catalogValidationError([]MetricSpec{item}); err == nil {
		t.Fatal("oversized localized label accepted")
	}
}

func TestNewOverlayThemeSettingsSync(t *testing.T) {
	settings := defaultSettings()
	settings.Theme = "auto"
	settings.AutoFallbackTheme = "red"
	settings.TileBorders = false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _ = json.NewEncoder(w).Encode(settings) }))
	defer server.Close()
	app := &Application{config: AppConfig{Server: server.URL, Settings: defaultSettings()}, client: server.Client(), configPath: filepath.Join(t.TempDir(), "config.json")}
	if err := app.fetchSettings(); err != nil {
		t.Fatal(err)
	}
	got := app.getConfig().Settings
	if got.Theme != "auto" || got.AutoFallbackTheme != "red" || got.TileBorders {
		t.Fatalf("new overlay settings were not applied: %+v", got)
	}
}

func TestConnectionDebugFollowsSiteWithoutChangingPreferences(t *testing.T) {
	settings := defaultSettings()
	var debugValue interface{} = true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		encoded, _ := json.Marshal(settings)
		var payload map[string]interface{}
		_ = json.Unmarshal(encoded, &payload)
		if debugValue != nil {
			payload["connection_debug"] = debugValue
		}
		_ = json.NewEncoder(w).Encode(payload)
	}))
	defer server.Close()
	a := &Application{config: AppConfig{Server: server.URL, Settings: settings}, client: server.Client(), configPath: filepath.Join(t.TempDir(), "config.json")}
	for _, step := range []struct {
		value    interface{}
		expected bool
	}{{true, true}, {false, false}, {true, true}, {nil, false}, {"true", false}} {
		debugValue = step.value
		if err := a.fetchSettings(); err != nil {
			t.Fatal(err)
		}
		if a.connectionDebug.Load() != step.expected {
			t.Fatalf("debug=%v for %v", a.connectionDebug.Load(), step.value)
		}
		if a.getConfig().Settings.Revision != settings.Revision || a.getConfig().Settings.WebRTC != settings.WebRTC {
			t.Fatal("debug changed user settings")
		}
	}
}
