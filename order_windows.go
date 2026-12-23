//go:build windows

package main

import (
	"fmt"
	"syscall"
	"time"
	"unsafe"
)

// In-game order plate: a separate click-through, top-most window centred
// near the top of the game monitor, on a semi-transparent dark plate with
// rounded corners. After 10 s it folds into the one-line Comm strip.
var (
	createRoundRectRgn     = gdi32.NewProc("CreateRoundRectRgn")
	setWindowRgn           = user32.NewProc("SetWindowRgn")
	createCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	bitBlt                 = gdi32.NewProc("BitBlt")
)

const (
	orderTickerTimer  = 27186
	orderTickerMs     = 33
	orderCommWidth    = 560
	orderCommHeight   = 40
	orderRadius       = 12
	orderHeaderHeight = 26
	orderMessageMax   = 68 // two lines of the message font
	srcCopy           = 0x00CC0020
	dtWordBreak       = 0x0010
	dtCalcRect        = 0x0400
	orderPad          = 22
	orderAccentBar    = 6
	orderPlateAlpha   = 225
)

type windowsOrderPlate struct {
	window                    uintptr
	titleFont, textFont, foot uintptr
	visible                   bool
	width, height             int32
	order                     gameOrder
	folded, ticking           bool
}

func (ui *windowsUI) createOrderPlate(module uintptr, className *uint16) {
	p := &ui.orderPlate
	p.window, _, _ = createWindow.Call(exLayered|exTopmost|exTransparent|exToolwindow|exNoactivate,
		uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(wstr(""))), wsPopup, 0, 0, 600, 140, 0, 0, module, 0)
	if p.window == 0 {
		logLine("orders: plate window could not be created")
		return
	}
	setLayered.Call(p.window, 0, orderPlateAlpha, 0x2) // LWA_ALPHA
	font := func(height int32, weight uintptr) uintptr {
		f, _, _ := createFont.Call(uintptr(uint32(height)), 0, 0, 0, weight, 0, 0, 0, 0, 0, 0, 0, 0, uintptr(unsafe.Pointer(wstr("Segoe UI"))))
		return f
	}
	p.titleFont, p.textFont, p.foot = font(-26, 700), font(-20, 500), font(-15, 500)
	logLine(fmt.Sprintf("orders: plate window created hwnd=0x%x", p.window))
}

func (ui *windowsUI) releaseOrderPlate() {
	p := &ui.orderPlate
	for _, f := range []uintptr{p.titleFont, p.textFont, p.foot} {
		if f != 0 {
			deleteObject.Call(f)
		}
	}
}

// measureText returns the height DrawText needs for value at width.
func measureText(hdc, font uintptr, value string, width int32, flags uintptr) int32 {
	utf16 := syscall.StringToUTF16(value)
	if len(utf16) < 2 {
		return 0
	}
	old, _, _ := selectObject.Call(hdc, font)
	r := winRect{0, 0, width, 0}
	drawText.Call(hdc, uintptr(unsafe.Pointer(&utf16[0])), uintptr(len(utf16)-1), uintptr(unsafe.Pointer(&r)), flags|dtCalcRect|dtNoPrefix)
	selectObject.Call(hdc, old)
	return r.bottom - r.top
}

