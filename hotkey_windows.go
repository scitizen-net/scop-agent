//go:build windows

package main

var (
	registerHotKey   = user32.NewProc("RegisterHotKey")
	unregisterHotKey = user32.NewProc("UnregisterHotKey")
)

const (
	wmHotkey        = 0x312
	overlayHotkeyID = 1
)

func windowsHotkey(h hotkey) (modifiers, key uintptr) {
	modifiers = 0x4000 // MOD_NOREPEAT
	if h.alt {
		modifiers |= 1
	}
	if h.ctrl {
		modifiers |= 2
	}
	if h.shift {
		modifiers |= 4
	}
	switch h.key {
	case "PageUp":
		key = 0x21
	case "PageDown":
		key = 0x22
	case "End":
		key = 0x23
	case "Home":
		key = 0x24
	case "Insert":
		key = 0x2d
	case "F10":
		key = 0x79
	case "F11":
		key = 0x7a
	default:
		key = uintptr(h.key[0]) // letters and digits
		if len(h.key) == 2 {    // F1-F9
			key = 0x70 + uintptr(h.key[1]-'1')
		}
	}
	return
}

// syncHotkey follows the site setting. Call it on the UI thread: Windows
// delivers the key to the thread that registered it.
func (ui *windowsUI) syncHotkey() {
	wanted := ui.app.getConfig().Settings.OverlayHotkey
	if ui.hotkeySynced && wanted == ui.hotkey {
		return
	}
	unregisterHotKey.Call(ui.main, overlayHotkeyID)
	ui.hotkey, ui.hotkeySynced = wanted, true
	active := ""
	if h, ok := parseHotkey(wanted); ok {
		modifiers, key := windowsHotkey(h)
		if done, _, err := registerHotKey.Call(ui.main, overlayHotkeyID, modifiers, key); done != 0 {
			active = wanted
		} else {
			logLine("overlay key " + wanted + " unavailable: " + err.Error())
		}
	}
	ui.app.setActiveHotkey(active)
}
