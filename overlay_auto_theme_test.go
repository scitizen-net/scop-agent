package main

import "testing"

func TestAutoThemeUsesOnlyShipClassPrefix(t *testing.T) {
	cases := []struct {
		class, theme string
		known        bool
	}{
		{"RSI_Galaxy", "blue", true}, {"ESPR_Prowler", "red", true},
		{"ARGO_MOLE", "gold", true}, {"GAMA_Railen", "purple", true},
		{"ANVL_Carrack", "classic", true}, {"MISC_Prospector", "classic", true},
		{"MRAI_Pulse", "classic", true}, {"DRAK_Cutlass", "", false},
		{"RSI", "", false}, {"", "", false},
	}
	for _, tc := range cases {
		got, ok := themeFromShipClass(map[string]interface{}{"ship_class": tc.class,
			"locomotion": int64(1), "crew_role": int64(0), "ship_manufacturer": "ARGO"})
		if got != tc.theme || ok != tc.known {
			t.Errorf("class=%q: got %q/%t; want %q/%t", tc.class, got, ok, tc.theme, tc.known)
		}
	}
	var state overlayThemeState
	if got := state.resolve("blue", "classic", nil); got != "blue" {
		t.Fatal(got)
	}
	if got := state.resolve("auto", "blue", nil); got != "blue" {
		t.Fatalf("lost manual selection: %q", got)
	}
	if got := state.resolve("auto", "blue", map[string]interface{}{"ship_class": "GAMA_Railen"}); got != "purple" {
		t.Fatal(got)
	}
	if got := state.resolve("auto", "blue", map[string]interface{}{"ship_class": "DRAK_Cutlass", "ship_manufacturer": "RSI"}); got != "purple" {
		t.Fatalf("unknown class changed palette: %q", got)
	}
	if got := state.resolve("auto", "blue", nil); got != "purple" {
		t.Fatalf("missing class changed palette: %q", got)
	}
	if got := state.resolve("auto", "blue", map[string]interface{}{"ship_class": "MRAI_Fury"}); got != "classic" {
		t.Fatal(got)
	}
	if got := state.resolve("red", "blue", nil); got != "red" {
		t.Fatal(got)
	}
}

func TestHPLabelRemainsHPInRussianAndUkrainian(t *testing.T) {
	for _, lang := range []string{"ru", "uk"} {
		app := &Application{languageChoice: lang, language: lang}
		for _, item := range defaultCatalog() {
			if item.Key == "health" && app.metricName(item) != "HP" {
				t.Errorf("%s health label = %q", lang, app.metricName(item))
			}
		}
	}
}
