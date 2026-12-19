package main

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestFullDiagnosticSnapshotStrictProtobuf(t *testing.T) {
	// ActorVitals health is a nested Gauge; actor.state.uec_balance is int64.
	// Repeated weapons, countermeasures, and packed shield faces are all present.
	weapon := msgField(1, []byte("Laser"))
	weapon = append(weapon, 0x10, 1)
	proto := msgField(6, msgField(1, msgField(1, append(floatField(1, 0.5), floatField(2, 1)...))))
	proto = append(proto, msgField(4, msgField(4, weapon))...)
	payload := make([]byte, 8)
	binary.LittleEndian.PutUint32(payload[:4], 0x3f800000)
	binary.LittleEndian.PutUint32(payload[4:], 0x3f000000)
	proto = append(proto, msgField(3, msgField(2, msgField(10, msgField(2, payload))))...)
	snapshot := decodeDiagnosticSnapshot(proto)
	if snapshot.Error != "" {
		t.Fatal(snapshot.Error)
	}
	seen := map[string]DiagnosticEntry{}
	for _, e := range snapshot.Entries {
		seen[e.Path] = e
	}
	for _, path := range []string{"actor.vitals.health.current", "actor.vitals.health.max", "weapons.weapons[0].name", "weapons.weapons[0].is_powered", "vehicle.state.shields.faces[0]", "vehicle.state.shields.faces[1]"} {
		if _, ok := seen[path]; !ok {
			t.Fatalf("missing decoded path %s", path)
		}
	}
	if got := seen["weapons.weapons[0].name"].Value; got != "Laser" {
		t.Fatalf("weapon %v", got)
	}
	if got := seen["vehicle.state.shields.faces[1]"].Value; got != float64(0.5) {
		t.Fatalf("face %v", got)
	}
	raw, _ := json.Marshal(snapshot)
	if len(raw) > maxDiagnosticBytes {
		t.Fatal("diagnostic limit exceeded")
	}
}
func TestDiagnosticRejectsCorruptionAndDoesNotInventImplicitZeros(t *testing.T) {
	if snap := decodeDiagnosticSnapshot([]byte{0x1a, 0x07, 0x01}); snap.Error == "" || len(snap.Entries) != 0 {
		t.Fatal("malformed frame accepted")
	}
	// Present parent, but no explicit speed or other implicit proto3 scalar.
	src := msgField(3, msgField(2, msgField(8, msgField(3, nil))))
	snap := decodeDiagnosticSnapshot(src)
	if snap.Error != "" {
		t.Fatal(snap.Error)
	}
	for _, e := range snap.Entries {
		if strings.HasSuffix(e.Path, ".speed") {
			t.Fatal("invented zero speed")
		}
	}
}
func TestOptionalCapturedFullDiagnosticState(t *testing.T) {
	filename := os.Getenv("SCCNC_TELEMETRY_CAPTURE")
	if filename == "" {
		t.Skip("optional capture")
	}
	raw, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	frames, validated := 0, 0
	for len(raw) > 0 {
		if len(raw) < 12 {
			t.Fatal("truncated capture")
		}
		length := int(binary.LittleEndian.Uint32(raw[8:12]))
		if length < 1 || len(raw) < 12+length {
			t.Fatal("invalid capture frame")
		}
		snap := decodeDiagnosticSnapshot(raw[12 : 12+length])
		if snap.Error != "" {
			t.Fatalf("frame %d: %s", frames, snap.Error)
		}
		if len(snap.Entries) < 35 {
			t.Fatalf("frame %d decoded only %d fields", frames, len(snap.Entries))
		}
		validated += len(snap.Entries)
		frames++
		raw = raw[12+length:]
	}
	if frames != 225 || validated < 225*35 {
		t.Fatalf("unexpected decoded state %d frames %d fields", frames, validated)
	}
}
