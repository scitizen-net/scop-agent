package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGameActionCatalogDiscovery(t *testing.T) {
	makeAction := func(name, category string, hold bool) []byte {
		b := protoMessage(1, []byte(name))
		b = append(b, protoMessage(2, []byte(category))...)
		if hold {
			b = append(b, protoVarint(3, 1)...)
		}
		return protoMessage(1, b)
	}
	data := append(makeAction("v_lights_on", "lights_controller", false), makeAction("v_brand_new", "spaceship_general", true)...)
	got, err := parseGameActionCatalog(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d", len(got))
	}
	newActions, truncated := newActionsFromList(got)
	if truncated || len(newActions) != 1 || newActions[0].Name != "v_brand_new" || !newActions[0].Holdable {
		t.Fatalf("unexpected new actions: %+v", newActions)
	}
	if _, ok := allowedGameActions["v_brand_new"]; ok {
		t.Fatal("new action was executable without an update")
	}
	_, err = parseGameActionCatalog(append(data, makeAction("v_brand_new", "other", false)...))
	if err == nil {
		t.Fatal("duplicate action accepted")
	}
	if len(allowedGameActions) != 191 {
		t.Fatal("verified action baseline changed")
	}
}
func TestTelemetryUnknownFieldAndEnumDiscovery(t *testing.T) {
	// vehicle.state.master_mode.mode=9 (unknown enum) plus vehicle.state.#25
	mode := protoMessage(12, protoVarint(1, 9))
	vehicleState := append(mode, protoVarint(25, 3)...)
	vehicle := protoMessage(3, protoMessage(2, vehicleState))
	// known actor health gauge is not a discovery.
	actor := protoMessage(6, protoMessage(1, protoMessage(1, []byte{})))
	frame := append(vehicle, actor...)
	frame = append(frame, protoMessage(12, []byte{0, 1})...)
	obs, err := scanFrameCapabilities(frame)
	if err != nil {
		t.Fatal(err)
	}
	if len(obs.Fields) != 2 || len(obs.Enums) != 1 || obs.Truncated {
		t.Fatalf("invalid observation: %+v", obs)
	}
	if obs.Fields[0].Path != "vehicle.state._unknown_25" || obs.Fields[1].Path != "_unknown_12" {
		t.Fatalf("fields %+v", obs.Fields)
	}
	if obs.Enums[0].Path != "vehicle.state.master_mode.mode" || obs.Enums[0].Value != "9" {
		t.Fatalf("enum %+v", obs.Enums)
	}
	a := &Application{}
	a.observeCapabilities(frame)
	a.observeCapabilities(frame)
	report, _ := a.capabilityReport()
	if !report.TelemetryObserved || len(report.NewFields) != 2 || len(report.NewEnums) != 1 {
		t.Fatalf("duplicates: %+v", report)
	}
	actions, fields, enums, need := a.capabilityAlertCounts()
	if !need || actions != 0 || fields != 2 || enums != 1 {
		t.Fatal("capability alert not pending")
	}
	a.markCapabilityNotified()
	if _, _, _, need = a.capabilityAlertCounts(); need {
		t.Fatal("alert repeated in one process")
	}
	a.observeCapabilities(protoMessage(11, protoVarint(1, 1)))
	if _, _, _, need = a.capabilityAlertCounts(); need {
		t.Fatal("alert was repeated for a later discovery")
	}
}
func TestTelemetryScannerWireTypeChanges(t *testing.T) {
	// A known speed float tag is not allowed to silently become varint.
	flight := protoMessage(8, protoMessage(3, protoVarint(1, 4)))
	frame := protoMessage(3, protoMessage(2, flight))
	obs, err := scanFrameCapabilities(frame)
	if err != nil || len(obs.Fields) != 1 || !obs.Fields[0].Changed || obs.Fields[0].Path != "vehicle.state.flight.instruments.speed" {
		t.Fatalf("mismatch: %+v %v", obs, err)
	}
	if _, err := scanFrameCapabilities([]byte{0xff}); err == nil {
		t.Fatal("invalid wire accepted")
	}
	if _, err := parseGameActionCatalog(protoMessage(1, protoMessage(1, []byte(strings.Repeat("x", 65))))); err == nil {
		t.Fatal("oversized command accepted")
	}
}

// Optional compatibility endpoint must not repeatedly hit an older site.
func TestCapabilityReportOldSiteBackoff(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/wp-json/sccnc/v1/copilot/capabilities" {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"code":"rest_no_route"}`))
	}))
	defer server.Close()
	a := &Application{config: AppConfig{Server: server.URL, Token: "1.test"}, client: server.Client(), capabilities: CapabilityReport{TelemetryObserved: true}, capabilityRevision: 1}
	if code := a.syncCapabilityReport(); code != 404 {
		t.Fatalf("expected old-site 404, got %d", code)
	}
	a.mu.Lock()
	a.capabilityLastAttempt = time.Time{}
	a.mu.Unlock()
	if code := a.syncCapabilityReport(); code != 0 || requests != 1 {
		t.Fatalf("unexpected repeated request %d %d", code, requests)
	}
}
