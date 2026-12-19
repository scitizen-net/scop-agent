package main

import (
	"encoding/binary"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func protoVarint(tag int, n uint64) []byte {
	out := binary.AppendUvarint(nil, uint64(tag<<3))
	return binary.AppendUvarint(out, n)
}
func protoMessage(tag int, payload []byte) []byte {
	out := binary.AppendUvarint(nil, uint64(tag<<3|2))
	out = binary.AppendUvarint(out, uint64(len(payload)))
	return append(out, payload...)
}

func TestStructuredCollectionsDecode(t *testing.T) {
	gun := append(protoMessage(1, []byte("BEHR_LaserCannon_S5")), protoVarint(2, 1)...)
	gun = append(gun, protoVarint(3, 1)...)
	gun = append(gun, protoVarint(4, 0)...)
	weapons := []byte{}
	for i := 0; i < 6; i++ {
		weapons = append(weapons, protoMessage(4, gun)...)
	}
	weapons = append(weapons, protoMessage(5, append(protoVarint(1, 1), protoVarint(2, 50)...))...)
	weapons = append(weapons, protoMessage(5, append(protoVarint(1, 2), protoVarint(2, 20)...))...)
	events := append(protoMessage(1, protoVarint(1, 3)), protoMessage(1, protoVarint(1, 4))...)
	frame := append(protoMessage(4, weapons), protoMessage(5, events)...)
	got := decodeCollections(frame, 42)
	if !got.HasWeapons || len(got.Weapons) != 6 || !got.Weapons[0].IsPowered || !got.Weapons[0].ReadyToFire || got.Weapons[0].ContainedInPreset {
		t.Fatalf("weapons were not decoded: %+v", got)
	}
	if !got.HasCountermeasures || len(got.Countermeasures) != 2 || got.Countermeasures[0].Amount != 50 || got.Countermeasures[1].Amount != 20 {
		t.Fatalf("countermeasures were not decoded: %+v", got)
	}
	if !got.HasEvents || len(got.Events) != 2 || got.Events[0].Type != 3 || got.Events[1].Type != 4 || got.Events[1].At != 42 {
		t.Fatalf("events were not decoded: %+v", got)
	}
	payload, err := json.Marshal(got.Weapons)
	if err != nil || !strings.Contains(string(payload), `"ready_to_fire":true`) {
		t.Fatalf("wire JSON: %s %v", payload, err)
	}
}

func TestCollectionsEmptyMissingAndMalformed(t *testing.T) {
	empty := decodeCollections(protoMessage(4, []byte{}), 1234)
	if !empty.HasWeapons || len(empty.Weapons) != 0 || !empty.HasCountermeasures || len(empty.Countermeasures) != 0 || empty.HasEvents {
		t.Fatalf("empty not distinguished from absent: %+v", empty)
	}
	none := decodeCollections(protoMessage(6, protoMessage(1, []byte{})), 1234)
	if none.HasWeapons || none.HasCountermeasures || none.HasEvents {
		t.Fatalf("inferred collection: %+v", none)
	}
	invalid := protoMessage(4, protoMessage(4, protoMessage(1, []byte{0xff, 0xfe})))
	if decodeCollections(invalid, 42).HasWeapons {
		t.Fatal("accepted invalid weapon string")
	}
	tooMany := []byte{}
	for i := 0; i < 65; i++ {
		tooMany = append(tooMany, protoMessage(4, []byte{})...)
	}
	if decodeCollections(protoMessage(4, tooMany), 42).HasWeapons {
		t.Fatal("accepted too many weapons")
	}
	// No accidental fallthrough from malformed repeated entry to an empty list.
	badWire := protoMessage(4, []byte{0x22, 0x50, 0x08})
	if decodeCollections(badWire, 42).HasWeapons {
		t.Fatal("malformed wire accepted")
	}
}

func TestEventWindowSurvivesSamplingAndExpires(t *testing.T) {
	a := &Application{}
	now := time.UnixMilli(1710000000000)
	a.recordCollections(protoMessage(5, protoMessage(1, protoVarint(1, 3))), now)
	snapshot := a.uploadCollections(now.Add(2 * time.Second))
	if len(snapshot["events"].([]GameEventTelemetry)) != 1 {
		t.Fatalf("event lost before 2s upload: %v", snapshot)
	}
	a.recordCollections(protoMessage(5, []byte{}), now.Add(3*time.Second))
	snapshot = a.uploadCollections(now.Add(4 * time.Second))
	if len(snapshot["events"].([]GameEventTelemetry)) != 1 {
		t.Fatal("empty next frame erased recent event")
	}
	if _, has := a.uploadCollections(now.Add(9 * time.Second))["events"]; has {
		t.Fatal("stale event leaked")
	}
	a.recordCollections(protoMessage(4, []byte{}), now.Add(9*time.Second))
	if value, has := a.uploadCollections(now.Add(10 * time.Second))["weapons"]; !has || value == nil {
		t.Fatal("empty weapons not transmitted")
	}
}

func TestExplicitMetricsMustHaveSourceValues(t *testing.T) {
	// Proto3 omission is ambiguous: never fabricate zero for new explicit metrics.
	frame := protoMessage(3, protoMessage(2, protoMessage(8, protoMessage(2, []byte{}))))
	specs := []MetricSpec{
		{Key: "coupled_active", Kind: "bool", Path: []int{3, 2, 8, 2, 1, 2}, Explicit: true},
		{Key: "coupled_enabled", Kind: "bool", Path: []int{3, 2, 8, 2, 1, 1}, Explicit: true},
	}
	if len(decodeWithCatalog(frame, specs)) != 0 {
		t.Fatal("invented absent IFCS values")
	}
	explicitZero := protoMessage(3, protoMessage(2, protoMessage(8, protoMessage(2, protoMessage(1, protoVarint(2, 0))))))
	if v, ok := decodeWithCatalog(explicitZero, specs)["coupled_active"]; !ok || v != false {
		t.Fatalf("explicit false lost: %v %v", v, ok)
	}
}
