package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// One global key shows or hides the overlay without leaving the game. The
// player chooses any key, alone or with modifiers, in the tray menu; it is
// written as "Alt+Home", and an empty value turns it off. The default has no
// Star Citizen binding, and no Ctrl: Ctrl alone is strafe down in the game.
const defaultOverlayHotkey = "Alt+Home"

// While a newly chosen key is still held down, its repeats must not toggle.
const hotkeyHeldFor = 700 * time.Millisecond

type hotkey struct {
	ctrl, alt, shift bool
	key              hotkeyKey
}

// hotkeyKey is one physical key, the same in every keyboard layout. Its code
// is the Linux one; for keys of the main block that is also the PC scan code,
// and Windows finds the virtual key by it. Other keys have vk set.
type hotkeyKey struct{ code, vk byte }

var hotkeyKeys = func() map[string]hotkeyKey {
	keys := map[string]hotkeyKey{
		"-": {code: 12}, "=": {code: 13}, "Backspace": {code: 14}, "Tab": {code: 15},
		"[": {code: 26}, "]": {code: 27}, "Enter": {code: 28},
		";": {code: 39}, "'": {code: 40}, "`": {code: 41}, "\\": {code: 43},
		",": {code: 51}, ".": {code: 52}, "/": {code: 53}, "Space": {code: 57},

		"Home": {102, 0x24}, "End": {107, 0x23}, "Insert": {110, 0x2d}, "Delete": {111, 0x2e},
		"PageUp": {104, 0x21}, "PageDown": {109, 0x22},
		"Up": {103, 0x26}, "Down": {108, 0x28}, "Left": {105, 0x25}, "Right": {106, 0x27},
		"Pause": {119, 0x13}, "ScrollLock": {70, 0x91},

		"Num*": {55, 0x6a}, "NumPlus": {78, 0x6b}, "Num-": {74, 0x6d}, "Num.": {83, 0x6e}, "Num/": {98, 0x6f},
	}
	for first, row := range map[byte]string{2: "1234567890", 16: "QWERTYUIOP", 30: "ASDFGHJKL", 44: "ZXCVBNM"} {
		for i := range len(row) {
			keys[row[i:i+1]] = hotkeyKey{code: first + byte(i)}
		}
	}
	for digit, code := range []byte{82, 79, 80, 81, 75, 76, 77, 71, 72, 73} {
		keys[fmt.Sprintf("Num%d", digit)] = hotkeyKey{code, 0x60 + byte(digit)}
	}
	for i := range byte(24) {
		code := 59 + i // F1-F10
		if i >= 12 {
			code = 183 + i - 12 // F13-F24
		} else if i >= 10 {
			code = 87 + i - 10 // F11, F12
		}
		keys[fmt.Sprintf("F%d", i+1)] = hotkeyKey{code, 0x70 + i}
	}
	return keys
}()

// formatHotkey writes modifiers in the order parseHotkey expects.
func formatHotkey(ctrl, alt, shift bool, key string) string {
	value := ""
	if ctrl {
		value += "Ctrl+"
	}
	if alt {
		value += "Alt+"
	}
	if shift {
		value += "Shift+"
	}
	return value + key
}

func parseHotkey(value string) (hotkey, bool) {
	parts := strings.Split(value, "+")
	modifiers, name := parts[:len(parts)-1], parts[len(parts)-1]
	h := hotkey{ctrl: slices.Contains(modifiers, "Ctrl"), alt: slices.Contains(modifiers, "Alt"), shift: slices.Contains(modifiers, "Shift")}
	key, known := hotkeyKeys[name]
	if !known || formatHotkey(h.ctrl, h.alt, h.shift, name) != value {
		return hotkey{}, false
	}
	h.key = key
	return h, true
}

func hotkeyFile(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), "overlay-key.json")
}

type savedHotkey struct {
	Key string `json:"key"`
}

// loadOverlayHotkey reads the player's key. Agent 0.13.0 kept it on the site
// and left a copy in config.json: a key chosen there, or none, moves over
// once, while its old default gives way to the new one.
func (a *Application) loadOverlayHotkey() {
	valid := func(key string) bool {
		_, ok := parseHotkey(key)
		return ok || key == ""
	}
	a.overlayHotkey = defaultOverlayHotkey
	var saved savedHotkey
	if data, err := os.ReadFile(hotkeyFile(a.configPath)); err == nil {
		if json.Unmarshal(data, &saved) == nil && valid(saved.Key) {
			a.overlayHotkey = saved.Key
		}
		return
	}
	var old struct {
		Settings struct {
			Key *string `json:"overlay_hotkey"`
		} `json:"settings"`
	}
	if data, err := os.ReadFile(a.configPath); err == nil && json.Unmarshal(data, &old) == nil {
		if key := old.Settings.Key; key != nil && *key != "Ctrl+Alt+Home" && valid(*key) {
			a.saveOverlayHotkey(*key)
		}
	}
}

func (a *Application) saveOverlayHotkey(key string) {
	a.mu.Lock()
	a.overlayHotkey = key
	a.mu.Unlock()
	data, _ := json.Marshal(savedHotkey{key})
	path := hotkeyFile(a.configPath)
	err := os.WriteFile(path+".tmp", data, 0600)
	if err == nil {
		err = os.Rename(path+".tmp", path)
	}
	if err != nil {
		logLine("overlay key: save failed: " + err.Error())
	}
}

func (a *Application) savedOverlayHotkey() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.overlayHotkey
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

// hotkeyMenuLabel heads the submenu where the key is changed or turned off.
func (a *Application) hotkeyMenuLabel() string {
	key := a.savedOverlayHotkey()
	if key == "" {
		key = a.tr("key_none")
	} else if _, active := a.overlayMenuItem(false); active != key {
		key = fmt.Sprintf(a.tr("key_taken"), key)
	}
	return fmt.Sprintf(a.tr("key_menu"), key)
}

// hotkeyWindowText is the window where the player presses a new key; busy is
// a key just pressed that another program already uses.
func hotkeyWindowText(tr func(string) string, busy string) (title, note string) {
	if busy != "" {
		return fmt.Sprintf(tr("key_busy"), busy), tr("key_again")
	}
	return tr("key_press"), tr("key_cancel")
}
