//go:build windows

package main

import (
	"syscall"
	"time"
	"unsafe"
)

var (
	registerHotKey   = user32.NewProc("RegisterHotKey")
	unregisterHotKey = user32.NewProc("UnregisterHotKey")
	mapVirtualKey    = user32.NewProc("MapVirtualKeyW")
	getKeyState      = user32.NewProc("GetKeyState")
	setFocus         = user32.NewProc("SetFocus")
)

const (
	wmHotkey        = 0x312
	wmKeyDown       = 0x100
	wmKeyUp         = 0x101
	wmSysKeyDown    = 0x104
	wmSysKeyUp      = 0x105
	overlayHotkeyID = 1

	hotkeyWindowWidth  = 460
	hotkeyWindowHeight = 130
)

// windowsHotkeyUI: all of it runs on the UI thread, which is where Windows
// delivers a registered key.
type windowsHotkeyUI struct {
	window uintptr // open while the player presses a new key
	busy   string
	chosen time.Time
}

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
	key = uintptr(h.key.vk)
	if key == 0 {
		key, _, _ = mapVirtualKey.Call(uintptr(h.key.code), 1) // MAPVK_VSC_TO_VK
	}
	return
}

// applyHotkey replaces the registered key; an empty value leaves none.
func (ui *windowsUI) applyHotkey(value string) bool {
	unregisterHotKey.Call(ui.main, overlayHotkeyID)
	active := ""
	if h, ok := parseHotkey(value); ok {
		modifiers, key := windowsHotkey(h)
		if done, _, err := registerHotKey.Call(ui.main, overlayHotkeyID, modifiers, key); done != 0 {
			active = value
		} else {
			logLine("overlay key " + value + " unavailable: " + err.Error())
		}
	}
	ui.app.setActiveHotkey(active)
	return active == value
}

func (ui *windowsUI) onHotkey() {
	if held := time.Since(ui.hotkey.chosen) < hotkeyHeldFor; held {
		ui.hotkey.chosen = time.Now()
		return
	}
	logLine("overlay: toggled by key")
	ui.toggleOverlay()
}

func (ui *windowsUI) turnOffHotkey() {
	ui.closeHotkeyWindow()
	ui.app.saveOverlayHotkey("")
	ui.applyHotkey("")
}

func (ui *windowsUI) openHotkeyWindow() {
	k := &ui.hotkey
	if k.window == 0 {
		module, _, _ := getModule.Call(0)
		width, _, _ := getSystemMetrics.Call(0)
		height, _, _ := getSystemMetrics.Call(1)
		k.window, _, _ = createWindow.Call(exTopmost, uintptr(unsafe.Pointer(wstr(windowClassName))), uintptr(unsafe.Pointer(wstr("SCOP Agent"))),
			0x80C80000, // WS_POPUP|WS_CAPTION|WS_SYSMENU
			(width-hotkeyWindowWidth)/2, (height-hotkeyWindowHeight)/2, hotkeyWindowWidth, hotkeyWindowHeight, ui.main, 0, module, 0)
		if k.window == 0 {
			logLine("overlay key: window could not be created")
			return
		}
		ui.applyHotkey("") // the current key can be pressed here too
	}
	k.busy = ""
	invalidateRect.Call(k.window, 0, 0)
	showWindow.Call(k.window, 5) // SW_SHOW
	foreground.Call(k.window)
	setFocus.Call(k.window)
}

func (ui *windowsUI) closeHotkeyWindow() {
	if window := ui.hotkey.window; window != 0 {
		ui.hotkey.window = 0
		destroyWindow.Call(window)
	}
}

func (ui *windowsUI) cancelHotkeyWindow() {
	ui.closeHotkeyWindow()
	ui.applyHotkey(ui.app.savedOverlayHotkey())
}

// pressedHotkey names the key of a WM_KEYDOWN, or "" for modifiers and keys
// the agent does not offer, such as media keys.
func pressedHotkey(vk, scan byte, extended bool) string {
	for name, key := range hotkeyKeys {
		if key.vk != 0 && key.vk == vk {
			return name
		}
	}
	const enter = 0x0d
	if extended && vk != enter {
		return ""
	}
	for name, key := range hotkeyKeys {
		if key.vk == 0 && key.code == scan {
			return name
		}
	}
	return ""
}

func (ui *windowsUI) onHotkeyWindowKey(wparam, lparam uintptr) {
	if lparam&(1<<30) != 0 { // held since before
		return
	}
	if wparam == 0x1b { // Esc
		ui.cancelHotkeyWindow()
		return
	}
	name := pressedHotkey(byte(wparam), byte(lparam>>16), lparam&(1<<24) != 0)
	if name == "" {
		return
	}
	down := func(vk uintptr) bool {
		state, _, _ := getKeyState.Call(vk)
		return state&0x8000 != 0
	}
	value := formatHotkey(down(0x11), down(0x12), down(0x10), name)
	ui.hotkey.chosen = time.Now()
	if !ui.applyHotkey(value) {
		ui.hotkey.busy = value
		invalidateRect.Call(ui.hotkey.window, 0, 0)
		return
	}
	ui.app.saveOverlayHotkey(value)
	ui.closeHotkeyWindow()
	logLine("overlay key: " + value)
}

func (ui *windowsUI) paintHotkeyWindow() {
	var ps paintStruct
	hdc, _, _ := beginPaint.Call(ui.hotkey.window, uintptr(unsafe.Pointer(&ps)))
	if hdc == 0 {
		return
	}
	defer endPaint.Call(ui.hotkey.window, uintptr(unsafe.Pointer(&ps)))
	fillOverlayRect(hdc, winRect{0, 0, hotkeyWindowWidth, hotkeyWindowHeight}, rgb(20, 24, 29))
	setBkMode.Call(hdc, 1)
	title, note := hotkeyWindowText(ui.app.tr, ui.hotkey.busy)
	draw := func(font, color uintptr, top, bottom int32, text string) {
		old, _, _ := selectObject.Call(hdc, font)
		setTextColor.Call(hdc, color)
		utf16 := syscall.StringToUTF16(text)
		r := winRect{12, top, hotkeyWindowWidth - 20, bottom}
		drawText.Call(hdc, uintptr(unsafe.Pointer(&utf16[0])), uintptr(len(utf16)-1), uintptr(unsafe.Pointer(&r)), dtCenter|dtVCenter|dtSingleLine|dtNoPrefix|dtEndEllipsis)
		selectObject.Call(hdc, old)
	}
	draw(ui.orderPlate.textFont, rgb(241, 244, 248), 14, 48, title)
	draw(ui.orderPlate.foot, rgb(150, 160, 172), 50, 78, note)
}