// refreshOrder shows, moves or hides the plate. Orders show while the game
// window is on screen, whatever the metric overlay's own visibility; hints
// (telemetry_hint.go) also respect "Hide overlay".
func (ui *windowsUI) refreshOrder() {
	p := &ui.orderPlate
	if p.window == 0 {
		return
	}
	found, inactive, monitor := gameWindowState()
	order, age, ok := ui.app.currentPlate(time.Now(), found && !inactive && !ui.manualHidden)
	if !ok || !found || inactive || monitor.right <= monitor.left {
		if p.visible {
			showWindow.Call(p.window, swHide)
			p.visible = false
		}
		ui.setOrderTicker(false)
		return
	}
	areaWidth := monitor.right - monitor.left
	folded := orderFolded(age)
	var width, height int32
	if folded {
		width = min(int32(orderCommWidth), areaWidth-40)
		height = orderCommHeight
	} else {
		width = min(int32(720), max(int32(420), areaWidth/2))
		if width > areaWidth-40 {
			width = areaWidth - 40
		}
		inner := width - 2*orderPad - orderAccentBar
		_, _, message := orderPlateLines(order)
		hdc, _, _ := getDC.Call(p.window)
		messageHeight := int32(34)
		if hdc != 0 {
			messageHeight = max(int32(34), min(int32(orderMessageMax), measureText(hdc, p.titleFont, message, inner, dtWordBreak)))
			releaseDC.Call(p.window, hdc)
		}
		height = orderPad + orderHeaderHeight + 4 + messageHeight + orderPad - 6
	}
	x := monitor.left + (areaWidth-width)/2
	y := monitor.top + (monitor.bottom-monitor.top)*int32(plateTopPercent(order))/100
	changed := order != p.order || width != p.width || height != p.height || folded != p.folded
	p.order, p.width, p.height, p.folded = order, width, height, folded
	if changed || !p.visible {
		setWindowPos.Call(p.window, ^uintptr(0), uintptr(x), uintptr(y), uintptr(width), uintptr(height), 0x10|0x40) // NOACTIVATE|SHOWWINDOW
		if changed {
			radius := uintptr(2 * orderRadius)
			if folded {
				radius = uintptr(height / 2)
			}
			if rgn, _, _ := createRoundRectRgn.Call(0, 0, uintptr(width+1), uintptr(height+1), radius, radius); rgn != 0 {
				setWindowRgn.Call(p.window, rgn, 1) // the system owns the region now
			}
		}
		p.visible = true
		invalidateRect.Call(p.window, 0, 0)
	}
	ui.setOrderTicker(folded && ui.commTextOverflows())
}

// setOrderTicker repaints the Comm strip ~30 times a second while its text
// runs; otherwise the 1 s UI timer is enough.
func (ui *windowsUI) setOrderTicker(on bool) {
	p := &ui.orderPlate
	if on == p.ticking {
		return
	}
	p.ticking = on
	if on {
		setTimer.Call(p.window, orderTickerTimer, orderTickerMs, 0)
	} else {
		killTimer.Call(p.window, orderTickerTimer)
	}
}

// tickOrder: timer on the plate window while the Comm text runs.
func (ui *windowsUI) tickOrder() {
	if _, _, ok := currentOrderAge(time.Now()); !ok {
		ui.refreshOrder()
		return
	}
	invalidateRect.Call(ui.orderPlate.window, 0, 0)
}

func textWidth(hdc, font uintptr, value string) int32 {
	utf16 := syscall.StringToUTF16(value)
	if len(utf16) < 2 {
		return 0
	}
	old, _, _ := selectObject.Call(hdc, font)
	var sz winSize
	getTextExtentPoint.Call(hdc, uintptr(unsafe.Pointer(&utf16[0])), uintptr(len(utf16)-1), uintptr(unsafe.Pointer(&sz)))
	selectObject.Call(hdc, old)
	return sz.cx
}

// commLayout: where the Comm strip's running text box starts and ends.
func (ui *windowsUI) commLayout(hdc uintptr) (labelW, sourceW, boxLeft, boxRight, textW int32) {
	p := &ui.orderPlate
	labelW = textWidth(hdc, p.foot, orderCommLabel)
	sourceW = 0
	if src := orderSource(p.order); src != "" {
		sourceW = textWidth(hdc, p.textFont, src+":")
	}
	boxLeft = orderAccentBar + 16 + labelW + 12
	if sourceW > 0 {
		boxLeft += sourceW + 8
	}
	boxRight = p.width - p.height/2
	textW = textWidth(hdc, p.textFont, orderCommText(p.order))
	return
}

func (ui *windowsUI) commTextOverflows() bool {
	p := &ui.orderPlate
	hdc, _, _ := getDC.Call(p.window)
	if hdc == 0 {
		return false
	}
	defer releaseDC.Call(p.window, hdc)
	_, _, left, right, textW := ui.commLayout(hdc)
	return orderTickerRuns(int(textW), int(right-left))
}

func (ui *windowsUI) paintOrder() {
	p := &ui.orderPlate
	var ps paintStruct
	hdc, _, _ := beginPaint.Call(p.window, uintptr(unsafe.Pointer(&ps)))
	if hdc == 0 {
		return
	}
	defer endPaint.Call(p.window, uintptr(unsafe.Pointer(&ps)))
	// Draw off screen, then copy: the running Comm text must not flicker.
	mem, _, _ := createCompatibleDC.Call(hdc)
	bmp, _, _ := createCompatibleBitmap.Call(hdc, uintptr(p.width), uintptr(p.height))
	if mem == 0 || bmp == 0 {
		if bmp != 0 {
			deleteObject.Call(bmp)
		}
		if mem != 0 {
			deleteDC.Call(mem)
		}
		return
	}
	oldBmp, _, _ := selectObject.Call(mem, bmp)
	if p.folded {
		ui.drawComm(mem)
	} else {
		ui.drawPlate(mem)
	}
	bitBlt.Call(hdc, 0, 0, uintptr(p.width), uintptr(p.height), mem, 0, 0, srcCopy)
	selectObject.Call(mem, oldBmp)
	deleteObject.Call(bmp)
	deleteDC.Call(mem)
}

