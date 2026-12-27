//go:build linux

package main

const (
	xGrabKey       = 33
	xUngrabKey     = 34
	xSetInputFocus = 42
	xCodeBase      = 8 // an X11 keycode is the Linux code plus 8

	hotkeyWindowWidth  = 460
	hotkeyWindowHeight = 90
)

// xHotkeyUI: all of it runs in xOverlay.run. The X11 server refuses a key of
// another program with an error, so each grab is followed by a request with
// an answer: grabResults tells whether an error came before that answer.
type xHotkeyUI struct {
	key         string // asked from the server, "" for none
	saved       string // the player's setting last applied
	pending     int
	grabResults chan bool
	releasedAt  uint32
	chosenAt    uint32
	chosen      bool

	open                       chan struct{} // the tray asks for the window
	toggle, changed            func()
	window, gc                 uint32 // the window where the player presses a new key
	busy                       string
	protocols, deleteWindow    uint32
	wmState, stateAbove, focus uint32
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

func (ui *xOverlay) grabHotkey(h hotkey, grab bool) error {
	code := h.key.code + xCodeBase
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

func (ui *xOverlay) setActiveHotkey(value string) {
	ui.app.setActiveHotkey(value)
	if ui.hotkey.changed != nil {
		ui.hotkey.changed()
	}
}

// applyHotkey replaces the grabbed key; an empty value leaves none.
func (ui *xOverlay) applyHotkey(value string) error {
	k := &ui.hotkey
	if h, ok := parseHotkey(k.key); ok {
		if err := ui.grabHotkey(h, false); err != nil {
			return err
		}
	}
	k.key = ""
	h, ok := parseHotkey(value)
	if !ok {
		ui.setActiveHotkey("")
		return nil
	}
	if err := ui.grabHotkey(h, true); err != nil {
		return err
	}
	k.key = value
	k.pending++
	return ui.req(43, 0, nil) // GetInputFocus, only for its answer
}

// syncHotkey applies a setting changed in the tray menu.
func (ui *xOverlay) syncHotkey() error {
	saved := ui.app.savedOverlayHotkey()
	if saved == ui.hotkey.saved {
		return nil
	}
	ui.hotkey.saved = saved
	if err := ui.closeHotkeyWindow(); err != nil {
		return err
	}
	return ui.applyHotkey(saved)
}

func (ui *xOverlay) onGrabResult(granted bool) error {
	k := &ui.hotkey
	k.pending--
	if k.pending > 0 || k.key == "" { // a newer key is on its way, or none
		return nil
	}
	key := k.key
	if !granted {
		logLine("overlay key " + key + " unavailable: used by another program")
		if err := ui.applyHotkey(""); err != nil || k.window == 0 {
			return err
		}
		k.busy = key
		return ui.paintHotkeyWindow()
	}
	ui.setActiveHotkey(key)
	if k.window == 0 {
		return nil
	}
	k.saved = key
	ui.app.saveOverlayHotkey(key)
	ui.setActiveHotkey(key) // the menu shows the saved key too
	logLine("overlay key: " + key)
	return ui.closeHotkeyWindow()
}

// onHotkey toggles the overlay once per press. While the key is held, X11
// sends release and press pairs with the same time.
func (ui *xOverlay) onHotkey(ev []byte) {
	k := &ui.hotkey
	h, ok := parseHotkey(k.key)
	if !ok || ev[1] != h.key.code+xCodeBase || k.toggle == nil {
		return
	}
	at := x32(ev, 4)
	if ev[0]&0x7f == 3 {
		k.releasedAt = at
	} else if k.chosen && at-k.chosenAt < uint32(hotkeyHeldFor.Milliseconds()) {
		k.chosenAt = at
	} else if at != k.releasedAt {
		k.chosen = false
		k.toggle()
	}
}

func (ui *xOverlay) setupHotkeyAtoms() (err error) {
	k := &ui.hotkey
	for _, a := range []struct {
		name string
		atom *uint32
	}{{"WM_PROTOCOLS", &k.protocols}, {"WM_DELETE_WINDOW", &k.deleteWindow}, {"_NET_WM_STATE", &k.wmState}, {"_NET_WM_STATE_ABOVE", &k.stateAbove}} {
		if *a.atom, err = ui.atom(a.name); err != nil {
			return err
		}
	}
	return nil
}

func (ui *xOverlay) openHotkeyWindow() error {
	k := &ui.hotkey
	k.busy = ""
	if k.window != 0 {
		return ui.paintHotkeyWindow()
	}
	if err := ui.applyHotkey(""); err != nil { // the current key can be pressed here too
		return err
	}
	k.window, k.gc = ui.nextID(), ui.nextID()
	area := ui.monitorRect
	create := make([]byte, 28)
	xput32(create, 0, k.window)
	xput32(create, 4, ui.screen.root)
	xput16(create, 8, uint16(int16(area.x+(area.w-hotkeyWindowWidth)/2)))
	xput16(create, 10, uint16(int16(area.y+(area.h-hotkeyWindowHeight)/2)))
	xput16(create, 12, hotkeyWindowWidth)
	xput16(create, 14, hotkeyWindowHeight)
	xput16(create, 18, 1)          // InputOutput
	xput32(create, 24, 1<<1|1<<11) // bgPixel, eventMask
	create = append(create, u32(ui.screen.color(20, 24, 29))...)
	create = append(create, u32(1<<0|1<<15)...) // KeyPress, Exposure
	if err := ui.req(1, 0, create); err != nil {
		return err
	}
	gc := make([]byte, 12)
	xput32(gc, 0, k.gc)
	xput32(gc, 4, k.window)
	xput32(gc, 8, 1<<14) // font
	if err := ui.req(55, 0, append(gc, u32(ui.font)...)); err != nil {
		return err
	}
	property := func(name, kind uint32, format byte, data []byte) error {
		prop := make([]byte, 20)
		xput32(prop, 0, k.window)
		xput32(prop, 4, name)
		xput32(prop, 8, kind)
		prop[12] = format
		xput32(prop, 16, uint32(len(data)/int(format/8)))
		return ui.req(18, 0, append(prop, data...))
	}
	const atom, wmHints, wmName, str = 4, 35, 39, 31
	hints := make([]byte, 36)
	xput32(hints, 0, 1) // InputHint: the window takes the keyboard
	xput32(hints, 4, 1)
	for _, err := range []error{
		property(wmName, str, 8, []byte("SCOP Agent")),
		property(wmHints, wmHints, 32, hints),
		property(k.protocols, atom, 32, u32(k.deleteWindow)),
		property(k.wmState, atom, 32, u32(k.stateAbove)),
	} {
		if err != nil {
			return err
		}
	}
	return ui.req(8, 0, u32(k.window)) // MapWindow; Expose follows
}

func (ui *xOverlay) closeHotkeyWindow() error {
	k := &ui.hotkey
	if k.window == 0 {
		return nil
	}
	window, gc := k.window, k.gc
	k.window, k.gc, k.focus = 0, 0, 0
	if err := ui.req(60, 0, u32(gc)); err != nil { // FreeGC
		return err
	}
	return ui.req(4, 0, u32(window)) // DestroyWindow
}

// onHotkeyWindowEvent handles events of the key window, if ev is one.
func (ui *xOverlay) onHotkeyWindowEvent(ev []byte) (handled bool, err error) {
	k := &ui.hotkey
	if k.window == 0 {
		return false, nil
	}
	cancel := func() (bool, error) {
		if err := ui.closeHotkeyWindow(); err != nil {
			return true, err
		}
		return true, ui.applyHotkey(ui.app.savedOverlayHotkey())
	}
	switch ev[0] & 0x7f {
	case 2: // KeyPress
		if x32(ev, 12) != k.window {
			return false, nil
		}
		const escape = 1
		code, state := ev[1]-xCodeBase, x16(ev, 28)
		if code == escape {
			return cancel()
		}
		for name, key := range hotkeyKeys {
			if key.code == code {
				k.chosen, k.chosenAt = true, x32(ev, 4)
				return true, ui.applyHotkey(formatHotkey(state&4 != 0, state&8 != 0, state&1 != 0, name))
			}
		}
		return true, nil
	case 12: // Expose
		if x32(ev, 4) != k.window {
			return false, nil
		}
		if k.focus == 0 {
			k.focus = k.window
			body := append(u32(k.window), 0, 0, 0, 0)
			if err := ui.req(xSetInputFocus, 1, body); err != nil {
				return true, err
			}
		}
		return true, ui.paintHotkeyWindow()
	case 33: // ClientMessage: the window's close button
		if x32(ev, 4) == k.window && x32(ev, 8) == k.protocols && x32(ev, 12) == k.deleteWindow {
			return cancel()
		}
	}
	return false, nil
}

func (ui *xOverlay) paintHotkeyWindow() error {
	k := &ui.hotkey
	p := &xPainter{ui: ui, win: k.window, gc: k.gc, color: ^uint32(0)}
	p.fill(0, 0, hotkeyWindowWidth, hotkeyWindowHeight, 20, 24, 29)
	tr := ui.app.tr
	if !ui.unicodeFont { // the fallback font has no Cyrillic
		tr = func(key string) string { return trayTranslations["en"][key] }
	}
	title, note := hotkeyWindowText(tr, k.busy)
	line := func(baseline int, text string, r, g, b byte) {
		x := max(8, (hotkeyWindowWidth-len([]rune(text))*ui.fontWidth)/2)
		p.text(x, baseline, text, (hotkeyWindowWidth-16)/ui.fontWidth, r, g, b)
	}
	line(38, title, 241, 244, 248)
	line(64, note, 150, 160, 172)
	return xWrite(ui.conn, p.data.Bytes())
}
