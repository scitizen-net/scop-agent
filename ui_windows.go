//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

var (
	user32                = syscall.NewLazyDLL("user32.dll")
	gdi32                 = syscall.NewLazyDLL("gdi32.dll")
	shell32               = syscall.NewLazyDLL("shell32.dll")
	kernel32              = syscall.NewLazyDLL("kernel32.dll")
	registerClass         = user32.NewProc("RegisterClassExW")
	createWindow          = user32.NewProc("CreateWindowExW")
	defWindowProc         = user32.NewProc("DefWindowProcW")
	getMessage            = user32.NewProc("GetMessageW")
	translateMessage      = user32.NewProc("TranslateMessage")
	dispatchMessage       = user32.NewProc("DispatchMessageW")
	postQuit              = user32.NewProc("PostQuitMessage")
	destroyWindow         = user32.NewProc("DestroyWindow")
	postMessage           = user32.NewProc("PostMessageW")
	showWindow            = user32.NewProc("ShowWindow")
	setWindowPos          = user32.NewProc("SetWindowPos")
	invalidateRect        = user32.NewProc("InvalidateRect")
	setLayered            = user32.NewProc("SetLayeredWindowAttributes")
	updateLayeredWindow   = user32.NewProc("UpdateLayeredWindow")
	createCompatibleDC    = gdi32.NewProc("CreateCompatibleDC")
	createDIBSection      = gdi32.NewProc("CreateDIBSection")
	gdiFlush              = gdi32.NewProc("GdiFlush")
	deleteDC              = gdi32.NewProc("DeleteDC")
	beginPaint            = user32.NewProc("BeginPaint")
	endPaint              = user32.NewProc("EndPaint")
	textOut               = gdi32.NewProc("TextOutW")
	drawText              = user32.NewProc("DrawTextW")
	setTextColor          = gdi32.NewProc("SetTextColor")
	getTextExtentPoint    = gdi32.NewProc("GetTextExtentPoint32W")
	getDC                 = user32.NewProc("GetDC")
	releaseDC             = user32.NewProc("ReleaseDC")
	setBkMode             = gdi32.NewProc("SetBkMode")
	createFont            = gdi32.NewProc("CreateFontW")
	selectObject          = gdi32.NewProc("SelectObject")
	createBrush           = gdi32.NewProc("CreateSolidBrush")
	fillRect              = user32.NewProc("FillRect")
	deleteObject          = gdi32.NewProc("DeleteObject")
	loadImage             = user32.NewProc("LoadImageW")
	notifyIcon            = shell32.NewProc("Shell_NotifyIconW")
	createMenu            = user32.NewProc("CreatePopupMenu")
	appendMenu            = user32.NewProc("AppendMenuW")
	trackMenu             = user32.NewProc("TrackPopupMenu")
	destroyMenu           = user32.NewProc("DestroyMenu")
	getCursorPos          = user32.NewProc("GetCursorPos")
	foreground            = user32.NewProc("SetForegroundWindow")
	workArea              = user32.NewProc("SystemParametersInfoW")
	getSystemMetrics      = user32.NewProc("GetSystemMetrics")
	getForegroundWindow   = user32.NewProc("GetForegroundWindow")
	monitorFromWindow     = user32.NewProc("MonitorFromWindow")
	getMonitorInfo        = user32.NewProc("GetMonitorInfoW")
	getModule             = kernel32.NewProc("GetModuleHandleW")
	registerWindowMessage = user32.NewProc("RegisterWindowMessageW")
	messageBox            = user32.NewProc("MessageBoxW")
	destroyIcon           = user32.NewProc("DestroyIcon")
	isWindowVisible       = user32.NewProc("IsWindowVisible")
	isIconic              = user32.NewProc("IsIconic")
	enumWindows           = user32.NewProc("EnumWindows")
	windowPID             = user32.NewProc("GetWindowThreadProcessId")
	openProcess           = kernel32.NewProc("OpenProcess")
	closeHandle           = kernel32.NewProc("CloseHandle")
	queryImageName        = kernel32.NewProc("QueryFullProcessImageNameW")
	getWindowLong         = user32.NewProc("GetWindowLongPtrW")
	setWindowLong         = user32.NewProc("SetWindowLongPtrW")
	setCapture            = user32.NewProc("SetCapture")
	releaseCapture        = user32.NewProc("ReleaseCapture")
	setTimer              = user32.NewProc("SetTimer")
	killTimer             = user32.NewProc("KillTimer")
	setStdHandle          = kernel32.NewProc("SetStdHandle")
)

const (
	wmDestroy         = 2
	wmClose           = 0x10
	wmTimer           = 0x113
	uiHeartbeat       = 27183
	uiAnimationTimer  = 27185
	wmPaint           = 0xf
	wmCommand         = 0x111
	wmRightUp         = 0x205
	wmLeftDblClick    = 0x203
	wmTray            = 0x8000 + 17
	wmRefresh         = 0x8000 + 18
	wmTileSynced      = 0x8000 + 19
	wmLeftDown        = 0x201
	wmLeftUp          = 0x202
	wmMouseMove       = 0x200
	uiVisibilityTimer = 27184
	menuOpen          = 1001
	menuExit          = 1002
	menuAutoHide      = 1003
	menuEditTiles     = 1004
	menuSite          = 1005
	menuUpdate        = 1006
	menuLanguageAuto  = 1010
	menuLanguageEN    = 1011
	menuLanguageRU    = 1012
	menuLanguageUK    = 1013

	windowClassName = "ScopAgentWindow"

	menuKeyChange = 1018
	menuKeyOff    = 1019

	menuWebRTC    = 1015
	menuPaste     = 1016
	menuShareData = 1017
	mfDisabled    = 0x1
	mfPopup       = 0x10
	mfChecked     = 0x8
	mfSeparator   = 0x800
	exLayered     = 0x80000
	exTopmost     = 8
	exTransparent = 0x20
	exToolwindow  = 0x80
	exNoactivate  = 0x8000000
	wsPopup       = 0x80000000
	swHide        = 0

	// Narrower overlay with wide, in-row gauges and centered values.
	overlayWidth       = 260
	overlayMargin      = 10
	overlayLabelRight  = 79
	overlayTrackLeft   = 83
	overlayTop         = 8
	overlayBottom      = 9
	overlayRowHeight   = 25
	overlayGroupHeight = 27
	dtCenter           = 0x0001
	dtVCenter          = 0x0004
	dtSingleLine       = 0x0020
	dtNoPrefix         = 0x0800
	dtEndEllipsis      = 0x8000
)

type winClass struct {
	size       uint32
	style      uint32
	wndProc    uintptr
	clsExtra   int32
	wndExtra   int32
	instance   uintptr
	icon       uintptr
	cursor     uintptr
	background uintptr
	menu       *uint16
	name       *uint16
	smallIcon  uintptr
}
type winPoint struct{ x, y int32 }
type winSize struct{ cx, cy int32 }
type winRect struct{ left, top, right, bottom int32 }
type winMonitorInfo struct {
	size          uint32
	monitor, work winRect
	flags         uint32
}
type winMsg struct {
	hwnd    uintptr
	msg     uint32
	wparam  uintptr
	lparam  uintptr
	time    uint32
	pt      winPoint
	private uint32
}
type winBitmapInfo struct {
	size, width, height         uint32
	planes, bitCount            uint16
	compression, sizeImage      uint32
	xPels, yPels                int32
	colorsUsed, colorsImportant uint32
	color                       uint32
}
type winBlendFunction struct{ op, flags, constantAlpha, alphaFormat byte }

type paintStruct struct {
	hdc       uintptr
	erase     int32
	rect      winRect
	restore   int32
	incupdate int32
	reserved  [32]byte
}
type notifyData struct {
	size      uint32
	hwnd      uintptr
	uid       uint32
	flags     uint32
	callback  uint32
	icon      uintptr
	tip       [128]uint16
	state     uint32
	stateMask uint32
	info      [256]uint16
	version   uint32
	title     [64]uint16
	infoFlags uint32
	guid      [16]byte
	balloon   uintptr
}

type winTile struct {
	key  string
	rect winRect
}

