package main

import (
	"os"
	"path/filepath"
	"time"
)

// Hints over the game, drawn on the order plate. While the game runs with
// Game Telemetry off, a plate shows where to turn it on; it goes away by
// itself once telemetry works. Then a short hint says where the settings are:
// at the first connection on this computer, and whenever the player has just
// turned telemetry on. "Hide overlay" in the tray hides the hints too.
// Without a running game a tray notification, once per start, asks to run it.

const (
	telemetryHintFor  = 10 * time.Second
	telemetryMenuPath = "Options → Comms, FOIP, VR & Head Tracking → Game Telemetry → Yes"
	hintKindTurnOn    = "hint_turn_on"
	hintKindConnected = "hint_connected"
)

type telemetryHintState struct {
	off       bool // the game's own profile says Game Telemetry is off
	pending   bool // show the settings hint at the next connection
	connected time.Time

	gameLooked    bool // the first look for a running game is done
	offlineNotice bool // still to show, if the first look found no game
}

func telemetryHintFile(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), "telemetry-hint-shown")
}

func (a *Application) loadTelemetryHint() {
	_, err := os.Stat(telemetryHintFile(a.configPath))
	a.telemetryHint.pending = os.IsNotExist(err)
}

// observeGameLocked takes the result of each look for a running game.
func (h *telemetryHintState) observeGameLocked(running, telemetryOff bool) {
	h.off = telemetryOff
	if !h.gameLooked {
		h.gameLooked, h.offlineNotice = true, true
	}
	if running {
		h.offlineNotice = false
	}
}

func (a *Application) gameOfflineNoticePending() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.telemetryHint.offlineNotice
}

func (a *Application) markGameOfflineNotified() {
	a.mu.Lock()
	a.telemetryHint.offlineNotice = false
	a.mu.Unlock()
}

// telemetryHintPlate is the hint to draw now, if any. Call it only while the
// player can see the plate: the short hint counts its time from the first call.
func (a *Application) telemetryHintPlate(now time.Time) (gameOrder, bool) {
	a.mu.Lock()
	h := &a.telemetryHint
	kind, first := "", false
	switch {
	case a.gameInstall.Executable == "":
	case !a.gameConnected:
		if h.off {
			h.pending = true
			kind = hintKindTurnOn
		}
	default:
		if h.pending {
			h.pending, h.connected, first = false, now, true
		}
		if !h.connected.IsZero() && now.Sub(h.connected) < telemetryHintFor {
			kind = hintKindConnected
		}
	}
	a.mu.Unlock()
	if first {
		if err := os.WriteFile(telemetryHintFile(a.configPath), nil, 0600); err != nil {
			logLine("telemetry hint: save failed: " + err.Error())
		}
	}
	switch kind {
	case hintKindTurnOn:
		return gameOrder{Kind: kind, Role: "SCOP Agent", From: a.tr("need_pass"), Text: telemetryMenuPath}, true
	case hintKindConnected:
		return gameOrder{Kind: kind, Role: "SCOP Agent", Text: a.tr("settings_hint")}, true
	}
	return gameOrder{}, false
}

// currentPlate is what the plate window shows now: an order first, else a
// hint. A hint has age zero, so it never folds into the Comm strip.
func (a *Application) currentPlate(now time.Time, hintsVisible bool) (gameOrder, time.Duration, bool) {
	if order, age, ok := currentOrderAge(now); ok {
		return order, age, true
	}
	if !hintsVisible {
		return gameOrder{}, 0, false
	}
	hint, ok := a.telemetryHintPlate(now)
	return hint, 0, ok
}

func isHint(o gameOrder) bool { return o.Kind == hintKindTurnOn || o.Kind == hintKindConnected }

// plateTopPercent: hints sit at the top edge, clear of the game's menus.
func plateTopPercent(o gameOrder) int {
	if isHint(o) {
		return 4
	}
	return 18
}
