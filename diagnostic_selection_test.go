package main

import (
	"strings"
	"testing"
	"time"
)

func TestDiagnosticDynamicSelectionStrictPaths(t *testing.T) {
	path := "weapons.weapons[0].ready_to_fire"
	if !validDiagnosticSelections(map[string]bool{path: true}) {
		t.Fatal("valid repeated field path rejected")
	}
	if diagnosticOverlayKey(path) == diagnosticOverlayKey("weapons.weapons[1].ready_to_fire") {
		t.Fatal("different array entries share overlay key")
	}
	for _, bad := range []string{"../../bin/sh", "vehicle.state;rm -rf", "actor.vitals.health.current()", ""} {
		if validDiagnosticSelections(map[string]bool{bad: true}) {
			t.Fatalf("accepted malicious/non-field selection %q", bad)
		}
	}
	if validDiagnosticSelections(map[string]bool{path: false}) {
		t.Fatal("unexpected negative entry in selection map")
	}
	many := make(map[string]bool)
	for i := 0; i < 65; i++ {
		many[strings.Repeat("a", i+1)] = true
	}
	if validDiagnosticSelections(many) {
		t.Fatal("unbounded selections")
	}
}

func TestDiagnosticSelectionAppearsOnlyInNativeOverlaySnapshot(t *testing.T) {
	path := "weapons.weapons[0].ready_to_fire"
	spec := diagnosticOverlaySpec(path)
	app := &Application{metrics: map[string]interface{}{"health": Measure{Current: 75, Max: 100}}}
	app.config.Settings = Settings{Catalog: []MetricSpec{{Key: "health", Group: "character", Kind: "gauge"}}, Overlay: map[string]bool{"health": true}, DiagnosticOverlay: map[string]bool{path: true}}
	app.diagLatest = map[string]diagnosticValue{path: {Value: true, At: time.Now()}}
	settings, metrics, _, _ := app.renderSnapshot()
	if len(settings.Catalog) != 2 || !settings.Overlay[spec.Key] {
		t.Fatalf("missing selected dynamic native row %+v", settings.Catalog)
	}
	if val, ok := metrics[spec.Key]; !ok || val != true {
		t.Fatalf("wrong selected dynamic value: %v", val)
	}
	if _, ok := app.metrics[spec.Key]; ok {
		t.Fatal("diagnostic selection contaminated the upload metric map")
	}
	if len(app.config.Settings.Catalog) != 1 {
		t.Fatal("dynamic display mutated site-provided catalog")
	}
	if len(app.config.Settings.Overlay) != 1 {
		t.Fatal("dynamic display mutated original selections")
	}
	app.diagLatest[path] = diagnosticValue{Value: true, At: time.Now().Add(-10 * time.Second)}
	_, metrics, _, _ = app.renderSnapshot()
	if _, exists := metrics[spec.Key]; exists {
		t.Fatal("stale selection still visible")
	}
}

func TestDiagnosticOverlayFieldTypeConversion(t *testing.T) {
	if got := convertDiagnosticOverlayValue(DiagnosticEntry{Path: "actor.state.uec_balance", Kind: "int64", Value: "15041022"}); got != "15041022" {
		t.Fatalf("int64 changed: %v", got)
	}
	if got := convertDiagnosticOverlayValue(DiagnosticEntry{Kind: "enum", Value: uint64(2), Enum: "VEHICLE_MASTER_MODE_SCM"}); got != "VEHICLE_MASTER_MODE_SCM" {
		t.Fatalf("enum label missing: %v", got)
	}
}
