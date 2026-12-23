package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReleaseVersionAndLegacySettingsCompatibility(t *testing.T) {
	if appVersion != "0.12.1" {
		t.Fatalf("version %q", appVersion)
	}
	// The v1 settings wire format is unchanged. Local language preferences
	// and update notifications must never appear inside WordPress settings.
	b, err := json.Marshal(defaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"position"`, `"layout"`, `"theme"`, `"overlay"`, `"tile_positions"`, `"revision"`} {
		if !strings.Contains(string(b), key) {
			t.Fatalf("missing legacy key %s in %s", key, b)
		}
	}
	if strings.Contains(string(b), "language") || strings.Contains(string(b), "update") {
		t.Fatalf("new desktop-only setting leaked into v1 wire format: %s", b)
	}
}
func TestAtmosphereIsBreathabilityRatherThanGenericPower(t *testing.T) {
	metric := MetricSpec{Key: "breathable_atmosphere", Kind: "bool"}
	if v, _, _, _ := displayMetric(metric, true); v != "Safe" {
		t.Fatal(v)
	}
	if v, _, _, _ := displayMetric(metric, false); v != "Dangerous" {
		t.Fatal(v)
	}
	normal := MetricSpec{Key: "powerplants", Kind: "bool"}
	if v, _, _, _ := displayMetric(normal, true); v != "ON" {
		t.Fatal("unrelated bool changed", v)
	}
	if v, _, _, _ := displayMetric(normal, false); v != "OFF" {
		t.Fatal("unrelated bool changed", v)
	}
}
func TestCompactAtmosphereTilesAcrossLanguages(t *testing.T) {
	for _, test := range []struct{ lang, label, safe, dangerous string }{
		{"en", "Atmo", "Safe", "Dangerous"},
		{"ru", "Атмо", "Безопасная", "Опасная"},
		{"uk", "Атмо", "Безпечна", "Небезпечна"},
	} {
		app := &Application{languageChoice: test.lang, language: test.lang}
		metric := MetricSpec{Key: "breathable_atmosphere", Short: "Atmosphere", Kind: "bool"}
		if name := app.metricName(metric); name != test.label {
			t.Errorf("%s label: %q", test.lang, name)
		}
		for _, state := range []struct {
			value bool
			want  string
		}{{true, test.safe}, {false, test.dangerous}} {
			got, _, _, _ := displayMetric(metric, state.value)
			translated := app.metricText(got)
			if translated != state.want || strings.ContainsAny(translated, "()") {
				t.Errorf("%s %v: %q, want %q", test.lang, state.value, translated, state.want)
			}
		}
	}
}

func TestVersionCompareAndUpdateAdvertisement(t *testing.T) {
	for _, tt := range []struct {
		new, old string
		newer    bool
	}{
		{"0.3.0", "0.2.9", true}, {"0.3.1", "0.3.0", true}, {"1.0.0", "0.9.999", true},
		{"0.2.9", "0.3.0", false}, {"0.3.0", "0.3.0", false}, {"x.x.x", "0.3.0", false},
		{"0.3.0.1", "0.3.0", false},
	} {
		if got := newerAppVersion(tt.new, tt.old); got != tt.newer {
			t.Errorf("version %q vs %q: got %v", tt.new, tt.old, got)
		}
	}
	latest := "0.12.2"
	asset := agentFileName()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Errorf("sent credentials to the public release endpoint")
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"tag_name": "v" + latest, "assets": []map[string]string{{"name": asset}}})
	}))
	defer server.Close()
	previous := releaseAPI
	releaseAPI = server.URL
	defer func() { releaseAPI = previous }()
	a := &Application{}
	if err := a.checkForUpdates(); err != nil {
		t.Fatal(err)
	}
	if a.updateVersion() != latest {
		t.Fatal("update not advertised")
	}
	latest = "0.2.8"
	if err := a.checkForUpdates(); err != nil {
		t.Fatal(err)
	}
	if a.updateVersion() != "" {
		t.Fatal("obsolete version was offered as an update")
	}
	latest, asset = "0.12.2", "other.zip"
	if err := a.checkForUpdates(); err != nil {
		t.Fatal(err)
	}
	if a.updateVersion() != "" {
		t.Fatal("release without a file for this system was offered")
	}
}
func TestLanguagePersistenceAndNoSessionModification(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.json")
	a := &Application{configPath: configPath, config: AppConfig{Token: "unchanged-token", Settings: defaultSettings()}}
	a.loadLanguage()
	if choice, _ := a.languageState(); choice != "auto" {
		t.Fatal(choice)
	}
	for _, tt := range []struct{ code, name string }{{"ru", "ru"}, {"uk", "uk"}, {"en", "en"}, {"auto", ""}} {
		if err := a.setLanguage(tt.code); err != nil {
			t.Fatal(err)
		}
		choice, effective := a.languageState()
		if choice != tt.code {
			t.Fatalf("%s -> %s", tt.code, choice)
		}
		if tt.name != "" && effective != tt.name {
			t.Fatalf("%s -> %s", tt.code, effective)
		}
		b := &Application{configPath: configPath}
		b.loadLanguage()
		if choice2, _ := b.languageState(); choice2 != tt.code {
			t.Fatalf("not persisted: %s", choice2)
		}
	}
	if a.getConfig().Token != "unchanged-token" {
		t.Fatal("language change invalidated pairing")
	}
	if _, err := os.Stat(configPath); !os.IsNotExist(err) {
		t.Fatal("language unexpectedly overwrote main configuration")
	}
	if a.getConfig().Settings.Revision != 1 {
		t.Fatal("remote revision changed")
	}
}
func TestLongLabelsAndUnitsStayOnOneLine(t *testing.T) {
	for _, lang := range []string{"en", "ru", "uk"} {
		app := &Application{languageChoice: lang, language: lang}
		specs := []MetricSpec{{Key: "breathable_atmosphere", Short: "Atmo", Group: "character", Kind: "bool"},
			{Key: "ship_name", Short: "Name", Group: "ship", Kind: "string"},
			{Key: "speed", Short: "Speed", Group: "ship", Kind: "float", Display: "speed_mps"}}
		values := map[string]interface{}{"breathable_atmosphere": true, "ship_name": "RSI Constellation Phoenix Emerald", "speed": 1234.0}
		width, end := overlayCardDimensionsMeasured(specs, values, 1920, func(s string) int { return len([]rune(s)) * 9 }, app.metricText, app.metricName)
		if width < freeTileWidth || end <= 50 {
			t.Fatalf("%s: width=%d label=%d", lang, width, end)
		}
		for _, item := range specs {
			title := app.metricName(item) + ":"
			text, _, _, _ := displayMetric(item, values[item.Key])
			text = app.metricText(text)
			if len([]rune(title))*9+10 > end {
				t.Fatalf("%s name truncated: %s (%d)", lang, title, end)
			}
			if end+len([]rune(text))*9+10 > width {
				t.Fatalf("%s value clipped: %s (%d)", lang, text, width)
			}
		}
	}
}