// "Hide overlay" lasts until the agent is restarted and is not saved: a saved
// one left players without an overlay after an update, with no visible reason.
type localUIState struct {
	HideOnMinimize bool `json:"hide_when_minimized"`
}

var win *windowsUI

func uiStatePath() string {
	home, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "SCOPAgent", "overlay-ui.json")
}
func (ui *windowsUI) loadLocalState() {
	// Fresh 0.3 installations hide the overlay when switching away from the game.
	// Existing explicit user choices are read unchanged from overlay-ui.json.
	ui.hideOnMinimize = true
	b, e := os.ReadFile(uiStatePath())
	if e != nil {
		return
	}
	var state localUIState
	if json.Unmarshal(b, &state) == nil {
		ui.hideOnMinimize = state.HideOnMinimize
	}
}
func (ui *windowsUI) saveLocalState() {
	path := uiStatePath()
	if path == "" {
		return
	}
	b, _ := json.Marshal(localUIState{ui.hideOnMinimize})
	if e := os.WriteFile(path, b, 0600); e != nil {
		logLine("overlay: settings save failed: " + e.Error())
	}
}

type gameWindowProbe struct {
	found     bool
	minimized bool
	active    bool
	monitor   winRect
	checked   map[uint32]bool
	pid       uint32
	exePath   string
}

// Register just one native callback for the lifetime of the process. Go's
// syscall.NewCallback allocations cannot be freed; allocating one every
// second would exhaust its Windows callback table during normal play.
var gameEnumCallback = syscall.NewCallback(func(hwnd, context uintptr) uintptr {
	probe := (*gameWindowProbe)(unsafe.Pointer(context))
	var pid uint32
	windowPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 {
		return 1
	}
	matched, known := probe.checked[pid]
	if !known {
		handle, _, _ := openProcess.Call(0x1000, 0, uintptr(pid))
		if handle == 0 {
			probe.checked[pid] = false
			return 1
		}
		buffer := make([]uint16, 512)
		length := uint32(len(buffer))
		ok, _, _ := queryImageName.Call(handle, 0, uintptr(unsafe.Pointer(&buffer[0])), uintptr(unsafe.Pointer(&length)))
		closeHandle.Call(handle)
		path := ""
		if ok != 0 {
			path = syscall.UTF16ToString(buffer[:length])
		}
		matched = strings.EqualFold(filepath.Base(path), "StarCitizen.exe")
		if matched && probe.exePath == "" {
			probe.exePath = path
			probe.pid = pid
		}
		probe.checked[pid] = matched
	}
	if !matched {
		return 1
	}
	visible, _, _ := isWindowVisible.Call(hwnd)
	if visible == 0 {
		return 1
	}
	probe.found = true
	iconic, _, _ := isIconic.Call(hwnd)
	probe.minimized = iconic != 0
	foreground, _, _ := getForegroundWindow.Call()
	var foregroundPID uint32
	if foreground != 0 {
		windowPID.Call(foreground, uintptr(unsafe.Pointer(&foregroundPID)))
	}
	probe.active = !probe.minimized && foregroundPID == pid
	hmonitor, _, _ := monitorFromWindow.Call(hwnd, 2) // MONITOR_DEFAULTTONEAREST.
	if hmonitor != 0 {
		var info winMonitorInfo
		info.size = uint32(unsafe.Sizeof(info))
		if ok, _, _ := getMonitorInfo.Call(hmonitor, uintptr(unsafe.Pointer(&info))); ok != 0 {
			probe.monitor = info.monitor // Actual output bounds, including taskbar.
		}
	}
	return 0
})

func runningGameProcess() (string, uint32) {
	probe := &gameWindowProbe{checked: make(map[uint32]bool)}
	enumWindows.Call(gameEnumCallback, uintptr(unsafe.Pointer(probe)))
	return probe.exePath, probe.pid
}
func gameWindowState() (found, inactive bool, monitor winRect) {
	probe := &gameWindowProbe{checked: make(map[uint32]bool)}
	enumWindows.Call(gameEnumCallback, uintptr(unsafe.Pointer(probe)))
	return probe.found, probe.found && (!probe.active || probe.minimized), probe.monitor
}

func mouseCoord(v uintptr) int   { return int(int16(v & 0xffff)) }
func themeWin(c [3]byte) uintptr { return rgb(c[0], c[1], c[2]) }

type windowsUI struct {
	app                   *Application
	main                  uintptr
	overlay               uintptr
	icon                  uintptr
	font                  uintptr
	visible               bool
	manualOpen            bool
	manualHidden          bool
	hideOnMinimize        bool
	autoHidden            bool
	bypassAutoHide        bool
	editTiles             bool
	tilePositions         map[string]TilePoint
	dragKey               string
	dragDX, dragDY        int
	bounds                winRect
	tiles                 []winTile
	trayAdded             bool
	lastTrayHint          string
	lastHidden            string
	lastLayout            string
	notifiedVersion       string
	lastGameNotice        time.Time
	lastGameNoticeAttempt time.Time
	taskbarCreated        uint32
	width                 int32
	height                int32
	tileWidth             int32
	labelEnd              int32
	rowColumns            int
	rowCards              []rowCard
	refreshPending        atomic.Bool
	firstPaint            bool
	timerRunning          bool
	bitmapDC              uintptr
	bitmap                uintptr
	previousBitmap        uintptr
	bitmapBits            unsafe.Pointer
	bitmapWidth           int32
	bitmapHeight          int32
	layeredFallback       bool
	sparseAlpha           bool // Free tiles: only tile areas need alpha conversion.
	themeState            overlayThemeState
	orderPlate            windowsOrderPlate
	hotkey                windowsHotkeyUI
}

func wstr(s string) *uint16    { return syscall.StringToUTF16Ptr(s) }
func rgb(r, g, b byte) uintptr { return uintptr(uint32(r) | uint32(g)<<8 | uint32(b)<<16) }

