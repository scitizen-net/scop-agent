package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestShipGroupHidesWithoutShipTelemetry(t *testing.T) {
	settings := defaultSettings()
	actor := map[string]interface{}{"health": Measure{Current: 99, Max: 100}, "uec_balance": int64(42)}
	got := visibleOverlayRows(settings, actor, true)
	for _, m := range got {
		if m.Group == "ship" {
			t.Fatalf("ship row %s displayed without ship data", m.Key)
		}
	}
	if len(got) != 7 {
		t.Fatalf("got %d character/wallet rows, want 7", len(got))
	}
	// An unavailable cooling field is never evidence of vehicle presence.
	actor["cooling"] = nil
	if shipTelemetryAvailable(settings.Catalog, actor) {
		t.Fatal("unavailable cooling activated Ship")
	}
	actor["shields"] = float64(0) // Zero is a valid telemetry measurement.
	got = visibleOverlayRows(settings, actor, true)
	if len(got) != 11 {
		t.Fatalf("valid zero shield did not restore Ship, rows=%d", len(got))
	}
	if len(visibleOverlayRows(settings, actor, false)) != 7 {
		t.Fatal("stale values visible while disconnected")
	}
	actor["ship_name"] = ""
	delete(actor, "shields")
	if shipTelemetryAvailable(settings.Catalog, actor) {
		t.Fatal("empty ship name activated section")
	}
	actor["ship_class"] = "RSI_Galaxy"
	if !shipTelemetryAvailable(settings.Catalog, actor) {
		t.Fatal("ship class not recognized")
	}
}
func TestOverlayLayoutsAndTileCoordinateBounds(t *testing.T) {
	points := []TilePoint{{0, 0}, {50, 40}, {100, 100}}
	for _, p := range points {
		x, y := screenTileCoords(p, 1920, 1080, 180, 54)
		if x < 0 || y < 0 || x > 1740 || y > 1026 {
			t.Fatalf("off-screen tile %+v => %d,%d", p, x, y)
		}
		next := tileCoordsToPercent(x, y, 1920, 1080, 180, 54)
		if math.Abs(next.X-p.X) > .08 || math.Abs(next.Y-p.Y) > .08 {
			t.Fatalf("tile coordinate did not roundtrip %+v => %+v", p, next)
		}
	}
	for _, pos := range []string{"top-left", "top-center", "top-right", "middle-left", "middle-right", "bottom-left", "bottom-center", "bottom-right"} {
		x, y := overlayCoords(pos, 0, 0, 1920, 1080, 260, 271)
		if x < 0 || y < 0 || x+260 > 1920 || y+271 > 1080 {
			t.Fatalf("position %s off screen: %d,%d", pos, x, y)
		}
	}
	for _, theme := range []string{"classic", "blue", "red", "gold", "purple", "auto"} {
		if !validTheme(theme) {
			t.Fatalf("invalid theme %s", theme)
		}
	}
	if validTilePoint(TilePoint{X: math.NaN(), Y: 3}) || validTilePoint(TilePoint{X: -1, Y: 2}) {
		t.Fatal("invalid tile accepted")
	}
}
func TestTileUpdateUsesSessionAndRevision(t *testing.T) {
	settings := defaultSettings()
	settings.Layout = "tiles"
	settings.Revision = 44
	var writes int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer private-test-token" {
			t.Error("missing bearer token")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/wp-json/sccnc/v1/copilot/tiles":
			var data struct {
				Revision int64                `json:"revision"`
				Tiles    map[string]TilePoint `json:"tile_positions"`
			}
			if e := json.NewDecoder(r.Body).Decode(&data); e != nil {
				t.Error(e)
			}
			if data.Revision != 44 || data.Tiles["health"].X != 25 {
				t.Fatalf("bad tile update: %+v", data)
			}
			settings.TilePositions = data.Tiles
			settings.Revision = 45
			writes++
			_, _ = w.Write([]byte(`{"revision":45,"tile_positions":{"health":{"x":25,"y":30}}}`))
		case "/wp-json/sccnc/v1/copilot/settings":
			_ = json.NewEncoder(w).Encode(settings)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	a := &Application{config: AppConfig{Server: srv.URL, Token: "private-test-token", Settings: defaultSettings()}, client: srv.Client(), configPath: filepath.Join(t.TempDir(), "config.json")}
	if e := a.commitTilePositions(44, map[string]TilePoint{"health": {X: 25, Y: 30}}); e != nil {
		t.Fatal(e)
	}
	if writes != 1 || a.getConfig().Settings.Revision != 45 {
		t.Fatalf("tile update not synced: writes=%d revision=%d", writes, a.getConfig().Settings.Revision)
	}
}

