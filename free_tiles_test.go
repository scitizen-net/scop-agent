package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

// A diagnostic field shown in Free tiles keeps its dragged position: the
// desktop sends its stable key and keeps it when the site returns it.
func TestDiagnosticFreeTileCanBeSaved(t *testing.T) {
	path := "actor.state.seat_name"
	key := diagnosticOverlayKey(path)
	settings := defaultSettings()
	settings.Layout = "tiles"
	settings.Revision = 7
	settings.DiagnosticOverlay = map[string]bool{path: true}
	var sent map[string]TilePoint
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/wp-json/sccnc/v1/copilot/tiles":
			var data struct {
				Tiles map[string]TilePoint `json:"tile_positions"`
			}
			if e := json.NewDecoder(r.Body).Decode(&data); e != nil {
				t.Error(e)
			}
			sent = data.Tiles
			settings.TilePositions = data.Tiles
			settings.Revision = 8
			_, _ = w.Write([]byte(`{"revision":8,"tile_positions":{}}`))
		case "/wp-json/sccnc/v1/copilot/settings":
			_ = json.NewEncoder(w).Encode(settings)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	start := defaultSettings()
	start.Layout = "tiles"
	start.DiagnosticOverlay = map[string]bool{path: true}
	a := &Application{config: AppConfig{Server: srv.URL, Token: "t", Settings: start}, client: srv.Client(), configPath: filepath.Join(t.TempDir(), "config.json")}
	// A position left over from a field the user has since removed is dropped
	// instead of blocking the save of every other tile.
	removed := diagnosticOverlayKey("vehicle.removed_field")
	err := a.commitTilePositions(7, map[string]TilePoint{key: {X: 25, Y: 25}, "health": {X: 10, Y: 10}, removed: {X: 1, Y: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := sent[key]; !ok || len(sent) != 2 {
		t.Fatalf("diagnostic tile not sent correctly: %+v", sent)
	}
	if p, ok := a.getConfig().Settings.TilePositions[key]; !ok || p.X != 25 {
		t.Fatalf("diagnostic tile position not kept after settings sync: %+v", a.getConfig().Settings.TilePositions)
	}
	if err := a.commitTilePositions(8, map[string]TilePoint{key: {X: 101, Y: 0}}); err == nil {
		t.Fatal("out-of-range coordinate accepted")
	}
}

// Converting only the card areas of a zeroed surface gives exactly the
// pixels of the old full-monitor keyed pass.
func TestSparseFreeTilesAlphaMatchesFullPass(t *testing.T) {
	const width, height = 64, 40
	bg := [3]byte{20, 25, 30}
	rects := []pixelRect{{2, 3, 20, 12}, {10, 8, 30, 18}, {50, 30, 70, 50}}
	paint := func(canvas []byte, keyed bool) {
		for i := 0; i < len(canvas); i += 4 {
			if keyed {
				canvas[i], canvas[i+1], canvas[i+2], canvas[i+3] = 255, 0, 255, 0
			} else {
				canvas[i], canvas[i+1], canvas[i+2], canvas[i+3] = 0, 0, 0, 0
			}
		}
		for n, r := range rects {
			for y := r.top; y < min(r.bottom, height); y++ {
				for x := r.left; x < min(r.right, width); x++ {
					i := (y*width + x) * 4
					canvas[i], canvas[i+1], canvas[i+2] = bg[2], bg[1], bg[0]
					if x == r.left+1+n { // text-like pixel
						canvas[i], canvas[i+1], canvas[i+2] = 240, 250, 236
					}
				}
			}
		}
	}
	full := make([]byte, width*height*4)
	sparse := make([]byte, width*height*4)
	paint(full, true)
	paint(sparse, false)
	applyOverlayAlpha(full, bg, 50, true)
	applyOverlayAlphaRects(sparse, width, height, rects, bg, 50)
	if !bytes.Equal(full, sparse) {
		t.Fatal("sparse Free tiles alpha differs from the full pass")
	}
}

func BenchmarkFreeTilesAlpha4K(b *testing.B) {
	const width, height = 3840, 2160
	pixels := make([]byte, width*height*4)
	rects := make([]pixelRect, 0, 12)
	for i := 0; i < 12; i++ {
		rects = append(rects, pixelRect{100 + (i%4)*300, 100 + (i/4)*60, 360 + (i%4)*300, 144 + (i/4)*60})
	}
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		clear(pixels)
		applyOverlayAlphaRects(pixels, width, height, rects, [3]byte{20, 25, 30}, 50)
	}
}
