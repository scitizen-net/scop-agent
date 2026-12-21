//go:build windows

package main

import (
	"fmt"
	"syscall"
	"time"
	"unsafe"
)

// In-game order plate: a separate click-through, top-most window centred
// near the top of the game monitor, on a semi-transparent dark plate.
const (
	dtWordBreak     = 0x0010
	dtCalcRect      = 0x0400
	orderPad        = 22
	orderAccentBar  = 6
	orderPlateAlpha = 225
)

type windowsOrderPlate struct {
	window                    uintptr
	titleFont, textFont, foot uintptr
	shownID                   int64
	visible                   bool
	width, height             int32
	order                     gameOrder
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
// window is on screen, whatever the metric overlay's own visibility.
func (ui *windowsUI) refreshOrder() {
	p := &ui.orderPlate
	if p.window == 0 {
		return
	}
	order, ok := currentOrder(time.Now())
	found, inactive, monitor := gameWindowState()
	if !ok || !found || inactive || monitor.right <= monitor.left {
		if p.visible {
			showWindow.Call(p.window, swHide)
			p.visible = false
		}
		return
	}
	areaWidth := monitor.right - monitor.left
	width := min(int32(720), max(int32(420), areaWidth/2))
	if width > areaWidth-40 {
		width = areaWidth - 40
	}
	inner := width - 2*orderPad - orderAccentBar
	hdc, _, _ := getDC.Call(p.window)
	textHeight, titleHeight, footHeight := int32(0), int32(34), int32(20)
	if hdc != 0 {
		if order.Text != "" {
			textHeight = min(int32(84), measureText(hdc, p.textFont, order.Text, inner, dtWordBreak))
		}
		releaseDC.Call(p.window, hdc)
	}
	height := orderPad + titleHeight + 6 + textHeight + 10 + footHeight + orderPad - 8
	x := monitor.left + (areaWidth-width)/2
	y := monitor.top + (monitor.bottom-monitor.top)*18/100
	changed := order.ID != p.shownID || width != p.width || height != p.height
	p.order, p.width, p.height, p.shownID = order, width, height, order.ID
	if changed || !p.visible {
		setWindowPos.Call(p.window, ^uintptr(0), uintptr(x), uintptr(y), uintptr(width), uintptr(height), 0x10|0x40) // NOACTIVATE|SHOWWINDOW
		p.visible = true
		invalidateRect.Call(p.window, 0, 1)
	}
}

func (ui *windowsUI) paintOrder() {
	p := &ui.orderPlate
	var ps paintStruct
	hdc, _, _ := beginPaint.Call(p.window, uintptr(unsafe.Pointer(&ps)))
	if hdc == 0 {
		return
	}
	defer endPaint.Call(p.window, uintptr(unsafe.Pointer(&ps)))
	o := p.order
	accent := orderAccent(o.Kind)
	fillOverlayRect(hdc, winRect{0, 0, p.width, p.height}, rgb(20, 24, 29))
	fillOverlayRect(hdc, winRect{0, 0, orderAccentBar, p.height}, themeWin(accent))
	fillOverlayRect(hdc, winRect{orderAccentBar, 0, p.width, 1}, rgb(60, 66, 74))
	setBkMode.Call(hdc, 1)
	left := int32(orderAccentBar + orderPad)
	right := p.width - orderPad
	y := int32(orderPad - 6)
	old, _, _ := selectObject.Call(hdc, p.titleFont)
	setTextColor.Call(hdc, themeWin(accent))
	textInRect(hdc, winRect{left, y, right, y + 34}, o.Title, 0)
	y += 34 + 6
	if o.Text != "" {
		selectObject.Call(hdc, p.textFont)
		setTextColor.Call(hdc, rgb(241, 244, 248))
		h := min(int32(84), measureText(hdc, p.textFont, o.Text, right-left, dtWordBreak))
		utf16 := syscall.StringToUTF16(o.Text)
		r := winRect{left, y, right, y + h}
		drawText.Call(hdc, uintptr(unsafe.Pointer(&utf16[0])), uintptr(len(utf16)-1), uintptr(unsafe.Pointer(&r)), dtWordBreak|dtNoPrefix|dtEndEllipsis)
		y += h
	}
	y += 10
	if foot := orderFooter(o); foot != "" {
		selectObject.Call(hdc, p.foot)
		setTextColor.Call(hdc, rgb(150, 160, 172))
		textInRect(hdc, winRect{left, y, right, y + 20}, foot, 0)
	}
	selectObject.Call(hdc, old)
}