func proc(hwnd uintptr, message uint32, wparam, lparam uintptr) (result uintptr) {
	defer func() {
		if p := recover(); p != nil {
			logLine(fmt.Sprintf("FATAL Windows callback panic: message=0x%x window=0x%x: %v\n%s", message, hwnd, p, debug.Stack()))
			result = 0
		}
	}()
	if win != nil {
		if win.taskbarCreated != 0 && message == win.taskbarCreated {
			logLine("tray: Windows Explorer taskbar recreated; restoring icon")
			win.trayAdded = false
			win.notifyTray()
			return 0
		}
		switch message {
		case wmTray:
			if lparam == wmRightUp {
				logLine("tray: context menu requested")
				win.popup()
				return 0
			}
			if lparam == wmLeftDblClick {
				logLine("tray: overlay toggled by double click")
				win.toggleOverlay()
				return 0
			}
		case wmHotkey:
			win.onHotkey()
			return 0
		case wmKeyDown, wmSysKeyDown, wmKeyUp, wmSysKeyUp:
			if hwnd != 0 && hwnd == win.hotkey.window {
				if message == wmKeyDown || message == wmSysKeyDown {
					win.onHotkeyWindowKey(wparam, lparam)
				}
				return 0 // Alt+F4, Alt+Space and F10 are keys here, not commands
			}
		case wmRefresh:
			win.refreshPending.Store(false)
			win.refresh()
			return 0
		case wmCommand:
			switch wparam & 0xffff {
			case menuOpen:
				win.toggleOverlay()
				return 0
			case menuKeyChange:
				win.openHotkeyWindow()
				return 0
			case menuKeyOff:
				win.turnOffHotkey()
				return 0
			case menuAutoHide:
				win.hideOnMinimize = !win.hideOnMinimize
				win.bypassAutoHide = false
				_, inactive, _ := gameWindowState()
				win.autoHidden = win.hideOnMinimize && inactive && !win.editTiles
				win.saveLocalState()
				win.refresh()
				return 0
			case menuPaste:
				win.app.pastePassphrase()
				return 0
			case menuWebRTC:
				current := win.app.getConfig().Settings.WebRTC
				go func() {
					if err := win.app.setWebRTCPreference(!current); err != nil {
						logLine("WebRTC preference: " + err.Error())
					}
				}()
				return 0
			case menuShareData:
				go win.app.toggleDataSharing()
				return 0
			case menuUpdate:
				openBrowser(updateDownloadURL())
				return 0
			case menuSite:
				openBrowser(win.app.downloadPageURL())
				return 0
			case menuLanguageAuto, menuLanguageEN, menuLanguageRU, menuLanguageUK:
				choices := map[uintptr]string{menuLanguageAuto: "auto", menuLanguageEN: "en", menuLanguageRU: "ru", menuLanguageUK: "uk"}
				if err := win.app.setLanguage(choices[wparam&0xffff]); err != nil {
					logLine("language: save failed: " + err.Error())
				}
				return 0
			case menuEditTiles:
				win.editTiles = !win.editTiles
				_, inactive, _ := gameWindowState()
				win.autoHidden = win.hideOnMinimize && inactive && !win.editTiles
				win.refresh()
				return 0
			case menuExit:
				logLine("tray: Exit selected")
				win.removeTray()
				if win.overlay != 0 {
					destroyWindow.Call(win.overlay)
				}
				destroyWindow.Call(win.main)
				return 0
			}
		case wmTimer:
			if hwnd != 0 && hwnd == win.orderPlate.window && wparam == orderTickerTimer {
				win.tickOrder()
				return 0
			}
			if hwnd == win.main && wparam == uiVisibilityTimer {
				win.updateTrayHint()
				win.refreshOrder()
				_, inactive, _ := gameWindowState()
				if !inactive {
					win.bypassAutoHide = false
				}
				hidden := inactive && win.hideOnMinimize && !win.bypassAutoHide && !win.editTiles
				if hidden != win.autoHidden {
					win.autoHidden = hidden
					win.refresh()
				}
				return 0
			}
			if hwnd == win.main && wparam == uiAnimationTimer {
				if win.visible {
					_, metrics, _, online := win.app.renderSnapshot()
					if online {
						fx := win.app.overlayEffectsSnapshot()
						low, _ := lowHealthFlash(metrics["health"], time.Now())
						if low || fx.active(time.Now()) {
							invalidateRect.Call(win.overlay, 0, 0)
						}
					}
				}
				return 0
			}
			if hwnd == win.main && wparam == uiHeartbeat {
				logLine(fmt.Sprintf("ui heartbeat: tray=%t overlay_created=%t overlay_visible=%t first_paint=%t", win.trayAdded, win.overlay != 0, win.visible, win.firstPaint))
				return 0
			}
		case wmClose:
			if hwnd != 0 && hwnd == win.hotkey.window {
				win.cancelHotkeyWindow()
				return 0
			}
			if hwnd == win.main {
				logLine("ui: WM_CLOSE on hidden tray owner ignored; Exit is in tray menu")
				return 0
			}
		case wmTileSynced:
			win.tilePositions = nil
			win.refresh()
			return 0
		case wmLeftDown:
			if hwnd == win.overlay && win.editTiles {
				x, y := mouseCoord(lparam), mouseCoord(lparam>>16)
				for i := len(win.tiles) - 1; i >= 0; i-- {
					t := win.tiles[i]
					if x >= int(t.rect.left) && x < int(t.rect.right) && y >= int(t.rect.top) && y < int(t.rect.bottom) {
						win.dragKey = t.key
						win.dragDX = x - int(t.rect.left)
						win.dragDY = y - int(t.rect.top)
						setCapture.Call(hwnd)
						break
					}
				}
				return 0
			}
		case wmMouseMove:
			if hwnd == win.overlay && win.dragKey != "" {
				x, y := mouseCoord(lparam), mouseCoord(lparam>>16)
				win.moveTile(win.dragKey, x-win.dragDX, y-win.dragDY)
				return 0
			}
		case wmLeftUp:
			if hwnd == win.overlay && win.dragKey != "" {
				win.dragKey = ""
				releaseCapture.Call()
				win.commitTiles()
				return 0
			}
		case wmPaint:
			if hwnd != 0 && hwnd == win.hotkey.window {
				win.paintHotkeyWindow()
				return 0
			}
			if hwnd != 0 && hwnd == win.orderPlate.window {
				win.paintOrder()
				return 0
			}
			if hwnd == win.overlay {
				if !win.firstPaint {
					logLine("overlay: first WM_PAINT received")
				}
				win.paint()
				if !win.firstPaint {
					win.firstPaint = true
					logLine("overlay: first WM_PAINT finished")
				}
				return 0
			}
		case wmDestroy:
			if hwnd == win.main {
				logLine("ui: tray owner WM_DESTROY received; posting WM_QUIT")
				postQuit.Call(0)
				return 0
			}
		}
	}
	ret, _, _ := defWindowProc.Call(hwnd, uintptr(message), wparam, lparam)
	return ret
}
func (ui *windowsUI) popup() {
	menu, _, _ := createMenu.Call()
	if menu == 0 {
		logLine("tray: CreatePopupMenu failed")
		return
	}
	// The read-only header is visible even when the overlay is hidden.
	appendMenu.Call(menu, mfDisabled, 0, uintptr(unsafe.Pointer(wstr("SCOP Agent "+appVersion))))
	if version := ui.app.gameVersionLabel(); version != "" {
		appendMenu.Call(menu, mfDisabled, 0, uintptr(unsafe.Pointer(wstr(version))))
	}
	appendMenu.Call(menu, mfSeparator, 0, 0)
	if label := ui.app.telemetryLabel(); label != "" {
		appendMenu.Call(menu, mfDisabled, 0, uintptr(unsafe.Pointer(wstr(label))))
	}
	if ui.app.gameSupportsActionCatalog() {
		appendMenu.Call(menu, 0, menuPaste, uintptr(unsafe.Pointer(wstr(ui.app.tr("paste_pass")))))
	}
	connection := ui.app.tr("connection_offline")
	if ui.app.connectionActive() {
		connection = ui.app.tr("connection_online")
	}
	appendMenu.Call(menu, mfDisabled, 0, uintptr(unsafe.Pointer(wstr(connection))))
	label, key := ui.app.overlayMenuItem(ui.visible)
	if key != "" {
		label += "\t" + key // Windows puts it in the menu's shortcut column
	}
	appendMenu.Call(menu, 0, menuOpen, uintptr(unsafe.Pointer(wstr(label))))
	if sub, _, _ := createMenu.Call(); sub != 0 {
		appendMenu.Call(sub, 0, menuKeyChange, uintptr(unsafe.Pointer(wstr(ui.app.tr("key_change")))))
		if ui.app.savedOverlayHotkey() != "" {
			appendMenu.Call(sub, 0, menuKeyOff, uintptr(unsafe.Pointer(wstr(ui.app.tr("key_off")))))
		}
		appendMenu.Call(menu, mfPopup, sub, uintptr(unsafe.Pointer(wstr(ui.app.hotkeyMenuLabel()))))
	}
	checked := uintptr(0)
	if ui.hideOnMinimize {
		checked = mfChecked
	}
	appendMenu.Call(menu, checked, menuAutoHide, uintptr(unsafe.Pointer(wstr(ui.app.tr("hide_minimized")))))
	settings, _, _, _ := ui.app.renderSnapshot()
	if settings.Layout == "tiles" {
		checked = 0
		if ui.editTiles {
			checked = mfChecked
		}
		appendMenu.Call(menu, checked, menuEditTiles, uintptr(unsafe.Pointer(wstr(ui.app.tr("edit_tiles")))))
	}
	if latest := ui.app.updateVersion(); latest != "" {
		appendMenu.Call(menu, 0, menuUpdate, uintptr(unsafe.Pointer(wstr(fmt.Sprintf(ui.app.tr("update_menu"), latest)))))
	}
	p2pFlag := uintptr(0)
	if ui.app.getConfig().Settings.WebRTC {
		p2pFlag = mfChecked
	}
	shareFlag := uintptr(0)
	if ui.app.dataSharingEnabled() {
		shareFlag = mfChecked
	}
	appendMenu.Call(menu, shareFlag, menuShareData, uintptr(unsafe.Pointer(wstr(ui.app.tr("share_data")))))
	appendMenu.Call(menu, p2pFlag, menuWebRTC, uintptr(unsafe.Pointer(wstr(ui.app.tr("webrtc_toggle")))))
	appendMenu.Call(menu, 0, menuSite, uintptr(unsafe.Pointer(wstr(ui.app.tr("open_site")))))
	sub, _, _ := createMenu.Call()
	if sub != 0 {
		choice, _ := ui.app.languageState()
		for _, item := range []struct {
			id            uintptr
			choice, label string
		}{
			{menuLanguageAuto, "auto", ui.app.tr("automatic")},
			{menuLanguageEN, "en", "English"},
			{menuLanguageRU, "ru", "Русский"},
			{menuLanguageUK, "uk", "Українська"},
		} {
			flags := uintptr(0)
			if choice == item.choice {
				flags = mfChecked
			}
			appendMenu.Call(sub, flags, item.id, uintptr(unsafe.Pointer(wstr(item.label))))
		}
		appendMenu.Call(menu, mfPopup, sub, uintptr(unsafe.Pointer(wstr(ui.app.tr("language")))))
	}
	appendMenu.Call(menu, mfSeparator, 0, 0)
	appendMenu.Call(menu, 0, menuExit, uintptr(unsafe.Pointer(wstr(ui.app.tr("exit")))))
	var pos winPoint
	getCursorPos.Call(uintptr(unsafe.Pointer(&pos)))
	foreground.Call(ui.main)
	trackMenu.Call(menu, 0x0002, uintptr(pos.x), uintptr(pos.y), 0, ui.main, 0)
	destroyMenu.Call(menu) // releases owned submenus too
	logLine("tray: context menu closed")
}

