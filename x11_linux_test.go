//go:build linux

package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestLinuxOverlayMatchesNativeDefaults(t *testing.T) {
	rows := enabledLinuxRows(defaultSettings())
	names := []string{"uec_balance", "health", "hunger", "thirst", "body_temperature", "external_temperature", "breathable_atmosphere", "ship_class", "speed", "hydrogen_fuel", "boost"}
	if len(rows) != len(names) {
		t.Fatalf("got %d default rows, want %d", len(rows), len(names))
	}
	for i, name := range names {
		if rows[i].Key != name {
			t.Fatalf("row %d: got %s, want %s", i, rows[i].Key, name)
		}
	}
	if linuxOverlayWidth != 260 || linuxTrackLeft != 83 || linuxRowHeight != 25 {
		t.Fatal("Linux overlay no longer matches the compact Windows layout")
	}
	if got := xOverlayHeight(rows); got != 346 {
		t.Fatalf("default overlay height = %d", got)
	}
}

func TestLinuxX11RendersWithLocalSettings(t *testing.T) {
	if _, err := exec.LookPath("Xvfb"); err != nil {
		t.Skip("Xvfb not installed")
	}
	// An isolated X server verifies that the binary actually negotiates X11,
	// creates a native window and issues the painting requests successfully.
	displayNo := 150 + os.Getpid()%10000
	display := fmt.Sprintf(":%d", displayNo)
	socket := fmt.Sprintf("/tmp/.X11-unix/X%d", displayNo)
	if _, err := os.Stat(socket); err == nil {
		t.Skip("test display in use")
	}
	cmd := exec.Command("Xvfb", display, "-screen", "0", "1024x768x24", "-ac", "-nolisten", "tcp")
	out, err := os.CreateTemp(t.TempDir(), "xvfb-*.log")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		t.Skipf("could not start Xvfb: %v", err)
	}
	defer func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() }()
	ready := false
	for i := 0; i < 60; i++ {
		if _, err := os.Stat(socket); err == nil {
			ready = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !ready {
		b, _ := os.ReadFile(out.Name())
		t.Fatalf("Xvfb did not create socket: %s", b)
	}
	t.Setenv("DISPLAY", display)
	t.Setenv("XAUTHORITY", filepath.Join(t.TempDir(), "absent"))
	app := &Application{config: AppConfig{Settings: defaultSettings()}, metrics: map[string]interface{}{
		"uec_balance": int64(15041022), "health": Measure{Current: 100, Max: 100}, "hunger": Measure{Current: 99, Max: 100},
		"thirst": Measure{Current: 99, Max: 100}, "ship_name": "Freelancer", "shields": .75, "hull": .92,
	}, gameConnected: true, gameFrameAt: time.Now(), sampleAt: time.Now()}
	ui, err := newXOverlay(app)
	if err != nil {
		t.Fatal(err)
	}
	defer ui.close()
	if err := ui.showFrame(); err != nil {
		t.Fatal(err)
	}
	if !ui.visible {
		t.Fatal("overlay was not mapped with local-only settings")
	}
	// An X reply acts as an ordered barrier and exposes any earlier drawing
	// errors (bad fonts, GC, dimensions, shape protocol, unsupported opcode).
	response, err := ui.reply(14, 0, u32(ui.window)) // GetGeometry
	if err != nil {
		t.Fatal(err)
	}
	width, height := int(x16(response, 16)), int(x16(response, 18))
	if width < 300 || height != 346 {
		t.Fatalf("X11 window geometry = %dx%d; reply=%x; screen=%+v; sent=%s", width, height, response[:32], ui.screen, ui.lastLayout)
	}
	if !ui.shapeInput {
		t.Fatal("Linux overlay did not register its click-through input region")
	}
	// Tray Hide/Show must alter only the local display, not the site's
	// selected metrics, position, or the game connection.
	var locallyHidden atomic.Bool
	ui.hidden = &locallyHidden
	locallyHidden.Store(true)
	if err := ui.showFrame(); err != nil {
		t.Fatal(err)
	}
	if ui.visible {
		t.Fatal("tray Hide did not unmap overlay")
	}
	locallyHidden.Store(false)
	if err := ui.showFrame(); err != nil {
		t.Fatal(err)
	}
	if !ui.visible {
		t.Fatal("tray Show did not remap overlay")
	}
	// Site overrides take over after successful synchronization, as on Windows.
	app.mu.Lock()
	site := defaultSettings()
	site.Position = "bottom-left"
	site.Overlay = map[string]bool{"ship_name": true}
	app.config.Settings = site
	app.mu.Unlock()
	if err := ui.showFrame(); err != nil {
		t.Fatal(err)
	}
	response, err = ui.reply(14, 0, u32(ui.window))
	if err != nil {
		t.Fatal(err)
	}
	if got := int(x16(response, 18)); got != xOverlayHeight(enabledLinuxRows(site)) {
		t.Fatalf("site-driven overlay height %d", got)
	}
	if got := int(int16(x16(response, 12))); got != 0 {
		t.Fatalf("site-driven position x=%d", got)
	}
	// New layouts must survive real X11 configure, ShapeBounding and drawing.
	app.mu.Lock()
	site.Layout = "tiles"
	site.Theme = "blue"
	site.TilePositions = map[string]TilePoint{"ship_name": {X: 90, Y: 90}}
	app.config.Settings = site
	app.mu.Unlock()
	if err := ui.showFrame(); err != nil {
		t.Fatal(err)
	}
	response, err = ui.reply(14, 0, u32(ui.window))
	if err != nil {
		t.Fatal(err)
	}
	if gotW, gotH := int(x16(response, 16)), int(x16(response, 18)); gotW != 1024 || gotH != 768 {
		t.Fatalf("tiles geometry = %dx%d, want screen-sized", gotW, gotH)
	}
	rects := ui.tileRects(site, enabledLinuxRows(site))
	if len(rects) != 1 || rects[0].x < 0 || rects[0].x+rects[0].w > 1024 || rects[0].y+rects[0].h > 768 {
		t.Fatalf("tile position outside X11 screen: %+v", rects)
	}
	app.mu.Lock()
	site.Layout = "row"
	app.config.Settings = site
	app.mu.Unlock()
	if err := ui.showFrame(); err != nil {
		t.Fatal(err)
	}
	response, err = ui.reply(14, 0, u32(ui.window))
	if err != nil {
		t.Fatal(err)
	}
	if got := int(x16(response, 18)); got != freeTileHeight {
		t.Fatalf("horizontal row height=%d", got)
	}
	if len(ui.rowCards) != 1 || ui.rowCards[0].width >= freeTileWidth {
		t.Fatalf("a single short row tile should be compact: %+v", ui.rowCards)
	}
	if rects := ui.tileRects(site, enabledLinuxRows(site)); len(rects) != 1 || rects[0].w != ui.rowCards[0].width {
		t.Fatalf("row bounding shape does not follow card width: %+v", rects)
	}
	// Restore the standard layout so offline behavior is unchanged.
	app.mu.Lock()
	site.Layout = "stacked"
	app.config.Settings = site
	app.mu.Unlock()
	if err := ui.showFrame(); err != nil {
		t.Fatal(err)
	}
	// Confirm that offline state hides the window without requiring site access.
	app.mu.Lock()
	app.gameConnected = false
	app.mu.Unlock()
	if err := ui.showFrame(); err != nil {
		t.Fatal(err)
	}
	if ui.visible {
		t.Fatal("overlay remained mapped after game disconnected")
	}
	if _, err := ui.reply(14, 0, u32(ui.window)); err != nil {
		t.Fatal(err)
	}
}

func TestXauthorityLocalCookie(t *testing.T) {
	// Xauthority uses big-endian lengths even with a little-endian X11 link.
	hostname, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	add := func(family uint16, host, display string, cookie []byte) {
		_ = binary.Write(&buf, binary.BigEndian, family)
		for _, part := range [][]byte{[]byte(host), []byte(display), []byte("MIT-MAGIC-COOKIE-1"), cookie} {
			_ = binary.Write(&buf, binary.BigEndian, uint16(len(part)))
			buf.Write(part)
		}
	}
	good := bytes.Repeat([]byte{0x42}, 16)
	add(256, hostname, "30", bytes.Repeat([]byte{0x11}, 16))
	add(256, hostname, "31", good)
	add(256, "not-our-host", "31", bytes.Repeat([]byte{0x33}, 16))
	cookieFile := filepath.Join(t.TempDir(), "Xauthority")
	if err := os.WriteFile(cookieFile, buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XAUTHORITY", cookieFile)
	name, received := xCookie("31")
	if name != "MIT-MAGIC-COOKIE-1" || !bytes.Equal(received, good) {
		t.Fatalf("wrong X11 authentication record selected: %q %x", name, received)
	}
}

// enabledLinuxRows lists the catalog rows enabled for the overlay.
func enabledLinuxRows(settings Settings) []MetricSpec {
	rows := make([]MetricSpec, 0, len(settings.Catalog))
	for _, m := range settings.Catalog {
		if settings.Overlay[m.Key] {
			rows = append(rows, m)
		}
	}
	return rows
}
