package main

import (
	"encoding/binary"
	"math"
	"strings"
	"testing"
)

func testSpec(key string) MetricSpec {
	for _, s := range defaultCatalog() {
		if s.Key == key {
			return s
		}
	}
	panic("not found: " + key)
}

func TestObservedFuelBoostAndTemperature(t *testing.T) {
	check := func(key string, input interface{}, label string, bar bool) {
		t.Helper()
		got, _, hasBar, _ := displayMetric(testSpec(key), input)
		if got != label || hasBar != bar {
			t.Fatalf("%s: got %q /bar=%v, want %q /bar=%v", key, got, hasBar, label, bar)
		}
	}
	check("hydrogen_fuel", 0.9647762, "96%", true)
	check("quantum_fuel", 0.0, "0%", true)
	check("boost", 1.0, "100%", true)
	check("body_temperature", Measure{Current: 36.6, Max: 100}, "36.6 °C", false)
	check("speed", 0.0, "0 m/s", false)
	check("speed", 0.5, "1 m/s", false)
	check("vertical_speed", -0.5, "-1 m/s", false)
	check("speed", 125.67, "126 m/s", false)
	check("vertical_speed", -8.4, "-8 m/s", false)
	check("altitude", 1250.267, "1250.3 m", false)
	check("radar_altitude", 0.0, "0.0 m", false)
}

func TestBodyTemperatureSeverity(t *testing.T) {
	want := []struct {
		temp  float64
		level int
	}{
		{33.9, 1}, {34.0, 0}, {36.6, 0}, {37.0, 0}, {37.01, 2}, {39.0, 2}, {39.01, 3},
	}
	for _, v := range want {
		got := bodyTemperatureLevel(testSpec("body_temperature"), Measure{Current: v.temp, Max: 100})
		if got != v.level {
			t.Fatalf("temperature %v tier: %d want %d", v.temp, got, v.level)
		}
	}
}

func TestObservedAltitudeSentinelAndAbsentFields(t *testing.T) {
	sentinel := floatField(6, math.Float32frombits(0x7f7fffff))
	inst := append(sentinel, floatField(7, math.Float32frombits(0x7f7fffff))...)
	inst = append(inst, floatField(1, 0)...)
	frame := msgField(3, msgField(2, msgField(8, msgField(3, inst))))
	out := decodeWithCatalog(frame, defaultCatalog())
	if _, ok := out["hull"]; ok {
		t.Fatalf("invented absent hull %v", out["hull"])
	}
	if _, ok := out["quantum_fuel"]; ok {
		t.Fatalf("invented absent quantum fuel %v", out["quantum_fuel"])
	}
	if out["speed"] != float64(0) {
		t.Fatalf("explicit speed zero lost: %v", out["speed"])
	}
	if v, ok := out["altitude"]; !ok || v != nil {
		t.Fatalf("altitude sentinel not invalidated: %v", out)
	}
	if v, ok := out["radar_altitude"]; !ok || v != nil {
		t.Fatalf("radar altitude sentinel not invalidated: %v", out)
	}
	clean, rejected := filterUploadMetrics(out, defaultCatalog())
	if _, ok := clean["altitude"]; ok {
		t.Fatal("sentinel entered remote MFD")
	}
	if _, ok := clean["radar_altitude"]; ok {
		t.Fatal("radar sentinel entered remote MFD")
	}
	if rejected["altitude"] == "" {
		t.Fatal("expected invalid metric identified")
	}
	// Protobuf wire-state must remain untouched even if named metric was rejected.
	if _, ok := splitTopLevel(frame); !ok {
		t.Fatal("raw frame rejected")
	}
	normal := msgField(3, msgField(2, msgField(8, msgField(3, floatField(6, 1250.267)))))
	got := decodeWithCatalog(normal, defaultCatalog())
	if math.Abs(got["altitude"].(float64)-1250.267) > .01 {
		t.Fatalf("normal altitude lost: %v", got)
	}
	if _, ok := got["radar_altitude"]; ok {
		t.Fatal("invented radar altitude")
	}
}

func TestGearAndVTOLScope(t *testing.T) {
	if s, _, _, _ := displayMetric(testSpec("landing_gear"), int64(1)); s != "Retracted" {
		t.Fatal(s)
	}
	if s, _, _, _ := displayMetric(testSpec("landing_gear"), int64(2)); s != "Deployed" {
		t.Fatal(s)
	}
	if s, _, _, _ := displayMetricWithShip(testSpec("vtol"), int64(3), "RSI_Galaxy"); s != "Not supported" {
		t.Fatal(s)
	}
	if s, _, _, _ := displayMetricWithShip(testSpec("vtol"), int64(3), "Other_Ship"); s != "Deployed" {
		t.Fatal(s)
	}
	if s, _, _, _ := displayMetricWithShip(testSpec("vtol"), int64(0), "RSI_Galaxy"); s != "—" {
		t.Fatal(s)
	}
}

func TestCatalogMissingOptionalEnumsNotSynthesized(t *testing.T) {
	// Vehicle state and flight state are present, but optional enums are not.
	frame := msgField(3, msgField(2, msgField(8, msgField(1, []byte{}))))
	out := decodeWithCatalog(frame, defaultCatalog())
	if _, ok := out["vtol"]; ok {
		t.Fatalf("invented VTOL: %v", out["vtol"])
	}
	if _, ok := out["landing_gear"]; ok {
		t.Fatalf("invented gear: %v", out["landing_gear"])
	}
	// Explicitly encoded zero must not be treated as absent.
	flightState := []byte{0x10, 0x00, 0x18, 0x00}
	explicit := msgField(3, msgField(2, msgField(8, msgField(1, flightState))))
	decoded := decodeWithCatalog(explicit, defaultCatalog())
	if decoded["landing_gear"] != int64(0) || decoded["vtol"] != int64(0) {
		t.Fatalf("zero values lost: %v", decoded)
	}
}

func TestUnexpectedWireDataNotFormatted(t *testing.T) {
	// Do not rebrand non-finite or absurd data as valid height readings.
	item := testSpec("altitude")
	for _, v := range []float64{math.MaxFloat64, math.NaN(), math.Inf(1)} {
		label, _, _, _ := displayMetric(item, v)
		if label != "—" {
			t.Fatalf("invalid altitude displayed as %s", label)
		}
	}
	if s, _, _, _ := displayMetric(item, nil); !strings.Contains(s, "—") {
		t.Fatal(s)
	}
	// Keep float32 bits exact when identifying the game sentinel.
	if binary.LittleEndian.Uint32(floatField(1, math.MaxFloat32)[1:]) != 0x7f7fffff {
		t.Fatal("sentinel assumption incorrect")
	}
}