// balloon shows a tray notification; icon is NIIF_INFO (1) or NIIF_WARNING (2).
func (ui *windowsUI) balloon(icon uint32, title, body string) error {
	var data notifyData
	data.size = uint32(unsafe.Sizeof(data))
	data.hwnd, data.uid, data.flags = ui.main, 1, 0x10 // NIF_INFO
	data.infoFlags = icon
	copy(data.title[:], syscall.StringToUTF16(title))
	copy(data.info[:], syscall.StringToUTF16(body))
	if ok, _, err := notifyIcon.Call(1, uintptr(unsafe.Pointer(&data))); ok == 0 {
		return err
	}
	return nil
}
func (ui *windowsUI) checkCapabilityNotification() {
	actions, fields, enums, pending := ui.app.capabilityAlertCounts()
	if !pending || !ui.trayAdded || (!ui.lastGameNoticeAttempt.IsZero() && time.Since(ui.lastGameNoticeAttempt) < time.Minute) {
		return
	}
	ui.lastGameNoticeAttempt = time.Now()
	if err := ui.balloon(2, ui.app.tr("capability_title"), fmt.Sprintf(ui.app.tr("capability_body"), actions, fields+enums)); err != nil {
		logLine("tray: new game capability notification failed: " + err.Error())
		return
	}
	ui.app.markCapabilityNotified()
	ui.lastGameNotice = time.Now()
	logLine("tray: new game capability notification displayed")
}
func (ui *windowsUI) checkGameOfflineNotification() {
	if !ui.trayAdded || !ui.app.gameOfflineNoticePending() {
		return
	}
	ui.app.markGameOfflineNotified() // one try: a missed notice is not worth repeating
	if err := ui.balloon(1, ui.app.tr("offline_title"), ui.app.tr("offline_body")); err != nil {
		logLine("tray: game offline notification failed: " + err.Error())
		return
	}
	ui.lastGameNotice = time.Now()
	logLine("tray: game offline notification shown")
}
func (ui *windowsUI) checkUpdateNotification() {
	latest := ui.app.updateVersion()
	if latest == "" || latest == ui.notifiedVersion || !ui.trayAdded || (!ui.lastGameNotice.IsZero() && time.Since(ui.lastGameNotice) < 15*time.Second) {
		return
	}
	if err := ui.balloon(1, ui.app.tr("update_title"), fmt.Sprintf(ui.app.tr("update_body"), latest)); err != nil {
		logLine("tray: update notification failed: " + err.Error())
		return
	}
	ui.notifiedVersion = latest
	logLine("tray: update notification shown for " + latest)
}
func (ui *windowsUI) notifyTray() {
	if ui.main == 0 || ui.icon == 0 {
		logLine("tray: cannot register: missing main window or bundled application icon")
		return
	}
	var data notifyData
	data.size = uint32(unsafe.Sizeof(data))
	data.hwnd = ui.main
	data.uid = 1
	data.flags = 1 | 2 | 4
	data.callback = wmTray
	data.icon = ui.icon
	ui.lastTrayHint = ui.app.connectionHint()
	copy(data.tip[:], syscall.StringToUTF16(ui.lastTrayHint))
	ok, _, callErr := notifyIcon.Call(0, uintptr(unsafe.Pointer(&data)))
	if ok == 0 {
		logLine(fmt.Sprintf("tray: Shell_NotifyIconW ADD failed: %v", callErr))
		ui.trayAdded = false
		return
	}
	ui.trayAdded = true
	logLine("tray added: notification icon registered")
}

// The tray icon itself remains a simple Online/Offline status. The native
// hover tooltip carries live counts without adding menu counters or dialogs.
func (ui *windowsUI) updateTrayHint() {
	if !ui.trayAdded {
		return
	}
	hint := ui.app.connectionHint()
	if hint == ui.lastTrayHint {
		return
	}
	var data notifyData
	data.size = uint32(unsafe.Sizeof(data))
	data.hwnd, data.uid, data.flags = ui.main, 1, 4 // NIF_TIP
	copy(data.tip[:], syscall.StringToUTF16(hint))
	if ok, _, _ := notifyIcon.Call(1, uintptr(unsafe.Pointer(&data))); ok != 0 {
		ui.lastTrayHint = hint
	}
}

