package main

import (
	"encoding/binary"
	"math"
	"testing"
	"time"
)

func wireFloat32(field int, v float32) []byte {
	result := binary.AppendUvarint(nil, uint64(field<<3|5))
	return binary.LittleEndian.AppendUint32(result, math.Float32bits(v))
}
func packedFloat32(field int, values ...float32) []byte {
	raw := make([]byte, 0, 4*len(values))
	for _, v := range values {
		raw = binary.LittleEndian.AppendUint32(raw, math.Float32bits(v))
	}
	return protoMessage(field, raw)
}
func shieldsFrame(shields []byte) []byte {
	return protoMessage(3, protoMessage(2, protoMessage(10, shields)))
}

func TestShieldFacesAllPackedAndUnpacked(t *testing.T) {
	source := append(packedFloat32(2, .1, .2, .3, .4), wireFloat32(2, .5)...)
	source = append(source, packedFloat32(2, .6, .7)...)
	got := decodeCollections(shieldsFrame(source), 123)
	if !got.HasShieldFaces || len(got.ShieldFaces) != 7 || len(got.Errors) > 0 {
		t.Fatalf("decoded %+v", got)
	}
	if math.Abs(got.ShieldFaces[6]-.7) > 1e-6 {
		t.Fatalf("wrong order: %v", got.ShieldFaces)
	}
	a := &Application{}
	now := time.UnixMilli(1710000000000)
	a.recordCollections(shieldsFrame(source), now)
	out := a.uploadCollections(now.Add(time.Second))
	faces, ok := out["shield_faces"].([]float64)
	if !ok || len(faces) != 7 {
		t.Fatalf("upload: %#v", out)
	}
	empty := decodeCollections(shieldsFrame(nil), 1)
	if !empty.HasShieldFaces || empty.ShieldFaces == nil || len(empty.ShieldFaces) != 0 {
		t.Fatalf("empty shields: %+v", empty)
	}
	absent := decodeCollections(protoMessage(3, protoMessage(2, []byte{})), 1)
	if absent.HasShieldFaces {
		t.Fatal("fabricated absent shield array")
	}
}

func TestShieldFacesMalformedAndOverflow(t *testing.T) {
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"invalid packed length", protoMessage(2, []byte{1, 2, 3})},
		{"non-finite", wireFloat32(2, float32(math.NaN()))},
		{"truncated fixed32", []byte{0x15, 1, 2}},
		{"more than limit", func() []byte {
			raw := make([]byte, 0)
			for i := 0; i < 129; i++ {
				raw = append(raw, wireFloat32(2, float32(i))...)
			}
			return raw
		}()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := decodeCollections(shieldsFrame(tc.data), 1)
			if got.HasShieldFaces || len(got.Errors) == 0 {
				t.Fatalf("accepted invalid collection: %+v", got)
			}
		})
	}
}

func TestUnifiedScannerFindsAllAndRejectsCorrupt(t *testing.T) {
	m := append(protoVarint(2, 0), protoMessage(4, protoVarint(2, 1))...)
	m = append(m, protoMessage(4, protoVarint(3, 1))...)
	entries, ok := repeatedMessages(m, 4, 2)
	if !ok || len(entries) != 2 {
		t.Fatalf("lost repeated messages %#v", entries)
	}
	_, ok = repeatedMessages(append(m, protoMessage(4, nil)...), 4, 2)
	if ok {
		t.Fatal("silent overflow")
	}
	_, ok = repeatedMessages(append(m, []byte{0x12, 0x80}...), 4, 10)
	if ok {
		t.Fatal("accepted malformed unrelated field")
	}
}
