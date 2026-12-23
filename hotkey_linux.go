//go:build linux

package main

import "errors"

const (
	xGrabKey   = 33
	xUngrabKey = 34
	xFirstCode = 8 // X11 keycodes are 8-255
)

func xHotkeySym(h hotkey) uint32 {
	switch h.key {
	case "Home":
		return 0xff50
	case "PageUp":
		return 0xff55
	case "PageDown":
		return 0xff56
	case "End":
		return 0xff57
	case "Insert":
		return 0xff63
	case "F10":
		return 0xffc7
	case "F11":
		return 0xffc8
	}
	if len(h.key) == 2 { // F1-F9
		return 0xffbe + uint32(h.key[1]-'1')
	}
	if h.key[0] >= 'A' {
		return uint32(h.key[0]) + 'a' - 'A'
	}
	return uint32(h.key[0])
}

func xHotkeyModifiers(h hotkey) (mask uint16) {
	if h.shift {
		mask |= 1
	}
	if h.ctrl {
		mask |= 4
	}
	if h.alt {
		mask |= 8
	}
	return
}

// loadKeyCodes reads the keyboard map. Call it before run starts reading events.
func (ui *xOverlay) loadKeyCodes() error {
	res, err := ui.reply(101, 0, []byte{xFirstCode, 256 - xFirstCode, 0, 0})
	if err != nil {
		return err
	}
	width := int(res[1])
	if width == 0 || len(res) < 32+(256-xFirstCode)*width*4 {
		return errors.New("invalid X11 keyboard map")
	}
	// The first column of a key wins, so a letter is found on its own key;
	// other layouts (Cyrillic first) have it in a later column.
	ui.keyCodes = make(map[uint32]byte)
	for column := 0; column < width; column++ {
		for code := xFirstCode; code < 256; code++ {
			sym := x32(res, 32+((code-xFirstCode)*width+column)*4)
			if _, known := ui.keyCodes[sym]; !known {
				ui.keyCodes[sym] = byte(code)
			}
		}
	}
	return nil
}

func (ui *xOverlay) grabHotkey(h hotkey, code byte, grab bool) error {
	// CapsLock (2) and NumLock (16) count as modifiers for a grab.
	for _, locks := range []uint16{0, 2, 16, 2 | 16} {
		body := make([]byte, 8)
		xput32(body, 0, ui.screen.root)
		xput16(body, 4, xHotkeyModifiers(h)|locks)
		var err error
		if grab {
			body = append(body, 0, 0, 0, 0)
			body[6], body[7], body[8] = code, 1, 1 // asynchronous pointer and keyboard
			err = ui.req(xGrabKey, 0, body)
		} else {
			err = ui.req(xUngrabKey, code, body)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// syncHotkey follows the site setting. A key taken by another program comes
// back later as an X11 error, see hotkeyRefused.
func (ui *xOverlay) syncHotkey() error {
	wanted := ui.app.getConfig().Settings.OverlayHotkey
	if ui.hotkeySynced && wanted == ui.hotkey {
		return nil
	}
	if h, ok := parseHotkey(ui.hotkey); ok && ui.hotkeyCode != 0 {
		if err := ui.grabHotkey(h, ui.hotkeyCode, false); err != nil {
			return err
		}
	}
	ui.hotkey, ui.hotkeySynced, ui.hotkeyCode = wanted, true, 0
	active := ""
	if h, ok := parseHotkey(wanted); ok {
		if ui.hotkeyCode = ui.keyCodes[xHotkeySym(h)]; ui.hotkeyCode != 0 {
			if err := ui.grabHotkey(h, ui.hotkeyCode, true); err != nil {
				return err
			}
			active = wanted
		} else {
			logLine("overlay key " + wanted + " is not on this keyboard")
		}
	}
	ui.setActiveHotkey(active)
	return nil
}

func (ui *xOverlay) setActiveHotkey(value string) {
	ui.app.setActiveHotkey(value)
	if ui.hotkeyChanged != nil {
		ui.hotkeyChanged()
	}
}

func (ui *xOverlay) hotkeyRefused() {
	if _, active := ui.app.overlayMenuItem(false); active != "" {
		logLine("overlay key " + active + " unavailable: used by another program")
		ui.setActiveHotkey("")
	}
}

// onKey toggles the overlay once per press. While the key is held, X11 sends
// release and press pairs with the same time.
func (ui *xOverlay) onKey(ev [32]byte) {
	pressed, at := ev[0]&0x7f == 2, x32(ev[:], 4)
	if ev[1] != ui.hotkeyCode || ui.toggle == nil {
		return
	}
	if !pressed {
		ui.keyReleased = at
	} else if at != ui.keyReleased {
		ui.toggle()
	}
}
