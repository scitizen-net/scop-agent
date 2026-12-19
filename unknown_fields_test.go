package main

import (
	"encoding/binary"
	"math"
	"testing"
)

func TestUnknownFieldsGetValuesWithoutSchemaUpdate(t *testing.T) {
	f32 := binary.LittleEndian.AppendUint32(binary.AppendUvarint(nil, 21<<3|5), math.Float32bits(1.5))
	state := pbVarint(20, 5)
	state = append(state, f32...)
	state = append(state, pbBytes(22, []byte("Hello"))...)
	state = append(state, pbBytes(23, append(pbVarint(1, 7), pbVarint(1, 8)...))...)
	state = append(state, pbVarint(20, 6)...)
	frame := pbBytes(6, pbBytes(2, state))
	snap := telemetryMessages.snapshot(frame)
	if snap.Error != "" {
		t.Fatal(snap.Error)
	}
	want := map[string]DiagnosticEntry{
		"actor.state._unknown_20":               {Kind: "int64", Value: "5"},
		"actor.state._unknown_20[1]":            {Kind: "int64", Value: "6"},
		"actor.state._unknown_21":               {Kind: "float", Value: 1.5},
		"actor.state._unknown_22":               {Kind: "string", Value: "Hello"},
		"actor.state._unknown_23._unknown_1":    {Kind: "int64", Value: "7"},
		"actor.state._unknown_23._unknown_1[1]": {Kind: "int64", Value: "8"},
	}
	got := map[string]DiagnosticEntry{}
	for _, e := range snap.Entries {
		got[e.Path] = e
	}
	for path, w := range want {
		e, ok := got[path]
		if !ok || e.Kind != w.Kind || e.Value != w.Value {
			t.Errorf("%s: got %#v want %#v (all %#v)", path, e, w, snap.Entries)
		}
		if v := convertDiagnosticOverlayValue(e); v == nil {
			t.Errorf("%s cannot be shown in the overlay", path)
		}
	}
}
