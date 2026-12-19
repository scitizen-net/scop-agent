package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestOfflineStartupUsesNativeDefaults(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	root, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(root, "SCOPAgent")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	// The last website response had an entirely different catalog and toggles;
	// its cached data must not determine the overlay while offline at startup.
	saved := AppConfig{Server: "https://scitizen.net", Token: "cached-credential", Settings: Settings{
		Position: "bottom-left", Overlay: map[string]bool{"speed": true},
		Catalog:  []MetricSpec{{Key: "speed", Label: "Speed", Group: "ship", Kind: "float", Path: []int{3, 2, 8, 3, 1}}},
		Revision: 99,
	}}
	data, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "config.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	client := newApp()
	if client == nil {
		t.Fatal("failed to load application")
	}
	actual := client.getConfig()
	if actual.Server != saved.Server || actual.Token != saved.Token {
		t.Fatalf("lost cached connection: %#v", actual)
	}
	if !reflect.DeepEqual(actual.Settings, defaultSettings()) {
		t.Fatalf("native overlay defaults were overridden by stale website settings: %#v", actual.Settings)
	}
	if !actual.Settings.Overlay["speed"] || actual.Settings.Position != "top-right" {
		t.Fatal("native defaults were not restored")
	}
}

func TestWalletThousandsSeparators(t *testing.T) {
	cases := map[int64]string{
		0: "0", 12: "12", 1234: "1 234", 15041022: "15 041 022",
		-1234567: "-1 234 567", -9223372036854775808: "-9 223 372 036 854 775 808",
	}
	for n, expected := range cases {
		if actual := formatGroupedInt(n); actual != expected {
			t.Errorf("%d formatted as %q, want %q", n, actual, expected)
		}
	}
	item := defaultCatalog()[0]
	label, _, bar, _ := displayMetric(item, int64(15041022))
	if label != "15 041 022 aUEC" || bar {
		t.Fatalf("wallet display: %q", label)
	}
}
