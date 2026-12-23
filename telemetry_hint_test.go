package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTelemetryOffReadFromGameProfile(t *testing.T) {
	for body, off := range map[string]bool{
		`<Attributes Version="35"><Attr name="GameTelemetryEnabled" value="1"/></Attributes>`: false,
		`<Attributes Version="35"><Attr name="GameTelemetryEnabled" value="0"/></Attributes>`: true,
		`<Attributes Version="35"><Attr name="Other" value="1"/></Attributes>`:                true,
		`<Attributes Version="35"><Attr name="Other" value="1"/>`:                             false, // half-written
		``: false,
	} {
		if got := telemetryIsOff(strings.NewReader(body)); got != off {
			t.Errorf("telemetryIsOff(%q) = %v, want %v", body, got, off)
		}
	}
	root := t.TempDir()
	if readGameProfile(gameInstallation{Root: root, Build: "13461600"}).telemetryOff {
		t.Error("missing profile reported as telemetry off")
	}
	dir := filepath.Join(root, "user", "client", "0", "Profiles", "default")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "attributes.xml"), []byte(`<Attributes/>`), 0600); err != nil {
		t.Fatal(err)
	}
	if !readGameProfile(gameInstallation{Root: root, Build: "13461600"}).telemetryOff {
		t.Error("telemetry off not detected")
	}
	if readGameProfile(gameInstallation{Root: root, Build: "13461599"}).telemetryOff {
		t.Error("hint for a game version without telemetry")
	}
}

func TestTelemetryHintPlate(t *testing.T) {
	a := &Application{configPath: filepath.Join(t.TempDir(), "config.json"), language: "ru", languageChoice: "ru"}
	a.loadTelemetryHint()
	now := time.Unix(5000, 0)
	kind := func() string {
		o, _ := a.telemetryHintPlate(now)
		return o.Kind
	}
	a.telemetryHint.off = true
	if kind() != "" {
		t.Fatal("hint without a running game")
	}
	a.gameInstall.Executable = "StarCitizen.exe"
	o, ok := a.telemetryHintPlate(now)
	if !ok || o.Kind != hintKindTurnOn || o.Text != telemetryMenuPath || o.From != "Включите Game Telemetry в игре" {
		t.Fatalf("unexpected hint %+v", o)
	}
	now = now.Add(time.Hour)
	if kind() != hintKindTurnOn {
		t.Fatal("hint must stay until telemetry works")
	}
	a.telemetryHint.off = false // on in the game, not connected yet
	if kind() != "" {
		t.Fatal("hint shown although telemetry is on")
	}
	a.gameConnected = true
	if o, _ := a.telemetryHintPlate(now); o.Kind != hintKindConnected || !strings.Contains(o.Text, "scop.scitizen.net/agent") {
		t.Fatalf("no settings hint after connecting: %+v", o)
	}
	now = now.Add(telemetryHintFor)
	if kind() != "" {
		t.Fatal("settings hint did not go away")
	}
	// Reconnecting, also after a restart, does not repeat it.
	a.gameConnected = false
	kind()
	a.gameConnected = true
	if kind() != "" {
		t.Fatal("settings hint repeated on reconnect")
	}
	a.loadTelemetryHint()
	if a.telemetryHint.pending {
		t.Fatal("settings hint would repeat after a restart")
	}
}

func TestOrderReplacesHintAndHintNeverFolds(t *testing.T) {
	orderState.mu.Lock()
	orderState.after, orderState.current = 0, nil
	orderState.mu.Unlock()
	a := &Application{configPath: filepath.Join(t.TempDir(), "config.json"), language: "en", languageChoice: "en"}
	a.gameInstall.Executable, a.telemetryHint.off = "StarCitizen.exe", true
	now := time.Unix(6000, 0)
	if _, _, ok := a.currentPlate(now, false); ok {
		t.Fatal("hint shown while hidden")
	}
	if o, age, ok := a.currentPlate(now.Add(time.Hour), true); !ok || !isHint(o) || orderFolded(age) {
		t.Fatalf("hint %+v age %v", o, age)
	}
	acceptOrders([]gameOrder{{ID: 1, Kind: "hold", Title: "Hold", ExpiresIn: 60}}, now)
	if o, _, ok := a.currentPlate(now, true); !ok || o.Kind != "hold" {
		t.Fatalf("order not first: %+v", o)
	}
	orderState.mu.Lock()
	orderState.after, orderState.current = 0, nil
	orderState.mu.Unlock()
}

func TestGameOfflineNoticeOncePerStart(t *testing.T) {
	a := &Application{}
	if a.gameOfflineNoticePending() {
		t.Fatal("notice before the first look for the game")
	}
	a.telemetryHint.observeGameLocked(false, false)
	if !a.gameOfflineNoticePending() {
		t.Fatal("no notice without the game")
	}
	a.markGameOfflineNotified()
	a.telemetryHint.observeGameLocked(false, false)
	if a.gameOfflineNoticePending() {
		t.Fatal("notice repeated")
	}
	a = &Application{}
	a.telemetryHint.observeGameLocked(true, false)
	a.telemetryHint.observeGameLocked(false, false) // the player left the game
	if a.gameOfflineNoticePending() {
		t.Fatal("notice after the game was closed")
	}
}