func (ui *windowsUI) removeTray() {
	logLine("tray: unregistering icon")
	ui.trayAdded = false
	data := notifyData{hwnd: ui.main, uid: 1}
	data.size = uint32(unsafe.Sizeof(data))
	notifyIcon.Call(2, uintptr(unsafe.Pointer(&data)))
}
func (ui *windowsUI) toggleOverlay() {
	if ui.visible {
		ui.manualHidden = true
		ui.manualOpen = false
		ui.bypassAutoHide = false
	} else {
		ui.manualHidden = false
		ui.manualOpen = true
		ui.bypassAutoHide = true
	}
	ui.saveLocalState()
	ui.refresh()
}
func (ui *windowsUI) moveTile(key string, x, y int) {
	settings, _, _, _ := ui.app.renderSnapshot()
	if ui.tilePositions == nil {
		ui.tilePositions = make(map[string]TilePoint)
	}
	idx := -1
	for i, m := range enabledOverlayRows(settings) {
		if m.Key == key {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	ui.tilePositions[key] = snappedTilePointSized(x, y, int(ui.width), int(ui.height), int(ui.tileWidth))
	invalidateRect.Call(ui.overlay, 0, 0)
}
func (ui *windowsUI) commitTiles() {
	settings, _, _, _ := ui.app.renderSnapshot()
	if len(ui.tilePositions) == 0 || settings.Layout != "tiles" {
		return
	}
	positions := make(map[string]TilePoint, len(settings.TilePositions)+len(ui.tilePositions))
	for k, v := range settings.TilePositions {
		positions[k] = v
	}
	for k, v := range ui.tilePositions {
		positions[k] = v
	}
	revision := settings.Revision
	go func() {
		if err := ui.app.commitTilePositions(revision, positions); err != nil {
			logLine("overlay: could not save tile positions: " + err.Error())
			_ = ui.app.fetchSettings()
		}
		postMessage.Call(ui.main, wmTileSynced, 0, 0)
	}()
}
func (ui *windowsUI) configureTileInput(tiles bool) {
	ex, _, _ := getWindowLong.Call(ui.overlay, ^uintptr(19))
	desired := ex
	if tiles && ui.editTiles {
		desired &^= exTransparent
	} else {
		desired |= exTransparent
	}
	if desired != ex {
		setWindowLong.Call(ui.overlay, ^uintptr(19), desired)
		setWindowPos.Call(ui.overlay, 0, 0, 0, 0, 0, 0x1|0x2|0x4|0x20)
	}
}
func overlayStatusLabel(status GameStatus) string {
	switch status {
	case gameMainMenu:
		return "MAIN MENU"
	case gameInGame:
		return "IN GAME - NO METRICS"
	default:
		return "GAME OFFLINE"
	}
}

// Local defaults are always available, whether or not WordPress is reachable.
// Once fetched, the site's explicit selection and order take precedence.
func enabledOverlayRows(settings Settings) []MetricSpec {
	rows := make([]MetricSpec, 0, len(settings.Catalog))
	for _, item := range settings.Catalog {
		if settings.Overlay[item.Key] {
			rows = append(rows, item)
		}
	}
	return rows
}
func overlayDesiredHeight(rows []MetricSpec) int32 {
	if len(rows) == 0 {
		return 48
	}
	height := int32(overlayTop + overlayBottom + len(rows)*overlayRowHeight)
	lastGroup := ""
	for _, item := range rows {
		if item.Group != lastGroup && item.Group != "wallet" {
			height += overlayGroupHeight
		}
		lastGroup = item.Group
	}
	return height
}
func (ui *windowsUI) refresh() {
	ui.checkCapabilityNotification()
	ui.checkGameOfflineNotification()
	ui.checkUpdateNotification()
	ui.refreshOrder()
	if ui.overlay == 0 {
		return
	}
	settings, metrics, status, online := ui.app.renderSnapshot()
	rows := visibleOverlayRows(settings, metrics, online)
	if settings.Layout != "tiles" {
		ui.editTiles = false
		ui.tilePositions = nil
	}
	if ui.manualHidden || ui.autoHidden || (!online && status != gameMainMenu && !ui.manualOpen) || (len(rows) == 0 && status != gameMainMenu && !ui.manualOpen) {
		ui.hideOverlay("user, game visibility or no selected metrics")
		return
	}
	// Follow the output containing StarCitizen.exe, including secondary and
	// negative-origin monitors. Never use SPI_GETWORKAREA (taskbar margin).
	screenWidth, _, _ := getSystemMetrics.Call(0)
	screenHeight, _, _ := getSystemMetrics.Call(1)
	rect := winRect{0, 0, int32(screenWidth), int32(screenHeight)}
	if found, _, gameMonitor := gameWindowState(); found && gameMonitor.right > gameMonitor.left && gameMonitor.bottom > gameMonitor.top {
		rect = gameMonitor
	}
	areaWidth, areaHeight := int(rect.right-rect.left), int(rect.bottom-rect.top)
	if areaWidth <= 0 || areaHeight <= 0 {
		logLine("overlay: invalid game monitor dimensions")
		return
	}
	ui.bounds = rect
	measure := func(s string) int { return len([]rune(s)) * 11 }
	hdc, _, _ := getDC.Call(ui.overlay)
	var oldFont uintptr
	if hdc != 0 && ui.font != 0 {
		oldFont, _, _ = selectObject.Call(hdc, ui.font)
		measure = func(value string) int {
			utf16 := syscall.StringToUTF16(value)
			if len(utf16) < 2 {
				return 0
			}
			var sz winSize
			if ok, _, _ := getTextExtentPoint.Call(hdc, uintptr(unsafe.Pointer(&utf16[0])), uintptr(len(utf16)-1), uintptr(unsafe.Pointer(&sz))); ok != 0 {
				return int(sz.cx)
			}
			return len([]rune(value)) * 11
		}
	}
	cardWidth, labelEnd := overlayCardDimensionsMeasured(rows, metrics, areaWidth, measure, ui.app.metricText, ui.app.metricName)
	ui.tileWidth, ui.labelEnd = int32(cardWidth), int32(labelEnd)
	ui.rowCards = nil
	ui.width = int32(cardWidth)
	ui.height = overlayDesiredHeight(rows)
	switch settings.Layout {
	case "row":
		cards := rowCardSizesMeasured(rows, metrics, areaWidth, measure, ui.app.metricText, ui.app.metricName)
		w, h, placed := rowCardsLayout(cards, areaWidth)
		ui.rowCards = placed
		ui.width, ui.height = int32(max(48, w)), int32(h)
	case "tiles":
		ui.width, ui.height = int32(areaWidth), int32(areaHeight)
	}
	if hdc != 0 {
		if oldFont != 0 {
			selectObject.Call(hdc, oldFont)
		}
		releaseDC.Call(ui.overlay, hdc)
	}
	if ui.height > int32(areaHeight) && settings.Layout != "tiles" {
		ui.height = int32(max(48, areaHeight))
	}
	if ui.width > int32(areaWidth) {
		ui.width = int32(areaWidth)
	}
	x, y := overlayCoords(settings.Position, int(rect.left), int(rect.top), int(rect.right), int(rect.bottom), int(ui.width), int(ui.height))
	if settings.Layout == "tiles" {
		x = int(rect.left)
		y = int(rect.top)
	}
	ui.configureTileInput(settings.Layout == "tiles")
	layout := fmt.Sprintf("%s:%s:%d,%d:%dx%d", settings.Layout, settings.Position, x, y, ui.width, ui.height)
	if !ui.visible || layout != ui.lastLayout {
		ok, _, err := setWindowPos.Call(ui.overlay, ^uintptr(0), uintptr(x), uintptr(y), uintptr(ui.width), uintptr(ui.height), 0x10|0x40)
		if ok == 0 {
			logLine("overlay: SetWindowPos failed: " + err.Error())
			return
		}
	}
	ui.visible = true
	ui.lastLayout = layout
	ui.lastHidden = ""
	if online && len(rows) > 0 {
		ui.manualOpen = false
	}
	invalidateRect.Call(ui.overlay, 0, 0)
}
func (ui *windowsUI) hideOverlay(reason string) {
	if ui.visible || ui.lastHidden != reason {
		logLine("overlay: hidden: " + reason)
	}
	showWindow.Call(ui.overlay, swHide)
	ui.visible = false
	ui.lastHidden = reason
}

// Draw clipped single-line text to prevent long ship names or site-defined
// labels from overlapping the gauge or expanding the overlay's width.
func textInRect(hdc uintptr, bounds winRect, value string, flags uintptr) {
	utf16 := syscall.StringToUTF16(value)
	if len(utf16) > 1 {
		drawText.Call(hdc, uintptr(unsafe.Pointer(&utf16[0])), uintptr(len(utf16)-1), uintptr(unsafe.Pointer(&bounds)), flags|dtSingleLine|dtVCenter|dtNoPrefix|dtEndEllipsis)
	}
}
func fillOverlayRect(hdc uintptr, bounds winRect, color uintptr) {
	brush, _, _ := createBrush.Call(color)
	if brush != 0 {
		fillRect.Call(hdc, uintptr(unsafe.Pointer(&bounds)), brush)
		deleteObject.Call(brush)
	}
}

// Keep one top-down 32-bit surface for the lifetime of an overlay size.
// UpdateLayeredWindow permits independent alpha for the background and text,
// unlike SetLayeredWindowAttributes, which fades all pixels equally.
func (ui *windowsUI) surface(width, height int32) bool {
	if ui.bitmapDC != 0 && ui.bitmapWidth == width && ui.bitmapHeight == height {
		return true
	}
	ui.releaseSurface()
	if width <= 0 || height <= 0 {
		return false
	}
	screen, _, _ := getDC.Call(0)
	if screen == 0 {
		return false
	}
	defer releaseDC.Call(0, screen)
	mem, _, _ := createCompatibleDC.Call(screen)
	if mem == 0 {
		return false
	}
	info := winBitmapInfo{size: 40, width: uint32(width), height: uint32(-height), planes: 1, bitCount: 32}
	var bits unsafe.Pointer
	bitmap, _, _ := createDIBSection.Call(screen, uintptr(unsafe.Pointer(&info)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bitmap == 0 || bits == nil {
		deleteDC.Call(mem)
		return false
	}
	old, _, _ := selectObject.Call(mem, bitmap)
	if old == 0 {
		deleteObject.Call(bitmap)
		deleteDC.Call(mem)
		return false
	}
	ui.bitmapDC, ui.bitmap, ui.bitmapBits, ui.previousBitmap = mem, bitmap, bits, old
	ui.bitmapWidth, ui.bitmapHeight = width, height
	return true
}
func (ui *windowsUI) releaseSurface() {
	if ui.bitmapDC != 0 {
		if ui.previousBitmap != 0 {
			selectObject.Call(ui.bitmapDC, ui.previousBitmap)
		}
		if ui.bitmap != 0 {
			deleteObject.Call(ui.bitmap)
		}
		deleteDC.Call(ui.bitmapDC)
	}
	ui.bitmapDC, ui.bitmap, ui.previousBitmap = 0, 0, 0
	ui.bitmapBits = nil
	ui.bitmapWidth, ui.bitmapHeight = 0, 0
}
func (ui *windowsUI) presentSurface(settings Settings, pal overlayPalette) {
	if ui.bitmapBits == nil || ui.width <= 0 || ui.height <= 0 {
		return
	}
	gdiFlush.Call() // Finish batched GDI drawing before reading the DIB bits.
	pixels := unsafe.Slice((*byte)(ui.bitmapBits), int(ui.width)*int(ui.height)*4)
	if ui.sparseAlpha {
		rects := make([]pixelRect, 0, len(ui.tiles))
		for _, tile := range ui.tiles {
			r := tile.rect
			rects = append(rects, pixelRect{int(r.left), int(r.top), int(r.right), int(r.bottom)})
		}
		applyOverlayAlphaRects(pixels, int(ui.width), int(ui.height), rects, pal.background, settings.BackgroundOpacity)
	} else {
		applyOverlayAlpha(pixels, pal.background, settings.BackgroundOpacity, settings.Layout != "stacked")
	}
	screen, _, _ := getDC.Call(0)
	if screen == 0 {
		return
	}
	defer releaseDC.Call(0, screen)
	origin := winPoint{}
	size := winSize{ui.width, ui.height}
	blend := winBlendFunction{constantAlpha: 255, alphaFormat: 1} // AC_SRC_ALPHA
	ok, _, err := updateLayeredWindow.Call(ui.overlay, screen, 0, uintptr(unsafe.Pointer(&size)), ui.bitmapDC,
		uintptr(unsafe.Pointer(&origin)), 0, uintptr(unsafe.Pointer(&blend)), 2) // ULW_ALPHA
	if ok == 0 {
		logLine("overlay: UpdateLayeredWindow failed; reverting to GDI: " + err.Error())
		ui.layeredFallback = true
		ui.releaseSurface()
		setLayered.Call(ui.overlay, 0, uintptr((settings.BackgroundOpacity*255+50)/100), 0x2)
		invalidateRect.Call(ui.overlay, 0, 0)
	}
}
func (ui *windowsUI) paint() {
	var p paintStruct
	hdc, _, _ := beginPaint.Call(ui.overlay, uintptr(unsafe.Pointer(&p)))
	if hdc == 0 {
		return
	}
	defer endPaint.Call(ui.overlay, uintptr(unsafe.Pointer(&p)))
	settings, metrics, status, online := ui.app.renderSnapshot()
	if !online {
		metrics = nil
	} // Stale telemetry must not change auto color.
	pal := paletteFor(ui.themeState.resolve(settings.Theme, settings.AutoFallbackTheme, metrics))
	if ui.layeredFallback {
		setLayered.Call(ui.overlay, 0, uintptr((settings.BackgroundOpacity*255+50)/100), 0x2)
	} else if !ui.surface(ui.width, ui.height) {
		// Keep the original GDI path as an emergency display fallback.
		ui.layeredFallback = true
		setLayered.Call(ui.overlay, 0, uintptr((settings.BackgroundOpacity*255+50)/100), 0x2)
		logLine("overlay: DIB surface unavailable; using uniform transparency")
	} else {
		hdc = ui.bitmapDC
		defer func() { ui.presentSurface(settings, pal) }()
	}

	rows := visibleOverlayRows(settings, metrics, online)
	if !online {
		metrics = nil
	}
	// Free tiles cover the whole monitor but draw only a few small cards.
	// Start from a fully transparent surface and convert just the cards,
	// instead of keying and scanning every pixel of the monitor each frame.
	// Edit mode also draws a grid between cards, so it keeps the full pass.
	ui.sparseAlpha = settings.Layout == "tiles" && !ui.editTiles && hdc == ui.bitmapDC && ui.bitmapBits != nil
	if ui.sparseAlpha {
		gdiFlush.Call()
		clear(unsafe.Slice((*byte)(ui.bitmapBits), int(ui.width)*int(ui.height)*4))
	} else if settings.Layout == "tiles" || settings.Layout == "row" {
		fillOverlayRect(hdc, winRect{0, 0, ui.width, ui.height}, rgb(255, 0, 255))
	} else {
		fillOverlayRect(hdc, winRect{0, 0, ui.width, ui.height}, themeWin(pal.background))
	}
	selectObject.Call(hdc, ui.font)
	setBkMode.Call(hdc, 1)
	if settings.Layout == "row" || settings.Layout == "tiles" {
		ui.paintAlternative(hdc, settings, metrics, rows, pal)
		return
	}
	if len(rows) == 0 {
		setTextColor.Call(hdc, themeWin(pal.accent))
		statusKey := "game_offline"
		if status == gameMainMenu {
			statusKey = "main_menu"
		} else if status == gameInGame {
			statusKey = "no_metrics"
		}
		textWrite(hdc, 12, 14, ui.app.tr(statusKey))
		return
	}
	if !online {
		metrics = nil // Never show stale game values after the game stops streaming.
	}
	y := int32(overlayTop)
	lastGroup := ""
	contentBottom := ui.height - overlayBottom
	if overlayDesiredHeight(rows) > ui.height {
		contentBottom -= overlayRowHeight // Reserve the final line for +N more.
	}
	for i, item := range rows {
		newGroup := item.Group != lastGroup && item.Group != "wallet"
		needed := int32(overlayRowHeight)
		if newGroup {
			needed += overlayGroupHeight
		}
		// Leave room for an explicit count of rows that cannot fit on screen.
		if y+needed > contentBottom {
			setTextColor.Call(hdc, themeWin(pal.accent))
			textInRect(hdc, winRect{overlayMargin, ui.height - overlayRowHeight - overlayBottom, ui.width - overlayMargin, ui.height - overlayBottom}, fmt.Sprintf(ui.app.tr("more"), len(rows)-i), dtCenter)
			break
		}
		if newGroup {
			title := ui.app.tr(item.Group)
			if title == "" {
				title = item.Group
			}
			mid := ui.width / 2
			titleWidth := int32(len([]rune(title))*9 + 14)
			lineEnd := mid - titleWidth/2 - 6
			lineStart := mid + titleWidth/2 + 6
			lineY := y + overlayGroupHeight/2
			if lineEnd > overlayMargin {
				fillOverlayRect(hdc, winRect{overlayMargin, lineY, lineEnd, lineY + 1}, themeWin(pal.separator))
			}
			if lineStart < ui.width-overlayMargin {
				fillOverlayRect(hdc, winRect{lineStart, lineY, ui.width - overlayMargin, lineY + 1}, themeWin(pal.separator))
			}
			setTextColor.Call(hdc, themeWin(pal.heading))
			textInRect(hdc, winRect{mid - titleWidth/2, y + 2, mid + titleWidth/2, y + overlayGroupHeight}, title, dtCenter)
			y += overlayGroupHeight
		}
		lastGroup = item.Group
		short := ui.app.metricName(item)
		setTextColor.Call(hdc, themeWin(pal.accent))
		textInRect(hdc, winRect{overlayMargin, y, ui.labelEnd - 4, y + overlayRowHeight}, short+":", 0)
		shipClass, _ := metrics["ship_class"].(string)
		label, ratio, hasBar, over := displayMetricWithShip(item, metrics[item.Key], shipClass)
		label = ui.app.metricText(label)
		fx := ui.app.overlayEffectsSnapshot()
		now := time.Now()
		if item.Bar {
			track := winRect{ui.labelEnd, y + 3, ui.width - overlayMargin, y + 21}
			fillOverlayRect(hdc, track, themeWin(pal.track))
			if hasBar {
				fillWidth := int32(float64(track.right-track.left)*ratio + 0.5)
				if fillWidth > 0 {
					color := themeWin(pal.fill)
					if over {
						color = rgb(245, 97, 101)
					}
					if item.Key == "health" {
						if low, bright := lowHealthFlash(metrics[item.Key], now); low {
							color = rgb(119, 41, 49)
							if bright {
								color = rgb(255, 65, 76)
							}
						}
					}
					fillOverlayRect(hdc, winRect{track.left, track.top, track.left + fillWidth, track.bottom}, color)
				}
			}
			if item.Key == "health" && hasBar {
				if damageLabel, damageColor, from, to, active := healthAnimation(fx.healthDamage, now, pal.track); active {
					width := float64(track.right - track.left)
					left := track.left + int32(width*from+0.5)
					right := track.left + int32(width*to+0.5)
					if right > left {
						fillOverlayRect(hdc, winRect{left, track.top, right, track.bottom}, rgb(244, 72, 85))
					}
					label = compactEffectText(damageLabel)
					setTextColor.Call(hdc, rgb(damageColor[0], damageColor[1], damageColor[2]))
					textInRect(hdc, track, label, dtCenter)
					// Skip the ordinary centered HP label during the damage callout.
					y += overlayRowHeight
					continue
				}
			}
			// Percentage/value is centered INSIDE the thick horizontal gauge.
			// Contrast adapts to the amount of colored fill.
			if hasBar && ratio >= .65 {
				setTextColor.Call(hdc, themeWin(pal.background))
			} else {
				setTextColor.Call(hdc, rgb(236, 249, 248))
			}
			textInRect(hdc, track, label, dtCenter)
		} else {
			if item.Key == "uec_balance" && metrics[item.Key] != nil {
				if delta, tint, active := walletAnimation(fx.walletChange, now, pal.background); active {
					setTextColor.Call(hdc, rgb(tint[0], tint[1], tint[2]))
					textInRect(hdc, winRect{ui.labelEnd, y, ui.width - overlayMargin, y + overlayRowHeight}, compactEffectText(delta), 0)
					y += overlayRowHeight
					continue
				}
			}
			color := themeWin(pal.text)
			switch bodyTemperatureLevel(item, metrics[item.Key]) {
			case 1:
				color = rgb(105, 184, 255)
			case 2:
				color = rgb(255, 211, 109)
			case 3:
				color = rgb(245, 97, 107)
			}
			setTextColor.Call(hdc, color)
			textInRect(hdc, winRect{ui.labelEnd, y, ui.width - overlayMargin, y + overlayRowHeight}, label, 0)
		}
		y += overlayRowHeight
	}
}
func (ui *windowsUI) paintAlternative(hdc uintptr, settings Settings, metrics map[string]interface{}, rows []MetricSpec, pal overlayPalette) {
	ui.tiles = nil
	if settings.Layout == "tiles" && ui.editTiles {
		for x := int32(0); x < ui.width; x += ui.tileWidth + freeTileGap {
			for y := int32(0); y < ui.height; y += freeTileStepY {
				fillOverlayRect(hdc, winRect{x, y, x + 2, y + 2}, themeWin(pal.separator))
			}
		}
	}
	for i, item := range rows {
		x, y, w, h := int32(0), int32(0), ui.tileWidth, int32(freeTileHeight)
		labelEnd := ui.labelEnd
		if settings.Layout == "tiles" {
			xx, yy := freeTileCoordsSized(settings, item, i, int(ui.width), int(ui.height), int(ui.tileWidth))
			if override, ok := ui.tilePositions[item.Key]; ok {
				xx, yy = screenTileCoords(override, int(ui.width), int(ui.height), int(w), int(h))
				xx, yy = snapTileCoordsSized(xx, yy, int(ui.width), int(ui.height), int(w))
			}
			x, y = int32(xx), int32(yy)
		} else {
			if i >= len(ui.rowCards) {
				break
			}
			card := ui.rowCards[i]
			x, y, w, labelEnd = int32(card.x), int32(card.y), int32(card.width), int32(card.labelEnd)
			if y+h > ui.height {
				break
			}
		}
		block := winRect{x, y, x + w, y + h}
		ui.tiles = append(ui.tiles, winTile{item.Key, block})
		fillOverlayRect(hdc, block, themeWin(pal.background))
		if settings.TileBorders {
			border := themeWin(pal.separator)
			fillOverlayRect(hdc, winRect{x, y, x + w, y + 1}, border)
			fillOverlayRect(hdc, winRect{x, y + h - 1, x + w, y + h}, border)
			fillOverlayRect(hdc, winRect{x, y, x + 1, y + h}, border)
			fillOverlayRect(hdc, winRect{x + w - 1, y, x + w, y + h}, border)
		}
		// Stronger outlined cards signal that dragging is enabled.
		if settings.Layout == "tiles" && ui.editTiles {
			fillOverlayRect(hdc, winRect{x, y, x + w, y + 2}, themeWin(pal.accent))
		}
		short := ui.app.metricName(item)
		setTextColor.Call(hdc, themeWin(pal.accent))
		textInRect(hdc, winRect{x + 6, y + 2, x + labelEnd - 4, y + h - 2}, short+":", 0)
		shipClass, _ := metrics["ship_class"].(string)
		label, ratio, hasBar, over := displayMetricWithShip(item, metrics[item.Key], shipClass)
		label = ui.app.metricText(label)
		fx := ui.app.overlayEffectsSnapshot()
		now := time.Now()
		if item.Bar {
			track := winRect{x + labelEnd, y + 7, x + w - 6, y + h - 7}
			fillOverlayRect(hdc, track, themeWin(pal.track))
			if hasBar {
				color := themeWin(pal.fill)
				if over {
					color = rgb(245, 97, 101)
				}
				if item.Key == "health" {
					if low, bright := lowHealthFlash(metrics[item.Key], now); low {
						color = rgb(119, 41, 49)
						if bright {
							color = rgb(255, 65, 76)
						}
					}
				}
				width := int32(float64(track.right-track.left)*ratio + 0.5)
				if width > 0 {
					fillOverlayRect(hdc, winRect{track.left, track.top, track.left + width, track.bottom}, color)
				}
			}
			if item.Key == "health" && hasBar {
				if delta, tint, from, to, active := healthAnimation(fx.healthDamage, now, pal.track); active {
					width := float64(track.right - track.left)
					left, right := track.left+int32(width*from+0.5), track.left+int32(width*to+0.5)
					if right > left {
						fillOverlayRect(hdc, winRect{left, track.top, right, track.bottom}, rgb(244, 72, 85))
					}
					setTextColor.Call(hdc, rgb(tint[0], tint[1], tint[2]))
					textInRect(hdc, track, delta, dtCenter)
					continue
				}
			}
			if hasBar && ratio >= .65 {
				setTextColor.Call(hdc, themeWin(pal.background))
			} else {
				setTextColor.Call(hdc, themeWin(pal.text))
			}
			textInRect(hdc, track, label, dtCenter)
		} else {
			color := themeWin(pal.text)
			switch bodyTemperatureLevel(item, metrics[item.Key]) {
			case 1:
				color = rgb(105, 184, 255)
			case 2:
				color = rgb(255, 211, 109)
			case 3:
				color = rgb(245, 97, 107)
			}
			setTextColor.Call(hdc, color)
			if item.Key == "uec_balance" && metrics[item.Key] != nil {
				if delta, tint, active := walletAnimation(fx.walletChange, now, pal.background); active {
					textInRect(hdc, winRect{x + labelEnd, y, x + w - 6, y + h/2 + 2}, label, 0)
					setTextColor.Call(hdc, rgb(tint[0], tint[1], tint[2]))
					textInRect(hdc, winRect{x + labelEnd, y + h/2 - 2, x + w - 6, y + h}, compactEffectText(delta), 0)
					continue
				}
			}
			textInRect(hdc, winRect{x + labelEnd, y + 2, x + w - 6, y + h - 2}, label, 0)
		}
	}
	if settings.Layout == "row" && len(ui.tiles) < len(rows) {
		setTextColor.Call(hdc, themeWin(pal.accent))
		textInRect(hdc, winRect{ui.width - 90, 0, ui.width - 4, 34}, fmt.Sprintf("+%d more", len(rows)-len(ui.tiles)), dtCenter)
	}

}

func textWrite(hdc uintptr, x, y int32, s string) {
	u := syscall.StringToUTF16(s)
	if len(u) > 1 {
		textOut.Call(hdc, uintptr(x), uintptr(y), uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1))
	}
}
func runUI(a *Application) {
	runtime.LockOSThread()
	logLine("ui: Windows main UI thread started")
	win = &windowsUI{app: a}
	win.loadLocalState()
	module, _, _ := getModule.Call(0)
	name := wstr(windowClassName)
	callback := syscall.NewCallback(proc)
	cls := winClass{size: uint32(unsafe.Sizeof(winClass{})), wndProc: callback, instance: module, name: name}
	registered, _, classErr := registerClass.Call(uintptr(unsafe.Pointer(&cls)))
	if registered == 0 {
		logLine(fmt.Sprintf("ui: RegisterClassExW failed: %v", classErr))
		showError("SCOP Agent", "Could not register the desktop window. See client.log.")
		return
	}
	main, _, createErr := createWindow.Call(0, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(wstr("SCOP Agent"))), 0, 0, 0, 0, 0, 0, 0, module, 0)
	if main == 0 {
		logLine(fmt.Sprintf("ui: CreateWindowExW failed: %v", createErr))
		showError("SCOP Agent", "Could not create the system tray window. See client.log.")
		return
	}
	win.main = main
	logLine(fmt.Sprintf("ui: hidden owner window created hwnd=0x%x", main))
	// RT_GROUP_ICON id 1 is embedded into the EXE by embed_icon.py, using
	// the exact image from the Fleet Sync extension. Never substitute another icon.
	win.icon, _, _ = loadImage.Call(module, 1, 1, 0, 0, 0x40) // IMAGE_ICON, LR_DEFAULTSIZE, MAKEINTRESOURCE(1).
	if win.icon == 0 {
		logLine("tray: embedded SCOP Agent icon resource #1 could not be loaded")
		showError("SCOP Agent", "Could not load the application icon. See client.log.")
		destroyWindow.Call(main)
		return
	}
	logLine("tray: custom application icon loaded from executable resources")
	msgID, _, _ := registerWindowMessage.Call(uintptr(unsafe.Pointer(wstr("TaskbarCreated"))))
	win.taskbarCreated = uint32(msgID)
	logLine("tray: Windows Explorer taskbar recovery hook installed")
	win.notifyTray()
	if !win.trayAdded {
		logLine("tray: registration failed; exiting rather than hiding without our icon")
		showError("SCOP Agent", "Could not register SCOP Agent in the system tray. See client.log.")
		destroyIcon.Call(win.icon)
		destroyWindow.Call(main)
		return
	}
	fontHeight := int32(-16)
	win.font, _, _ = createFont.Call(uintptr(uint32(fontHeight)), 0, 0, 0, 500, 0, 0, 0, 0, 0, 0, 0, 0, uintptr(unsafe.Pointer(wstr("Segoe UI"))))
	if win.font == 0 {
		logLine("overlay: CreateFontW failed")
	} else {
		logLine("overlay: font created")
	}
	overlay, _, _ := createWindow.Call(exLayered|exTopmost|exTransparent|exToolwindow|exNoactivate,
		uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(wstr(""))), wsPopup, 16, 16, 258, 200, 0, 0, module, 0)
	win.overlay = overlay
	if overlay == 0 {
		logLine("overlay: CreateWindowExW failed; telemetry relay still available")
	} else {
		logLine(fmt.Sprintf("overlay: click-through desktop window created hwnd=0x%x", overlay))
		logLine("overlay: per-pixel transparency enabled")
	}
	win.createOrderPlate(module, name)
	win.applyHotkey(a.savedOverlayHotkey())
	a.mu.Lock()
	a.notify = func() {
		if win.refreshPending.CompareAndSwap(false, true) {
			if ok, _, err := postMessage.Call(main, wmRefresh, 0, 0); ok == 0 {
				win.refreshPending.Store(false)
				logLine("ui: telemetry refresh PostMessage failed: " + err.Error())
			}
		}
	}
	a.mu.Unlock()
	logLine("ui: telemetry-to-overlay callback registered")
	_, inactive, _ := gameWindowState()
	win.autoHidden = win.hideOnMinimize && inactive && !win.editTiles
	win.refresh()
	if tid, _, err := setTimer.Call(main, uiVisibilityTimer, 1000, 0); tid == 0 {
		logLine("game minimize watcher unavailable: " + err.Error())
	}
	if tid, _, err := setTimer.Call(main, uiAnimationTimer, 140, 0); tid == 0 {
		logLine("overlay: animation timer unavailable: " + err.Error())
	}
	if tid, _, err := setTimer.Call(main, uiHeartbeat, 15000, 0); tid == 0 {
		logLine("ui: health timer unavailable: " + err.Error())
	} else {
		win.timerRunning = true
		logLine("ui: health timer registered at 15 seconds")
	}
	logLine("ui ready: Windows message loop running")
	var msg winMsg
	for {
		code, _, messageErr := getMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(code) < 0 {
			logLine(fmt.Sprintf("ui exited: GetMessageW failed: %v", messageErr))
			break
		}
		if code == 0 {
			logLine("ui exited: Windows quit message received")
			break
		}
		translateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		dispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
	}
	killTimer.Call(main, uiVisibilityTimer)
	killTimer.Call(main, uiAnimationTimer)
	if win.timerRunning {
		killTimer.Call(main, uiHeartbeat)
	}
	if win.trayAdded {
		win.removeTray()
	}
	win.releaseSurface()
	win.releaseOrderPlate()
	if win.font != 0 {
		deleteObject.Call(win.font)
	}
	if win.icon != 0 {
		destroyIcon.Call(win.icon)
	}
	logLine("app exit: Windows UI loop ended")
}
func openBrowser(address string) {
	if err := exec.Command("rundll32", "url.dll,FileProtocolHandler", address).Start(); err != nil {
		logLine("browser: failed to open default browser: " + err.Error())
	} else {
		logLine("browser: passed SCOP Agent page address to Windows")
	}
}

// askYesNo shows a native Yes/No question on top of other windows.
func askYesNo(title, message string) (yes, shown bool) {
	const mbYesNo, mbIconQuestion, mbSetForeground, mbTopmost, idYes = 0x4, 0x20, 0x10000, 0x40000, 6
	result, _, _ := messageBox.Call(0, uintptr(unsafe.Pointer(wstr(message))), uintptr(unsafe.Pointer(wstr(title))), mbYesNo|mbIconQuestion|mbSetForeground|mbTopmost)
	if result == 0 {
		return false, false
	}
	return result == idYes, true
}

func showError(title, message string) {
	messageBox.Call(0, uintptr(unsafe.Pointer(wstr(message))), uintptr(unsafe.Pointer(wstr(title))), 0x30)
}

// Windows GUI executables have no console. Route Go runtime stderr into the
// existing client.log, alongside all application diagnostics.
var runtimeLogFile *os.File

func initRuntimeLogging() {
	dir, err := os.UserConfigDir()
	if err != nil {
		return
	}
	dir = filepath.Join(dir, "SCOPAgent")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return
	}
	file, err := os.OpenFile(filepath.Join(dir, "client.log"), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0600)
	if err != nil {
		return
	}
	runtimeLogFile = file
	os.Stderr = file
	setStdHandle.Call(^uintptr(11), file.Fd()) // STD_ERROR_HANDLE = -12.
	debug.SetTraceback("all")
	logLine("diagnostics: Windows runtime stderr redirected to client.log")
}
