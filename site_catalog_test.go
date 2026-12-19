package main

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"testing"
)

// Optional end-to-end contract test: set paths to the site's PHP-exported
// catalog and a local protobuf capture. Neither artifact is bundled here.
func TestOptionalSiteCatalogAgainstCapture(t *testing.T) {
	catalogFile := os.Getenv("SCCNC_SITE_CATALOG")
	captureFile := os.Getenv("SCCNC_TELEMETRY_CAPTURE")
	if catalogFile == "" || captureFile == "" {
		t.Skip("set both SCCNC_SITE_CATALOG and SCCNC_TELEMETRY_CAPTURE")
	}
	src, e := os.ReadFile(catalogFile)
	if e != nil {
		t.Fatal(e)
	}
	var catalog []MetricSpec
	if e = json.Unmarshal(src, &catalog); e != nil {
		t.Fatal(e)
	}
	if err := catalogValidationError(catalog); err != nil {
		t.Fatal(err)
	}
	if len(catalog) != 164 {
		t.Fatalf("expected 164 explicit+existing entries, found %d", len(catalog))
	}
	capture, e := os.ReadFile(captureFile)
	if e != nil {
		t.Fatal(e)
	}
	if len(capture) < 12 {
		t.Fatal("bad capture")
	}
	n := int(binary.LittleEndian.Uint32(capture[8:12]))
	if n < 1 || 12+n > len(capture) {
		t.Fatal("bad frame length")
	}
	frame := capture[12 : 12+n]
	result := decodeWithCatalog(frame, catalog)
	for _, key := range []string{"ifcs_coupled_enabled", "ifcs_coupled_active", "gimbals_locked", "power_status", "weapon_status"} {
		if _, ok := result[key]; !ok {
			t.Errorf("missing observed game field %q", key)
		}
	}
	if result["ifcs_coupled_enabled"] != true || result["gimbals_locked"] != true {
		t.Fatalf("observed booleans: %+v", result)
	}
}
