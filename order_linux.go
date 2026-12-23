//go:build linux

package main

import (
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"
)

// In-game order plate on X11: a second override-redirect, click-through
// window centred near the top of the game monitor, with rounded corners
// (bounding shape). After 10 s it folds into the one-line Comm strip.
type xOrderPlate struct {
	window, gc    uint32
	ready, failed bool
	visible       bool
	layout        string
	id            int64
	raisedAt      time.Time
	folded        bool
	ticking       bool // the Comm text runs: repaint every frame
}

const (
	xOrderPad     = 16
	xOrderBar     = 5
	xOrderLine    = 16
	xOrderOpacity = 88
	xOrderRadius  = 10
	xCommWidth    = 560
	xCommHeight   = 30
)

// roundedRects: the window shape as rows of rectangles, corners of radius r.
func roundedRects(w, h, r int) [][4]int {
	r = min(r, w/2, h/2)
	var out [][4]int
	for i := 0; i < r; i++ {
		dy := float64(r-i) - 0.5
		inset := r - int(math.Round(math.Sqrt(float64(r*r)-dy*dy)))
		out = append(out, [4]int{inset, i, w - 2*inset, 1}, [4]int{inset, h - 1 - i, w - 2*inset, 1})
	}
	if h-2*r > 0 {
		out = append(out, [4]int{0, r, w, h - 2*r})
	}
	return out
}

func (ui *xOverlay) shapeOrder(w, h, r int) error {
	req := make([]byte, 12)
	req[0], req[1], req[2] = 0, 0, 0 // ShapeSet, ShapeBounding, Unsorted
	xput32(req, 4, ui.order.window)
	for _, rc := range roundedRects(w, h, r) {
		b := make([]byte, 8)
		xput16(b, 0, uint16(int16(rc[0])))
		xput16(b, 2, uint16(int16(rc[1])))
		xput16(b, 4, uint16(rc[2]))
		xput16(b, 6, uint16(rc[3]))
		req = append(req, b...)
	}
	return ui.req(ui.shapeOpcode, 1, req)
}

// currentPlate is the order or hint to draw now, if the game is on screen.
func (ui *xOverlay) currentPlate() (gameOrder, time.Duration, bool) {
	if ui.focusKnown && !ui.gameFocused {
		return gameOrder{}, 0, false
	}
	order, age, ok := ui.app.currentPlate(time.Now(), ui.hidden == nil || !ui.hidden.Load())
	if ok && !isHint(order) && ui.app.gameStatus() == gameOffline {
		return gameOrder{}, 0, false
	}
	return order, age, ok
}

// orderNeedsFrame: the plate must appear, go, fold, or its Comm text runs.
func (ui *xOverlay) orderNeedsFrame() bool {
	_, age, ok := ui.currentPlate()
	o := &ui.order
	return ok != o.visible || (ok && (orderFolded(age) != o.folded || o.ticking))
}

func (ui *xOverlay) setupOrderWindow() error {
	o := &ui.order
	o.window, o.gc = ui.nextID(), ui.nextID()
	create := make([]byte, 32)
	xput32(create, 0, o.window)
	xput32(create, 4, ui.screen.root)
	xput16(create, 12, 600)
	xput16(create, 14, 100)
	xput16(create, 18, 1)               // InputOutput
	xput32(create, 24, 1<<1|1<<9|1<<11) // bgPixel, overrideRedirect, eventMask
	xput32(create, 28, ui.screen.color(20, 24, 29))
	create = append(create, u32(1)...)
	create = append(create, u32(1<<15)...) // Exposure
	if err := ui.req(1, 0, create); err != nil {
		return err
	}
	gc := make([]byte, 12)
	xput32(gc, 0, o.gc)
	xput32(gc, 4, o.window)
	xput32(gc, 8, 1<<2|1<<14) // foreground and font
	gc = append(gc, u32(ui.screen.color(241, 244, 248))...)
	gc = append(gc, u32(ui.font)...)
	if err := ui.req(55, 0, gc); err != nil {
		return err
	}
	if ui.opacityAtom != 0 {
		prop := make([]byte, 24)
		xput32(prop, 0, o.window)
		xput32(prop, 4, ui.opacityAtom)
		xput32(prop, 8, 6) // CARDINAL
		prop[12] = 32
		xput32(prop, 16, 1)
		xput32(prop, 20, xWindowOpacity(xOrderOpacity))
		if err := ui.req(18, 0, prop); err != nil {
			return err
		}
	}
	// Empty input shape: the plate never takes a click from the game.
	shape := make([]byte, 12)
	shape[1] = 2 // ShapeInput
	xput32(shape, 4, o.window)
	if err := ui.req(ui.shapeOpcode, 1, shape); err != nil {
		return err
	}
	o.ready = true
	return nil
}

