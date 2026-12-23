package main

import (
	"slices"
	"strings"
)

// One global key shows or hides the overlay without leaving the game. It is
// chosen on the SCOP Agent page as "Ctrl+Alt+Home"; an empty value turns it
// off. The default has no Star Citizen binding on its key: the game reads the
// keyboard directly and may see the key as well.
const defaultOverlayHotkey = "Ctrl+Alt+Home"

type hotkey struct {
	ctrl, alt, shift bool
	key              string // A-Z, 0-9, F1-F11, Home, End, Insert, PageUp, PageDown
}

// F12 is missing on purpose: Windows reserves it for debuggers.
var hotkeyNamedKeys = []string{"Home", "End", "Insert", "PageUp", "PageDown",
	"F1", "F2", "F3", "F4", "F5", "F6", "F7", "F8", "F9", "F10", "F11"}

// parseHotkey accepts only the canonical form the site saves: two or three
// modifiers, so that the key never takes over ordinary shortcuts like Ctrl+C.
func parseHotkey(value string) (hotkey, bool) {
	parts := strings.Split(value, "+")
	var h hotkey
	h.key = parts[len(parts)-1]
	modifiers := parts[:len(parts)-1]
	var canonical []string
	for _, m := range []struct {
		name string
		on   *bool
	}{{"Ctrl", &h.ctrl}, {"Alt", &h.alt}, {"Shift", &h.shift}} {
		if slices.Contains(modifiers, m.name) {
			*m.on = true
			canonical = append(canonical, m.name)
		}
	}
	if len(canonical) < 2 || !slices.Equal(canonical, modifiers) {
		return hotkey{}, false
	}
	character := len(h.key) == 1 && (h.key[0] >= 'A' && h.key[0] <= 'Z' || h.key[0] >= '0' && h.key[0] <= '9')
	if !character && !slices.Contains(hotkeyNamedKeys, h.key) {
		return hotkey{}, false
	}
	return h, true
}

// setActiveHotkey records the key the desktop has actually given to the agent.
func (a *Application) setActiveHotkey(value string) {
	a.mu.Lock()
	a.activeHotkey = value
	a.mu.Unlock()
}

// overlayMenuItem is the tray label of the show/hide item and the working key.
func (a *Application) overlayMenuItem(visible bool) (label, key string) {
	label = a.tr("show")
	if visible {
		label = a.tr("hide")
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	return label, a.activeHotkey
}