func TestOverlayTouchingActualScreenEdges(t *testing.T) {
	for _, tt := range []struct {
		position string
		x, y     int
	}{
		{"top-left", 0, 0}, {"top-center", 830, 0}, {"top-right", 1660, 0},
		{"middle-left", 0, 404}, {"middle-right", 1660, 404},
		{"bottom-left", 0, 809}, {"bottom-center", 830, 809}, {"bottom-right", 1660, 809},
	} {
		x, y := overlayCoords(tt.position, 0, 0, 1920, 1080, 260, 271)
		if x != tt.x || y != tt.y {
			t.Errorf("%s => (%d,%d), expected (%d,%d)", tt.position, x, y, tt.x, tt.y)
		}
	}
}
func TestFreeTileGridSnapAndAlignment(t *testing.T) {
	width, height := 1920, 1080
	for _, point := range []struct{ x, y int }{{0, 0}, {74, 36}, {186, 44}, {1909, 1070}, {-900, -600}} {
		x, y := snapTileCoords(point.x, point.y, width, height)
		if x < 0 || y < 0 || x+freeTileWidth > width || y+freeTileHeight > height || (x%freeTileStepX != 0 && x != width-freeTileWidth) || (y%freeTileStepY != 0 && y != height-freeTileHeight) {
			t.Errorf("not snapped to an in-screen cell: %d,%d", x, y)
		}
		normalized := snappedTilePoint(point.x, point.y, width, height)
		settings := defaultSettings()
		settings.Layout = "tiles"
		settings.TilePositions["health"] = normalized
		xx, yy := freeTileCoords(settings, MetricSpec{Key: "health"}, 0, width, height)
		if xx != x || yy != y {
			t.Errorf("snapped point drift: %d,%d -> %d,%d", x, y, xx, yy)
		}
	}
	settings := defaultSettings()
	settings.Layout = "tiles"
	for index := 0; index < 20; index++ {
		x, y := freeTileCoords(settings, MetricSpec{Key: "missing"}, index, width, height)
		if x != (index%6)*freeTileStepX || y != (index/6)*freeTileStepY {
			t.Errorf("initial grid at %d: %d,%d", index, x, y)
		}
	}
}

// A compact row is only as wide as its individual content. Bars need a readable
// gauge but a short plain-text value must not inherit the longest card width.
func TestCompactRowCardsWrapWithoutBlankBackground(t *testing.T) {
	rows := []MetricSpec{
		{Key: "health", Short: "HP", Bar: true},
		{Key: "breathable_atmosphere", Short: "Atmo"},
		{Key: "ship_name", Short: "Ship"},
	}
	values := map[string]interface{}{
		"health":                Measure{Current: 92, Max: 100},
		"breathable_atmosphere": true,
		"ship_name":             "RSI Constellation Andromeda",
	}
	measure := func(s string) int { return len([]rune(s)) * 8 }
	cards := rowCardSizesMeasured(rows, values, 1920, measure, nil, nil)
	if cards[0].width >= freeTileWidth || cards[1].width >= freeTileWidth {
		t.Fatalf("short row cells kept the 300-pixel minimum: %+v", cards)
	}
	if cards[0].width == cards[1].width || cards[2].width <= cards[1].width {
		t.Fatalf("row card widths not content-specific: %+v", cards)
	}
	for i, c := range cards {
		label := rows[i].Short + ":"
		value, _, _, _ := displayMetricWithShip(rows[i], values[rows[i].Key], "")
		if c.labelEnd < measure(label)+6 || c.width-c.labelEnd-6 < measure(value) {
			t.Fatalf("label or value clipped for %s (%q): %+v", rows[i].Key, value, c)
		}
	}
	width, height, placed := rowCardsLayout(cards, 1920)
	if height != freeTileHeight {
		t.Fatalf("unexpected second row: %d", height)
	}
	if width != placed[len(placed)-1].x+placed[len(placed)-1].width {
		t.Fatalf("unused background width included: %d %+v", width, placed)
	}
	for i := 1; i < len(placed); i++ {
		if placed[i].x != placed[i-1].x+placed[i-1].width+freeTileGap {
			t.Fatalf("nonuniform gaps in row: %+v", placed)
		}
	}
	width, height, placed = rowCardsLayout(cards, cards[0].width+15)
	if height != len(cards)*freeTileStepY-freeTileGap {
		t.Fatalf("wrap count wrong: h=%d %+v", height, placed)
	}
	if width > cards[0].width+15 {
		t.Fatalf("wrapped row outside monitor width: %d", width)
	}
	for _, card := range placed {
		if card.x < 0 || card.x+card.width > cards[0].width+15 {
			t.Fatalf("wrapped tile off screen: %+v", card)
		}
	}
}