// wrapOrderText breaks text into at most maxLines lines of maxChars.
func wrapOrderText(text string, maxChars, maxLines int) []string {
	var lines []string
	line := ""
	for _, word := range strings.Fields(text) {
		for utf8.RuneCountInString(word) > maxChars {
			r := []rune(word)
			if line != "" {
				lines = append(lines, line)
				line = ""
			}
			lines = append(lines, string(r[:maxChars]))
			word = string(r[maxChars:])
		}
		switch {
		case line == "":
			line = word
		case utf8.RuneCountInString(line)+1+utf8.RuneCountInString(word) <= maxChars:
			line += " " + word
		default:
			lines = append(lines, line)
			line = word
		}
	}
	if line != "" {
		lines = append(lines, line)
	}
	if len(lines) > maxLines {
		lines = lines[:maxLines]
		last := []rune(lines[maxLines-1])
		if len(last) >= maxChars {
			last = last[:maxChars-1]
		}
		lines[maxLines-1] = string(last) + "…"
	}
	return lines
}

func (ui *xOverlay) hideOrder() error {
	if !ui.order.visible {
		return nil
	}
	ui.order.visible = false
	return ui.req(10, 0, u32(ui.order.window)) // UnmapWindow
}

func (ui *xOverlay) showOrder() error {
	o := &ui.order
	order, age, ok := ui.currentPlate()
	if !ok {
		return ui.hideOrder()
	}
	if o.failed {
		return nil
	}
	if !o.ready {
		if err := ui.setupOrderWindow(); err != nil {
			o.failed = true
			logLine("Linux orders: plate window unavailable: " + err.Error())
			return nil
		}
	}
	area := ui.monitorRect
	if !area.valid() {
		area = desktopRect{0, 0, ui.screen.width, ui.screen.height}
	}
	folded := orderFolded(age)
	var width, height, chars int
	var lines []string
	if folded {
		width = min(xCommWidth, area.w-40)
		height = xCommHeight
		chars = max(10, (width-2*xOrderPad)/max(1, ui.fontWidth))
	} else {
		width = min(720, max(420, area.w/2), area.w-40)
		chars = max(10, (width-2*xOrderPad-xOrderBar)/max(1, ui.fontWidth))
		_, _, message := orderPlateLines(order)
		lines = wrapOrderText(message, chars, 2)
		height = xOrderPad + xOrderLine + 6 + max(1, len(lines))*xOrderLine + xOrderPad - 2
	}
	x := area.x + (area.w-width)/2
	y := area.y + area.h*plateTopPercent(order)/100
	layout := fmt.Sprintf("%d %v %d,%d %dx%d", order.ID, folded, x, y, width, height)
	if layout != o.layout {
		req := make([]byte, 12)
		xput32(req, 0, o.window)
		xput16(req, 4, (1<<0)|(1<<1)|(1<<2)|(1<<3))
		xput32(req, 8, uint32(x))
		req = append(req, u32(uint32(y))...)
		req = append(req, u32(uint32(width))...)
		req = append(req, u32(uint32(height))...)
		if err := ui.req(12, 0, req); err != nil {
			return err
		}
		radius := xOrderRadius
		if folded {
			radius = height / 2
		}
		if err := ui.shapeOrder(width, height, radius); err != nil {
			return err
		}
		o.layout = layout
	}
	if !o.visible {
		if err := ui.req(8, 0, u32(o.window)); err != nil { // MapWindow
			return err
		}
		o.visible = true
	}
	if time.Since(o.raisedAt) >= 2*time.Second {
		raise := make([]byte, 12)
		xput32(raise, 0, o.window)
		xput16(raise, 4, 1<<6)
		if err := ui.req(12, 0, raise); err != nil {
			return err
		}
		o.raisedAt = time.Now()
	}
	accent := orderAccent(order.Kind)
	p := &xPainter{ui: ui, color: ^uint32(0), win: o.window, gc: o.gc}
	o.folded, o.ticking = folded, false
	if folded {
		o.ticking = ui.paintComm(p, order, age-orderPlateFor, width, height)
		return xWrite(ui.conn, p.data.Bytes())
	}
	p.fill(0, 0, width, height, 20, 24, 29)
	p.fill(0, 0, xOrderBar, height, accent[0], accent[1], accent[2])
	left := xOrderBar + xOrderPad
	baseline := xOrderPad + xOrderLine - 4
	role, nick, _ := orderPlateLines(order)
	hx := left
	if role != "" {
		p.text(hx, baseline, role, chars, 150, 160, 172)
		hx += (utf8.RuneCountInString(role) + 2) * max(1, ui.fontWidth)
	}
	if nick != "" {
		p.text(hx, baseline, nick, max(0, chars-(hx-left)/max(1, ui.fontWidth)), accent[0], accent[1], accent[2])
	}
	baseline += xOrderLine + 6
	for _, line := range lines {
		p.text(left, baseline, line, chars, 241, 244, 248)
		baseline += xOrderLine
	}
	return xWrite(ui.conn, p.data.Bytes())
}