// drawComm: COMM · source: text, the text running slowly when too long.
func (ui *windowsUI) drawComm(hdc uintptr) {
	p := &ui.orderPlate
	o := p.order
	accent := orderAccent(o.Kind)
	_, age, _ := currentOrderAge(time.Now())
	labelW, sourceW, boxLeft, boxRight, textW := ui.commLayout(hdc)
	fillOverlayRect(hdc, winRect{0, 0, p.width, p.height}, rgb(20, 24, 29))
	setBkMode.Call(hdc, 1)
	old, _, _ := selectObject.Call(hdc, p.textFont)
	offset := int32(orderTickerOffset(int(textW), int(boxRight-boxLeft), age-orderPlateFor))
	setTextColor.Call(hdc, rgb(241, 244, 248))
	text := orderCommText(o)
	x := boxLeft - offset
	textInRect(hdc, winRect{x, 0, x + textW + 4, p.height}, text, 0)
	if offset > 0 {
		x += textW + orderTickerGap
		textInRect(hdc, winRect{x, 0, x + textW + 4, p.height}, text, 0)
	}
	// Cover the text that ran out of its box, then draw the fixed labels.
	fillOverlayRect(hdc, winRect{0, 0, boxLeft, p.height}, rgb(20, 24, 29))
	fillOverlayRect(hdc, winRect{boxRight, 0, p.width, p.height}, rgb(20, 24, 29))
	fillOverlayRect(hdc, winRect{0, 0, orderAccentBar + p.height/2 - 8, p.height}, themeWin(accent))
	left := int32(orderAccentBar + 16)
	selectObject.Call(hdc, p.foot)
	setTextColor.Call(hdc, rgb(150, 160, 172))
	textInRect(hdc, winRect{left, 0, left + labelW + 2, p.height}, orderCommLabel, 0)
	if sourceW > 0 {
		left += labelW + 12
		selectObject.Call(hdc, p.textFont)
		setTextColor.Call(hdc, themeWin(accent))
		textInRect(hdc, winRect{left, 0, left + sourceW + 2, p.height}, orderSource(o)+":", 0)
	}
	selectObject.Call(hdc, old)
}

func (ui *windowsUI) drawPlate(hdc uintptr) {
	p := &ui.orderPlate
	o := p.order
	accent := orderAccent(o.Kind)
	role, nick, message := orderPlateLines(o)
	fillOverlayRect(hdc, winRect{0, 0, p.width, p.height}, rgb(20, 24, 29))
	fillOverlayRect(hdc, winRect{0, 0, orderAccentBar, p.height}, themeWin(accent))
	setBkMode.Call(hdc, 1)
	left := int32(orderAccentBar + orderPad)
	right := p.width - orderPad
	y := int32(orderPad - 6)
	// Role and nick of the sender.
	old, _, _ := selectObject.Call(hdc, p.foot)
	x := left
	if role != "" {
		setTextColor.Call(hdc, rgb(150, 160, 172))
		w := textWidth(hdc, p.foot, role)
		textInRect(hdc, winRect{x, y, min(right, x+w+2), y + orderHeaderHeight}, role, 0)
		x += w + 10
	}
	if nick != "" && x < right {
		selectObject.Call(hdc, p.textFont)
		setTextColor.Call(hdc, themeWin(accent))
		textInRect(hdc, winRect{x, y, right, y + orderHeaderHeight}, nick, 0)
	}
	y += orderHeaderHeight + 4
	// The message, at most two lines.
	if message != "" {
		selectObject.Call(hdc, p.titleFont)
		setTextColor.Call(hdc, rgb(241, 244, 248))
		h := max(int32(34), min(int32(orderMessageMax), measureText(hdc, p.titleFont, message, right-left, dtWordBreak)))
		utf16 := syscall.StringToUTF16(message)
		r := winRect{left, y, right, y + h}
		drawText.Call(hdc, uintptr(unsafe.Pointer(&utf16[0])), uintptr(len(utf16)-1), uintptr(unsafe.Pointer(&r)), dtWordBreak|dtNoPrefix|dtEndEllipsis)
	}
	selectObject.Call(hdc, old)
}
