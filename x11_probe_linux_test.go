//go:build linux

package main

import "testing"

func TestGameMonitorSelectionAndEdgeAnchoring(t *testing.T) {
	root := desktopRect{0, 0, 3840, 1080}
	monitors := []desktopRect{{0, 0, 1920, 1080}, {1920, 0, 1920, 1080}}
	for _, tt := range []struct {
		name           string
		game, expected desktopRect
	}{
		{"left", desktopRect{0, 0, 1920, 1080}, monitors[0]},
		{"right", desktopRect{1920, 0, 1920, 1080}, monitors[1]},
		{"border-cross", desktopRect{1700, 0, 1300, 1080}, monitors[1]},
	} {
		got := monitorForGame(monitors, tt.game, root)
		if got != tt.expected {
			t.Fatalf("%s: selected %+v", tt.name, got)
		}
		for _, pos := range []string{"top-right", "bottom-right", "top-left", "bottom-left"} {
			x, y := overlayCoords(pos, got.x, got.y, got.x+got.w, got.y+got.h, 300, 250)
			if x < got.x || x+300 > got.x+got.w || y < got.y || y+250 > got.y+got.h {
				t.Errorf("%s %s: out of game monitor: %d,%d", tt.name, pos, x, y)
			}
			if pos == "bottom-right" && (x != got.x+got.w-300 || y != got.y+got.h-250) {
				t.Error("gap from monitor edges")
			}
		}
	}
	// Same geometry model also supports secondary screens above/left of origin.
	left := desktopRect{-2560, 0, 2560, 1440}
	if got := monitorForGame([]desktopRect{left, {0, 0, 1920, 1080}}, desktopRect{-2500, 0, 2400, 1400}, root); got != left {
		t.Fatalf("negative origin: %+v", got)
	}
}
func TestStarCitizenFocusClassification(t *testing.T) {
	for _, tc := range []struct {
		class, title string
		wanted       bool
	}{
		{"StarCitizen.exe\x00StarCitizen.exe\x00", "", true},
		{"steam_app_3044910", "Star Citizen", true},
		{"firefox", "Star Citizen - Twitch gaming streams", false}, // a browser must never be mistaken for the game
		{"firefox", "Mozilla Firefox", false},
		{"wine", "My game", false},
	} {
		if got := looksLikeStarCitizen(tc.class, tc.title); got != tc.wanted {
			t.Errorf("%s/%s -> %v", tc.class, tc.title, got)
		}
	}
}
func TestX11UnicodeGlyphsAndCroppedLabels(t *testing.T) {
	output := xTextUnicode("Атмосфера: Безпечна", 100)
	if len(output) != len([]rune("Атмосфера: Безпечна")) || output[0] != 'А' {
		t.Fatalf("unicode lost: %v", output)
	}
	capped := xTextUnicode("Небезпечна", 5)
	if len(capped) != 5 || capped[2] != '.' || capped[3] != '.' || capped[4] != '.' {
		t.Fatalf("missing ellipsis: %v", capped)
	}
}

func TestTranslateCoordinatesWireReply(t *testing.T) {
	reply := make([]byte, 32)
	reply[0], reply[1] = 1, 1 // reply + same_screen
	xput16(reply, 12, uint16(int16(1920)))
	negative := int16(-140)
	xput16(reply, 14, uint16(negative))
	xput16(reply, 16, 9999) // deliberately wrong padding
	x, y, ok := coordsFromTranslateReply(reply)
	if !ok || x != 1920 || y != -140 {
		t.Fatalf("X11 wrong root offset: %d,%d %v", x, y, ok)
	}
	reply[1] = 0
	if _, _, ok = coordsFromTranslateReply(reply); ok {
		t.Fatal("different screen accepted")
	}
}