// paintComm: COMM · source: text, the text running slowly when too long.
func (ui *xOverlay) paintComm(p *xPainter, order gameOrder, folded time.Duration, width, height int) bool {
	accent := orderAccent(order.Kind)
	fw := max(1, ui.fontWidth)
	capW := height/2 + 4
	left := capW + 8
	source := orderSource(order)
	boxLeft := left + (len(orderCommLabel)+1)*fw
	if source != "" {
		boxLeft += (utf8.RuneCountInString(source) + 3) * fw
	}
	boxRight := width - height/2
	text := orderCommText(order)
	textW := utf8.RuneCountInString(text) * fw
	offset := orderTickerOffset(textW, boxRight-boxLeft, folded)
	baseline := height/2 + xOrderLine/2 - 4
	runes := utf8.RuneCountInString(text) + 1
	p.fill(0, 0, width, height, 20, 24, 29)
	p.text(boxLeft-offset, baseline, text, runes, 241, 244, 248)
	if offset > 0 {
		p.text(boxLeft-offset+textW+orderTickerGap, baseline, text, runes, 241, 244, 248)
	}
	// Cover the text that ran out of its box, then draw the fixed labels.
	p.fill(0, 0, boxLeft, height, 20, 24, 29)
	p.fill(boxRight, 0, width-boxRight, height, 20, 24, 29)
	p.fill(0, 0, capW, height, accent[0], accent[1], accent[2])
	p.text(left, baseline, orderCommLabel, len(orderCommLabel), 150, 160, 172)
	if source != "" {
		p.text(left+(len(orderCommLabel)+1)*fw, baseline, source+":", utf8.RuneCountInString(source)+1, accent[0], accent[1], accent[2])
	}
	return orderTickerRuns(textW, boxRight-boxLeft)
}
