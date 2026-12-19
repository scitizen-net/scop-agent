package main

import (
	"encoding/binary"
	"math"
	"testing"
)

func floatField(tag int, v float32) []byte {
	d := []byte{byte(tag<<3 | 5), 0, 0, 0, 0}
	binary.LittleEndian.PutUint32(d[1:], math.Float32bits(v))
	return d
}
func msgField(tag int, payload []byte) []byte {
	return append([]byte{byte(tag<<3 | 2), byte(len(payload))}, payload...)
}
func TestDecodeTelemetry(t *testing.T) {
	gauge := append(floatField(1, 71), floatField(2, 100)...)
	inst := append(floatField(1, 45.2), msgField(4, gauge)...)
	flight := msgField(3, inst)
	vehicle := msgField(2, append(msgField(8, flight), floatField(11, 80)...))
	vitals := msgField(1, gauge)
	frame := append(msgField(3, vehicle), msgField(6, msgField(1, vitals))...)
	result := decodeGameFrame(frame)
	if result["speed"].(float64) < 45.19 {
		t.Errorf("speed: %v", result["speed"])
	}
	if result["hull"].(float64) != 80 {
		t.Errorf("hull: %v", result["hull"])
	}
	if result["health"].(Measure).Max != 100 {
		t.Errorf("health: %v", result["health"])
	}
	if result["g_force"].(Measure).Current != 71 {
		t.Errorf("g meter: %v", result["g_force"])
	}
	if result["altitude"].(float64) != 0 {
		t.Errorf("proto3 omitted zero must be 0")
	}
}
func TestRejectBadPayload(t *testing.T) {
	_, err := fields([]byte{0xff})
	if err == nil {
		t.Fatal("malformed varint accepted")
	}
	_, err = fields([]byte{0x0a, 0x14, 0x01})
	if err == nil {
		t.Fatal("invalid length accepted")
	}
}

func TestUECBalance(t *testing.T) {
	// actor.state.uec_balance: explicit protobuf int64, wire tag 4.
	balance := []byte{0x20, 0x95, 0x9a, 0xef, 0x3a} // 123456789
	frame := msgField(6, msgField(2, balance))
	got := decodeGameFrame(frame)
	if got["uec_balance"] != int64(123456789) {
		t.Fatalf("unexpected wallet balance: %v", got["uec_balance"])
	}
	if label, _, _ := formattedMetric(got["uec_balance"]); label != "123456789" {
		t.Fatalf("unexpected wallet format: %s", label)
	}
}
