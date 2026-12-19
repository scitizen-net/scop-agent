package main

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestStartupDefaultsAndUI(t *testing.T) {
	s := defaultSettings()
	if !validCatalog(s.Catalog) {
		t.Fatal("invalid startup catalog")
	}
	want := []string{"uec_balance", "health", "hunger", "thirst", "body_temperature", "external_temperature", "breathable_atmosphere", "ship_class", "hydrogen_fuel", "speed", "boost"}
	for _, key := range want {
		if !s.Overlay[key] {
			t.Fatalf("missing default overlay row %s", key)
		}
	}
	for _, item := range s.Catalog {
		if item.Key == "cooling" && item.Kind != "unavailable" {
			t.Fatal("cooling percent invented")
		}
	}
}
func TestSiteCatalogForwardCompatible(t *testing.T) {
	// A new field is introduced on the website, without any Go code update.
	var catalog []MetricSpec
	err := json.Unmarshal([]byte(`[{"key":"new_game_property","group":"ship","label":"New","short":"NEW","path":[6,3,1],"kind":"float"}]`), &catalog)
	if err != nil || !validCatalog(catalog) {
		t.Fatalf("invalid catalog: %v", err)
	}
	frame := msgField(6, msgField(3, floatField(1, 27.5)))
	decoded := decodeWithCatalog(frame, catalog)
	if decoded["new_game_property"] != float64(27.5) {
		t.Fatalf("website-provided field ignored: %v", decoded)
	}
}
func TestShipNameAndHealthPercent(t *testing.T) {
	ship := append(msgField(1, []byte("Anvil Carrack")), msgField(10, floatField(1, 0.8))...)
	frame := msgField(3, msgField(2, ship))
	decoded := decodeWithCatalog(frame, defaultCatalog())
	if decoded["ship_name"] != "Anvil Carrack" {
		t.Fatalf("ship name: %v", decoded)
	}
	var shield MetricSpec
	for _, item := range defaultCatalog() {
		if item.Key == "shields" {
			shield = item
			break
		}
	}
	label, ratio, bar, critical := displayMetric(shield, decoded["shields"])
	if label != "80%" || ratio < .79 || ratio > .81 || !bar || critical {
		t.Fatalf("shield display %s %v %v %v", label, ratio, bar, critical)
	}
	if _, exists := decoded["cooling"]; exists {
		t.Fatal("invented cooling")
	}
}
func TestRepeatedEventCountAndUnknownFieldsPreserved(t *testing.T) {
	event := msgField(5, append(msgField(1, []byte{8, 1}), msgField(1, []byte{8, 2})...))
	unknown := msgField(9, []byte{1, 2, 3})
	frame := append(event, unknown...)
	catalog := []MetricSpec{{Key: "event_count", Short: "E", Group: "actions", Kind: "count", Path: []int{5, 1}}}
	got := decodeWithCatalog(frame, catalog)
	if got["event_count"] != float64(2) {
		t.Fatalf("event count: %v", got)
	}
	parts, ok := splitTopLevel(frame)
	if !ok || !bytes.Equal(parts[5], event) || !bytes.Equal(parts[9], unknown) {
		t.Fatalf("wire fields not preserved: %v", parts)
	}
}
func TestCatalogRejectsInvalidPath(t *testing.T) {
	list := []MetricSpec{{Key: "x", Group: "ship", Kind: "float", Path: []int{0, 5}}}
	if validCatalog(list) {
		t.Fatal("accepted zero-tag path")
	}
}
func TestRepeatedShieldFaces(t *testing.T) {
	faces := append(floatField(2, 0.75), floatField(2, 0.45)...)
	frame := msgField(3, msgField(2, msgField(10, faces)))
	specs := []MetricSpec{
		{Key: "face1", Group: "ship", Kind: "repeated_float", Path: []int{3, 2, 10, 2}, Index: 0},
		{Key: "face2", Group: "ship", Kind: "repeated_float", Path: []int{3, 2, 10, 2}, Index: 1},
	}
	if !validCatalog(specs) {
		t.Fatal("invalid spec")
	}
	got := decodeWithCatalog(frame, specs)
	if got["face1"].(float64) < 0.749 || got["face2"].(float64) < 0.449 {
		t.Fatalf("shield faces: %v", got)
	}
}

func TestPackedShieldFaces(t *testing.T) {
	packed := append([]byte{}, floatField(1, .4)[1:]...)
	packed = append(packed, floatField(1, .9)[1:]...)
	frame := msgField(3, msgField(2, msgField(10, msgField(2, packed))))
	item := MetricSpec{Key: "face2", Group: "ship", Kind: "repeated_float", Path: []int{3, 2, 10, 2}, Index: 1}
	got := decodeWithCatalog(frame, []MetricSpec{item})
	if got["face2"].(float64) < .899 {
		t.Fatalf("packed face not decoded: %v", got)
	}
}
