package main

import (
	"encoding/binary"
	"os"
	"testing"
)

// Optional integration test using a local, player-recorded PBFR capture.
// No capture data is included in the distributed source archive.
func TestOptionalCapturedGalaxyCollections(t *testing.T) {
	file := os.Getenv("SCCNC_TELEMETRY_CAPTURE")
	if file == "" {
		t.Skip("set SCCNC_TELEMETRY_CAPTURE to a PBFR recording")
	}
	buf, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	frames := 0
	for len(buf) > 0 {
		if len(buf) < 12 {
			t.Fatal("truncated capture header")
		}
		n := int(binary.LittleEndian.Uint32(buf[8:12]))
		if n < 1 || n > 96*1024 || len(buf)-12 < n {
			t.Fatalf("invalid frame size %d", n)
		}
		frame := buf[12 : 12+n]
		scanned, discoveryErr := scanFrameCapabilities(frame)
		if discoveryErr != nil || len(scanned.Fields) != 0 || len(scanned.Enums) != 0 {
			t.Fatalf("capture frame %d unexpected schema drift %+v: %v", frames, scanned, discoveryErr)
		}
		decoded := decodeCollections(frame, 0)
		if !decoded.HasWeapons || len(decoded.Weapons) != 6 || !decoded.HasCountermeasures || len(decoded.Countermeasures) != 2 {
			t.Fatalf("frame %d: weapons %d, measures %d", frames, len(decoded.Weapons), len(decoded.Countermeasures))
		}
		if decoded.Countermeasures[0].Type != 1 || decoded.Countermeasures[0].Amount != 50 || decoded.Countermeasures[1].Type != 2 || decoded.Countermeasures[1].Amount != 20 {
			t.Fatalf("frame %d: countermeasures %+v", frames, decoded.Countermeasures)
		}
		frames++
		buf = buf[12+n:]
	}
	if frames != 225 {
		t.Fatalf("unexpected frame count %d", frames)
	}
}
