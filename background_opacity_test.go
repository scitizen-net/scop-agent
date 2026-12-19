package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestDefaultOverlayBackgroundOpacity(t *testing.T) {
	if got := defaultSettings().BackgroundOpacity; got != 50 {
		t.Fatalf("default opacity = %d", got)
	}
}
func TestOverlayAlphaKeepsForegroundOpaque(t *testing.T) {
	// BGRA: background, magenta tile canvas, and a bright foreground pixel.
	bg := [3]byte{6, 24, 37}
	pixels := []byte{37, 24, 6, 0, 255, 0, 255, 0, 150, 240, 255, 0}
	applyOverlayAlpha(pixels, bg, 50, true)
	if pixels[3] != 128 || pixels[0] != 19 || pixels[1] != 12 || pixels[2] != 3 {
		t.Fatalf("background: %v", pixels[:4])
	}
	if pixels[7] != 0 || pixels[4] != 0 {
		t.Fatalf("canvas: %v", pixels[4:8])
	}
	if pixels[11] != 255 || pixels[8] != 150 {
		t.Fatalf("foreground: %v", pixels[8:])
	}
	applyOverlayAlpha([]byte{37, 24, 6, 0}, bg, 0, false)
	pixels = []byte{37, 24, 6, 0}
	applyOverlayAlpha(pixels, bg, 100, false)
	if pixels[3] != 255 || pixels[0] != 37 {
		t.Fatalf("opaque background: %v", pixels)
	}
}
func TestLegacySiteDefaultsTo50AndZeroIsAccepted(t *testing.T) {
	settings := defaultSettings()
	for _, tc := range []struct {
		name     string
		value    *int
		expected int
	}{
		{name: "legacy", expected: 50}, {name: "transparent", value: func() *int { x := 0; return &x }(), expected: 0},
		{name: "opaque", value: func() *int { x := 100; return &x }(), expected: 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := map[string]any{"position": "top-right", "layout": "stacked", "theme": "classic", "overlay": settings.Overlay, "revision": 4, "remote_mfd": true, "catalog": settings.Catalog}
			if tc.value != nil {
				response["background_opacity"] = *tc.value
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _ = json.NewEncoder(w).Encode(response) }))
			defer server.Close()
			app := &Application{config: AppConfig{Server: server.URL, Settings: defaultSettings()}, client: server.Client(), configPath: filepath.Join(t.TempDir(), "config.json")}
			if err := app.fetchSettings(); err != nil {
				t.Fatal(err)
			}
			if got := app.getConfig().Settings.BackgroundOpacity; got != tc.expected {
				t.Fatalf("opacity = %d, want %d", got, tc.expected)
			}
		})
	}
}
