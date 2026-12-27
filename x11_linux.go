//go:build linux

package main

// Minimal native X11 client for the optional Linux desktop overlay. Implements
// only core window/drawing operations and the optional X Shape input extension.
// No Xlib, GTK, Electron, cgo or external binaries are required for drawing.
// A Wayland session works through XWayland when DISPLAY is available; compositors
// without XWayland do not permit this standard X11 overlay and remain headless.

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	linuxOverlayWidth = 260
	linuxMargin       = 10
	linuxTrackLeft    = 83
	linuxTop          = 8
	linuxBottom       = 9
	linuxRowHeight    = 25
	linuxGroupHeight  = 27
)

type xScreen struct {
	root             uint32
	width, height    int
	red, green, blue uint32
}

type xOverlay struct {
	app                                 *Application
	conn                                net.Conn
	screen                              xScreen
	resourceBase, resourceMask, counter uint32
	window, gc, font                    uint32
	width, height, x, y                 int
	visible                             bool
	shapeInput                          bool
	shapeOpcode                         byte
	hidden                              *atomic.Bool
	editing                             *atomic.Bool
	tileOverrides                       map[string]TilePoint
	dragKey                             string
	dragDX, dragDY                      int
	lastLayout                          string
	lastStatus                          GameStatus
	tileWidth, labelEnd, rowColumns     int
	rowCards                            []rowCard
	probe                               *xGameProbe
	monitorRect                         desktopRect
	probeAt                             time.Time
	gameFocused, focusKnown             bool
	unicodeFont                         bool
	fontWidth                           int
	opacityAtom                         uint32
	lastOpacity                         int
	themeState                          overlayThemeState
	order                               xOrderPlate
	hotkey                              xHotkeyUI
}

func x16(b []byte, n int) uint16       { return binary.LittleEndian.Uint16(b[n : n+2]) }
func x32(b []byte, n int) uint32       { return binary.LittleEndian.Uint32(b[n : n+4]) }
func xput16(b []byte, n int, v uint16) { binary.LittleEndian.PutUint16(b[n:n+2], v) }
func xput32(b []byte, n int, v uint32) { binary.LittleEndian.PutUint32(b[n:n+4], v) }
func xpad(n int) int                   { return (n + 3) &^ 3 }

// Authentication uses the user's own Xauthority cookie; no session credentials
// are persisted or forwarded to SCCNC. DISPLAY never gets executed as a command.
func xCookie(displayNumber string) (string, []byte) {
	file := os.Getenv("XAUTHORITY")
	if file == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", nil
		}
		file = filepath.Join(home, ".Xauthority")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return "", nil
	}
	hostname, _ := os.Hostname()
	best := -1
	var cookie []byte
	at := 0
	for at+2 <= len(data) {
		family := binary.BigEndian.Uint16(data[at:])
		at += 2
		fields := make([][]byte, 4)
		valid := true
		for i := range fields {
			if at+2 > len(data) {
				valid = false
				break
			}
			count := int(binary.BigEndian.Uint16(data[at:]))
			at += 2
			if at+count > len(data) {
				valid = false
				break
			}
			fields[i] = data[at : at+count]
			at += count
		}
		if !valid {
			break
		}
		if string(fields[2]) != "MIT-MAGIC-COOKIE-1" || string(fields[1]) != displayNumber || len(fields[3]) != 16 {
			continue
		}
		// FamilyLocal(256) from the same machine is preferred over wildcard(65535).
		score := -1
		switch family {
		case 256:
			if string(fields[0]) == hostname || len(fields[0]) == 0 {
				score = 3
			}
		case 0: // FamilyInternet, but only the local X socket/loopback is dialed.
			if len(fields[0]) == 4 && bytes.Equal(fields[0], []byte{127, 0, 0, 1}) {
				score = 2
			}
		case 65535:
			score = 1
		}
		if score > best {
			best, cookie = score, append([]byte(nil), fields[3]...)
		}
	}
	if best < 0 {
		return "", nil
	}
	return "MIT-MAGIC-COOKIE-1", cookie
}

func dialXDisplay(display string) (net.Conn, string, error) {
	if display == "" {
		return nil, "", errors.New("DISPLAY is unset (headless session or Wayland without XWayland)")
	}
	colon := strings.LastIndex(display, ":")
	if colon < 0 {
		return nil, "", fmt.Errorf("invalid DISPLAY %q", display)
	}
	displayHost, screenInfo := display[:colon], display[colon+1:]
	num := strings.SplitN(screenInfo, ".", 2)[0]
	port, err := strconv.Atoi(num)
	if err != nil || port < 0 || port > 65535 {
		return nil, "", fmt.Errorf("invalid DISPLAY number %q", num)
	}
	switch displayHost {
	case "", "unix", "localhost", "127.0.0.1":
		conn, err := net.DialTimeout("unix", fmt.Sprintf("/tmp/.X11-unix/X%d", port), 2*time.Second)
		if err == nil {
			return conn, num, nil
		}
		// Local TCP is supported for installations with no Unix socket.
		if displayHost == "localhost" || displayHost == "127.0.0.1" {
			conn, tcpErr := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(6000+port)), 2*time.Second)
			if tcpErr == nil {
				return conn, num, nil
			}
		}
		return nil, "", err
	default:
		// Do not send an unencrypted Xauthority cookie to an arbitrary host.
		return nil, "", errors.New("remote DISPLAY is not supported for credential safety")
	}
}

func xSetup(c net.Conn, displayNumber string) (xScreen, uint32, uint32, error) {
	name, auth := xCookie(displayNumber)
	payload := make([]byte, 12+xpad(len(name))+xpad(len(auth)))
	payload[0] = 'l'
	xput16(payload, 2, 11)
	xput16(payload, 6, uint16(len(name)))
	xput16(payload, 8, uint16(len(auth)))
	copy(payload[12:], name)
	copy(payload[12+xpad(len(name)):], auth)
	if err := xWrite(c, payload); err != nil {
		return xScreen{}, 0, 0, err
	}
	header := make([]byte, 8)
	if _, err := io.ReadFull(c, header); err != nil {
		return xScreen{}, 0, 0, err
	}
	size := int(x16(header, 6)) * 4
	if size > 4*1024*1024 {
		return xScreen{}, 0, 0, errors.New("X11 setup response too large")
	}
	b := make([]byte, size)
	if _, err := io.ReadFull(c, b); err != nil {
		return xScreen{}, 0, 0, err
	}
	if header[0] != 1 {
		reason := string(b)
		if n := int(header[1]); n <= len(b) {
			reason = string(b[:n])
		}
		return xScreen{}, 0, 0, fmt.Errorf("X11 authorization rejected: %s", reason)
	}
	if len(b) < 32 {
		return xScreen{}, 0, 0, errors.New("truncated X11 setup")
	}
	start := 32 + xpad(int(x16(b, 16))) + int(b[21])*8
	if start+40 > len(b) {
		return xScreen{}, 0, 0, errors.New("missing X11 root screen")
	}
	root := b[start:]
	screen := xScreen{root: x32(root, 0), width: int(x16(root, 20)), height: int(x16(root, 22))}
	visualID := x32(root, 32)
	at := 40
	for d := 0; d < int(root[39]); d++ {
		if at+8 > len(root) {
			return xScreen{}, 0, 0, errors.New("truncated X11 depth list")
		}
		count := int(x16(root, at+2))
		at += 8
		for v := 0; v < count; v++ {
			if at+24 > len(root) {
				return xScreen{}, 0, 0, errors.New("truncated X11 visual list")
			}
			if x32(root, at) == visualID {
				screen.red, screen.green, screen.blue = x32(root, at+8), x32(root, at+12), x32(root, at+16)
			}
			at += 24
		}
	}
	if screen.red == 0 || screen.green == 0 || screen.blue == 0 {
		return xScreen{}, 0, 0, errors.New("X11 root visual is not RGB TrueColor")
	}
	return screen, x32(b, 4), x32(b, 8), nil
}

func xWrite(c net.Conn, b []byte) error {
	for len(b) != 0 {
		n, err := c.Write(b)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		b = b[n:]
	}
	return nil
}
func xReq(op, second byte, data []byte) []byte {
	total := 4 + xpad(len(data))
	req := make([]byte, total)
	req[0], req[1] = op, second
	xput16(req, 2, uint16(total/4))
	copy(req[4:], data)
	return req
}
func (ui *xOverlay) req(op, second byte, body []byte) error {
	return xWrite(ui.conn, xReq(op, second, body))
}
func (ui *xOverlay) reply(op, second byte, body []byte) ([]byte, error) {
	if err := ui.req(op, second, body); err != nil {
		return nil, err
	}
	for {
		res := make([]byte, 32)
		if _, err := io.ReadFull(ui.conn, res); err != nil {
			return nil, err
		}
		if res[0] == 0 {
			return nil, fmt.Errorf("X11 protocol error %d on request %d", res[1], op)
		}
		if res[0] != 1 {
			continue
		} // Unsolicited event; no mapped window at startup.
		extra := int(x32(res, 4)) * 4
		if extra > 1<<20 {
			return nil, errors.New("X11 reply too large")
		}
		if extra != 0 {
			tail := make([]byte, extra)
			if _, err := io.ReadFull(ui.conn, tail); err != nil {
				return nil, err
			}
			res = append(res, tail...)
		}
		return res, nil
	}
}
func (ui *xOverlay) atom(name string) (uint32, error) {
	req := make([]byte, 4+len(name))
	xput16(req, 0, uint16(len(name)))
	copy(req[4:], name)
	res, err := ui.reply(16, 0, req)
	if err != nil {
		return 0, err
	}
	return x32(res, 8), nil
}
func (ui *xOverlay) nextID() uint32 {
	// X11 resource ID masks need not consist of contiguous low bits.
	ui.counter++
	input, mask, bits := ui.counter, ui.resourceMask, uint32(0)
	for input != 0 && mask != 0 {
		bit := mask & -mask
		if input&1 != 0 {
			bits |= bit
		}
		mask &^= bit
		input >>= 1
	}
	return ui.resourceBase | bits
}
func (ui *xOverlay) hasFont(name string) bool {
	data := make([]byte, 4+len(name))
	xput16(data, 0, 1) // max-names
	xput16(data, 2, uint16(len(name)))
	copy(data[4:], name)
	reply, err := ui.reply(49, 0, data) // ListFonts, query before the event loop
	return err == nil && len(reply) >= 32 && x16(reply, 8) > 0
}

func (ui *xOverlay) setupWindow() error {
	ui.font, ui.gc, ui.window = ui.nextID(), ui.nextID(), ui.nextID()
	// Core font "fixed" is required by X11 servers; text is painted directly
	// by the server without requiring fonts or a toolkit in the client package.
	name := "fixed"
	// X11's default "fixed" is ISO-8859-1. Prefer an installed Unicode
	// X core font so localized Russian/Ukrainian tile labels render as glyphs.
	// Query availability first: opening a missing font is a fatal X protocol
	// error, not a harmless failure.
	unicodeName := "-misc-fixed-medium-r-normal--13-120-75-75-c-70-iso10646-1"
	if ui.hasFont(unicodeName) {
		name = unicodeName
		ui.unicodeFont = true
		ui.fontWidth = 7
	} else {
		ui.fontWidth = 6
		logLine("Linux X11: Unicode core font not installed; using Latin-1 fixed fallback")
	}
	openFont := make([]byte, 8+len(name))
	xput32(openFont, 0, ui.font)
	xput16(openFont, 4, uint16(len(name)))
	copy(openFont[8:], name)
	if err := ui.req(45, 0, openFont); err != nil {
		return err
	}
	create := make([]byte, 32)
	xput32(create, 0, ui.window)
	xput32(create, 4, ui.screen.root)
	xput16(create, 12, linuxOverlayWidth)
	xput16(create, 14, 48)
	xput16(create, 18, 1)               // InputOutput window.
	xput32(create, 24, 1<<1|1<<9|1<<11) // bgPixel, overrideRedirect, eventMask
	xput32(create, 28, ui.screen.color(6, 24, 37))
	create = append(create, u32(1)...)
	create = append(create, u32(1<<15|1<<17|1<<2|1<<3|1<<6)...) // Exposure, StructureNotify
	if err := ui.req(1, 0, create); err != nil {
		return err
	}
	gc := make([]byte, 12)
	xput32(gc, 0, ui.gc)
	xput32(gc, 4, ui.window)
	xput32(gc, 8, 1<<2|1<<14) // foreground and font
	gc = append(gc, u32(ui.screen.color(224, 249, 248))...)
	gc = append(gc, u32(ui.font)...)
	if err := ui.req(55, 0, gc); err != nil {
		return err
	}
	// Core X11 drawing uses one window-wide opacity hint. Unlike the Windows
	// per-pixel path, this also fades text when an X compositor is active.
	ui.opacityAtom, _ = ui.atom("_NET_WM_WINDOW_OPACITY")
	ui.lastOpacity = -1
	if err := ui.setOpacity(50); err != nil {
		logLine("Linux overlay opacity: " + err.Error())
	}
	// Title helps diagnostics and window selectors; the window itself does not
	// appear in the WM taskbar because it is override-redirect and click-through.
	title := []byte("SCOP Agent Overlay")
	prop := make([]byte, 20+len(title))
	xput32(prop, 0, ui.window)
	xput32(prop, 4, 39) // WM_NAME
	xput32(prop, 8, 31) // STRING
	prop[12] = 8
	xput32(prop, 16, uint32(len(title)))
	copy(prop[20:], title)
	if err := ui.req(18, 0, prop); err != nil {
		return err
	}
	if err := ui.setupHotkeyAtoms(); err != nil {
		return err
	}
	// ShapeInput(2) is available with Shape 1.1+ and makes the full overlay
	// click-through (the window never steals focus or blocks the game).
	query := make([]byte, 4+len("SHAPE"))
	xput16(query, 0, uint16(len("SHAPE")))
	copy(query[4:], "SHAPE")
	ext, err := ui.reply(98, 0, query)
	if err == nil && ext[8] == 1 {
		version, vErr := ui.reply(ext[9], 0, nil)
		if vErr == nil && (x16(version, 8) > 1 || x16(version, 8) == 1 && x16(version, 10) >= 1) {
			shape := make([]byte, 12)
			shape[0] = 0 // ShapeSet
			shape[1] = 2 // ShapeInput
			xput32(shape, 4, ui.window)
			if err := ui.req(ext[9], 1, shape); err == nil {
				ui.shapeInput = true
				ui.shapeOpcode = ext[9]
			}
		}
	}
	if !ui.shapeInput {
		// An overlay that intercepts clicks is unacceptable on top of a game.
		return errors.New("X Shape 1.1 click-through support is required")
	}
	return nil
}
func xWindowOpacity(opacity int) uint32 {
	return uint32(uint64(max(0, min(100, opacity))) * 0xffffffff / 100)
}
func (ui *xOverlay) setOpacity(opacity int) error {
	if ui.opacityAtom == 0 || ui.lastOpacity == opacity {
		return nil
	}
	prop := make([]byte, 24)
	xput32(prop, 0, ui.window)
	xput32(prop, 4, ui.opacityAtom)
	xput32(prop, 8, 6) // CARDINAL
	prop[12] = 32
	xput32(prop, 16, 1)
	xput32(prop, 20, xWindowOpacity(opacity))
	if err := ui.req(18, 0, prop); err != nil {
		return err
	}
	ui.lastOpacity = opacity
	return nil
}
func u32(v uint32) []byte { b := make([]byte, 4); xput32(b, 0, v); return b }
func (s xScreen) color(r, g, b byte) uint32 {
	encode := func(v byte, mask uint32) uint32 {
		// Expand a byte into any contiguous RGB mask (e.g. RGB565, XRGB8888).
		shift := 0
		for (mask>>shift)&1 == 0 && shift < 31 {
			shift++
		}
		max := mask >> shift
		return ((uint32(v)*max + 127) / 255 << shift) & mask
	}
	return encode(r, s.red) | encode(g, s.green) | encode(b, s.blue)
}
func newXOverlay(a *Application) (*xOverlay, error) {
	conn, number, err := dialXDisplay(os.Getenv("DISPLAY"))
	if err != nil {
		return nil, err
	}
	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		conn.Close()
		return nil, err
	}
	screen, base, mask, err := xSetup(conn, number)
	if err != nil {
		conn.Close()
		return nil, err
	}
	ui := &xOverlay{app: a, conn: conn, screen: screen, resourceBase: base, resourceMask: mask, monitorRect: desktopRect{0, 0, screen.width, screen.height}}
	if err := ui.setupWindow(); err != nil {
		conn.Close()
		return nil, err
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		conn.Close()
		return nil, err
	}
	if probe, e := newXGameProbe(screen.root); e == nil {
		ui.probe = probe
	} else {
		logLine("Linux screen/focus probe unavailable: " + e.Error())
	}
	return ui, nil
}
func (ui *xOverlay) close() {
	if ui.probe != nil {
		ui.probe.close()
	}
	if ui.conn != nil {
		_ = ui.conn.Close()
	}
}

func xOverlayHeight(rows []MetricSpec) int {
	if len(rows) == 0 {
		return 48
	}
	height := linuxTop + linuxBottom + len(rows)*linuxRowHeight
	group := ""
	for _, item := range rows {
		if item.Group != group && item.Group != "wallet" {
			height += linuxGroupHeight
		}
		group = item.Group
	}
	return height
}
func (ui *xOverlay) showFrame() error {
	if err := ui.showOrder(); err != nil {
		return err
	}
	settings, metrics, status, online := ui.app.renderSnapshot()
	if err := ui.setOpacity(settings.BackgroundOpacity); err != nil {
		return err
	}
	root := desktopRect{0, 0, ui.screen.width, ui.screen.height}
	if ui.probe != nil && time.Since(ui.probeAt) >= 500*time.Millisecond {
		monitor, focused, known, err := ui.probe.poll(root)
		ui.probeAt = time.Now()
		if err != nil {
			logLine("Linux game screen probe lost: " + err.Error())
			ui.probe.close()
			ui.probe = nil
			ui.focusKnown = false
		} else {
			ui.monitorRect, ui.gameFocused, ui.focusKnown = monitor, focused, known
		}
	}
	if ui.probe == nil && time.Since(ui.probeAt) >= 15*time.Second {
		ui.probeAt = time.Now()
		if p, err := newXGameProbe(ui.screen.root); err == nil {
			ui.probe = p
		}
	}
	if !ui.monitorRect.valid() {
		ui.monitorRect = root
	}
	if settings.Layout != "tiles" {
		ui.tileOverrides = nil
		ui.dragKey = ""
		if ui.editing != nil {
			ui.editing.Store(false)
		}
	}
	if ui.hidden != nil && ui.hidden.Load() || status == gameOffline || (ui.focusKnown && !ui.gameFocused && (ui.editing == nil || !ui.editing.Load())) {
		if ui.visible {
			ui.visible = false
			return ui.req(10, 0, u32(ui.window))
		}
		return nil
	}
	if !online {
		metrics = nil
	}
	rows := visibleOverlayRows(settings, metrics, online)
	if len(rows) == 0 && status != gameMainMenu {
		if ui.visible {
			ui.visible = false
			return ui.req(10, 0, u32(ui.window))
		}
		return nil
	}
	measure := func(s string) int { return utf8.RuneCountInString(s) * ui.fontWidth }
	cardWidth, labelEnd := overlayCardDimensionsMeasured(rows, metrics, ui.monitorRect.w, measure, ui.app.metricText, ui.app.metricName)
	ui.tileWidth, ui.labelEnd = cardWidth, labelEnd
	ui.rowCards = nil
	width, height := cardWidth, xOverlayHeight(rows)
	if settings.Layout == "row" {
		cards := rowCardSizesMeasured(rows, metrics, ui.monitorRect.w, measure, ui.app.metricText, ui.app.metricName)
		width, height, ui.rowCards = rowCardsLayout(cards, ui.monitorRect.w)
	}
	if settings.Layout == "tiles" {
		width, height = ui.monitorRect.w, ui.monitorRect.h
	}
	if width < 48 {
		width = 48
	}
	if height > ui.monitorRect.h && settings.Layout != "tiles" {
		height = ui.monitorRect.h
	}
	if height < 48 && settings.Layout == "stacked" {
		height = 48
	}
	x, y := overlayCoords(settings.Position, ui.monitorRect.x, ui.monitorRect.y,
		ui.monitorRect.x+ui.monitorRect.w, ui.monitorRect.y+ui.monitorRect.h, width, height)
	if settings.Layout == "tiles" {
		x = ui.monitorRect.x
		y = ui.monitorRect.y
	}
	layout := fmt.Sprintf("%d,%d %dx%d %s %s", x, y, width, height, status, settings.Layout)
	if layout != ui.lastLayout {
		req := make([]byte, 12)
		xput32(req, 0, ui.window)
		xput16(req, 4, (1<<0)|(1<<1)|(1<<2)|(1<<3))
		xput32(req, 8, uint32(x))
		req = append(req, u32(uint32(y))...)
		req = append(req, u32(uint32(width))...)
		req = append(req, u32(uint32(height))...)
		if err := ui.req(12, 0, req); err != nil {
			return err
		}
		ui.x, ui.y, ui.width, ui.height, ui.lastLayout = x, y, width, height, layout
	}
	// X Shape bounding excludes empty areas from the full-screen Tiles window.
	// The existing empty input shape keeps game controls unblocked.
	if err := ui.setBoundingShape(settings, rows); err != nil {
		return err
	}
	if !ui.visible {
		if err := ui.req(8, 0, u32(ui.window)); err != nil {
			return err
		}
		ui.visible = true
	}
	if err := ui.raise(); err != nil {
		return err
	}
	return ui.paint(settings, metrics, rows, status)
}

type linuxTileRect struct{ x, y, w, h int }

func linuxTileRectsSized(settings Settings, rows []MetricSpec, width, height, tileWidth int) []linuxTileRect {
	result := make([]linuxTileRect, 0, len(rows))
	_, _, columns := rowLayout(len(rows), width, tileWidth)
	for i, item := range rows {
		x, y := rowTileCoords(i, columns, tileWidth)
		if settings.Layout == "tiles" {
			x, y = freeTileCoordsSized(settings, item, i, width, height, tileWidth)
		}
		if settings.Layout == "row" && y+freeTileHeight > height {
			break
		}
		result = append(result, linuxTileRect{x, y, tileWidth, freeTileHeight})
	}
	return result
}
func linuxTileRects(settings Settings, rows []MetricSpec, width, height int) []linuxTileRect {
	return linuxTileRectsSized(settings, rows, width, height, freeTileWidth)
}
func (ui *xOverlay) setBoundingShape(settings Settings, rows []MetricSpec) error {
	if ui.shapeOpcode == 0 {
		return nil
	}
	rects := []linuxTileRect{{0, 0, ui.width, ui.height}}
	if settings.Layout == "tiles" || settings.Layout == "row" {
		rects = ui.tileRects(settings, rows)
	}
	// SHAPE Rectangles, ShapeSet, ShapeBounding. Non-visible space has no tint.
	payload := make([]byte, 12)
	payload[0] = 0
	payload[1] = 0
	payload[2] = 0
	xput32(payload, 4, ui.window)
	for _, r := range rects {
		rect := make([]byte, 8)
		xput16(rect, 0, uint16(int16(r.x)))
		xput16(rect, 2, uint16(int16(r.y)))
		xput16(rect, 4, uint16(r.w))
		xput16(rect, 6, uint16(r.h))
		payload = append(payload, rect...)
	}
	if err := ui.req(ui.shapeOpcode, 1, payload); err != nil {
		return err
	}
	// ShapeInput is empty except during explicit drag editing, when only tile
	// cards accept pointer input and the rest of the game stays clickable.
	input := make([]byte, len(payload))
	copy(input, payload)
	input[1] = 2
	if ui.editing == nil || !ui.editing.Load() || settings.Layout != "tiles" {
		input = input[:12]
	}
	return ui.req(ui.shapeOpcode, 1, input)
}
func (ui *xOverlay) tileRects(settings Settings, rows []MetricSpec) []linuxTileRect {
	if settings.Layout == "row" {
		rects := make([]linuxTileRect, 0, len(ui.rowCards))
		for _, card := range ui.rowCards {
			if card.y+freeTileHeight <= ui.height {
				rects = append(rects, linuxTileRect{card.x, card.y, card.width, freeTileHeight})
			}
		}
		return rects
	}
	if settings.Layout != "tiles" {
		return linuxTileRectsSized(settings, rows, ui.width, ui.height, ui.tileWidth)
	}
	if len(ui.tileOverrides) == 0 {
		return linuxTileRectsSized(settings, rows, ui.width, ui.height, ui.tileWidth)
	}
	altered := settings
	altered.TilePositions = make(map[string]TilePoint, len(settings.TilePositions)+len(ui.tileOverrides))
	for k, v := range settings.TilePositions {
		altered.TilePositions[k] = v
	}
	for k, v := range ui.tileOverrides {
		altered.TilePositions[k] = v
	}
	return linuxTileRectsSized(altered, rows, ui.width, ui.height, ui.tileWidth)
}
func (ui *xOverlay) onButtonDown(x, y int) {
	settings, metrics, _, online := ui.app.renderSnapshot()
	if !online {
		metrics = nil
	}
	rows := visibleOverlayRows(settings, metrics, online)
	rects := ui.tileRects(settings, rows)
	for i := len(rects) - 1; i >= 0; i-- {
		rect := rects[i]
		if x >= rect.x && x < rect.x+rect.w && y >= rect.y && y < rect.y+rect.h {
			ui.dragKey = rows[i].Key
			ui.dragDX = x - rect.x
			ui.dragDY = y - rect.y
			break
		}
	}
}
func (ui *xOverlay) onPointerMove(x, y int) error {
	if ui.dragKey == "" {
		return nil
	}
	if ui.tileOverrides == nil {
		ui.tileOverrides = map[string]TilePoint{}
	}
	ui.tileOverrides[ui.dragKey] = snappedTilePointSized(x-ui.dragDX, y-ui.dragDY, ui.width, ui.height, ui.tileWidth)
	return ui.showFrame()
}
func (ui *xOverlay) onButtonUp(saved chan<- error) {
	if ui.dragKey == "" {
		return
	}
	ui.dragKey = ""
	settings, _, _, _ := ui.app.renderSnapshot()
	if settings.Layout != "tiles" || len(ui.tileOverrides) == 0 {
		return
	}
	coords := make(map[string]TilePoint, len(settings.TilePositions)+len(ui.tileOverrides))
	for k, v := range settings.TilePositions {
		coords[k] = v
	}
	for k, v := range ui.tileOverrides {
		coords[k] = v
	}
	go func() { saved <- ui.app.commitTilePositions(settings.Revision, coords) }()
}

func (ui *xOverlay) raise() error {
	req := make([]byte, 12)
	xput32(req, 0, ui.window)
	xput16(req, 4, 1<<6) // CWStackMode
	xput32(req, 8, 0)    // Above
	return ui.req(12, 0, req)
}

type xPainter struct {
	ui      *xOverlay
	data    bytes.Buffer
	color   uint32
	win, gc uint32 // another window (order plate); zero = the overlay
}

func (p *xPainter) target() (uint32, uint32) {
	if p.win != 0 {
		return p.win, p.gc
	}
	return p.ui.window, p.ui.gc
}

func (p *xPainter) write(op, second byte, payload []byte) { p.data.Write(xReq(op, second, payload)) }
func (p *xPainter) setColor(pixel uint32) {
	if pixel == p.color {
		return
	}
	_, gc := p.target()
	req := make([]byte, 12)
	xput32(req, 0, gc)
	xput32(req, 4, 1<<2)
	xput32(req, 8, pixel)
	p.write(56, 0, req)
	p.color = pixel
}
func (p *xPainter) fill(x, y, w, h int, r, g, b byte) {
	if w <= 0 || h <= 0 {
		return
	}
	p.setColor(p.ui.screen.color(r, g, b))
	win, gc := p.target()
	req := make([]byte, 16)
	xput32(req, 0, win)
	xput32(req, 4, gc)
	xput16(req, 8, uint16(int16(x)))
	xput16(req, 10, uint16(int16(y)))
	xput16(req, 12, uint16(w))
	xput16(req, 14, uint16(h))
	p.write(70, 0, req)
}
func xText(s string, maxChars int) []byte {
	// The server's core fixed font uses one byte per Latin-1 glyph. Draw an
	// em dash as a separate line where values are absent; unsupported Unicode
	// site labels become '?' rather than malformed multi-byte protocol text.
	var out []byte
	for _, r := range s {
		if r == '—' || r == '–' {
			r = '-'
		}
		if r == '→' {
			r = '>'
		}
		if r < 32 || r > 255 {
			r = '?'
		}
		out = append(out, byte(r))
		if len(out) >= maxChars {
			break
		}
	}
	if len([]rune(s)) > maxChars && maxChars >= 3 {
		out[maxChars-3] = '.'
		out[maxChars-2] = '.'
		out[maxChars-1] = '.'
	}
	return out
}
func (p *xPainter) text(x, baseline int, s string, maxChars int, r, g, b byte) {
	if maxChars <= 0 {
		return
	}
	p.setColor(p.ui.screen.color(r, g, b))
	win, gc := p.target()
	payload := make([]byte, 12)
	xput32(payload, 0, win)
	xput32(payload, 4, gc)
	xput16(payload, 8, uint16(int16(x)))
	xput16(payload, 10, uint16(int16(baseline)))
	if p.ui.unicodeFont {
		glyphs := xTextUnicode(s, maxChars)
		if len(glyphs) == 0 {
			return
		}
		payload = append(payload, byte(len(glyphs)), 0)
		for _, glyph := range glyphs {
			payload = append(payload, byte(glyph>>8), byte(glyph))
		}
		p.write(75, 0, payload) // PolyText16, CHAR2B = ISO10646-1 Unicode code point
	} else {
		chars := xText(s, maxChars)
		if len(chars) == 0 {
			return
		}
		payload = append(payload, byte(len(chars)), 0)
		payload = append(payload, chars...)
		p.write(74, 0, payload)
	}
}
func xTextUnicode(s string, maxChars int) []uint16 {
	maxChars = min(max(0, maxChars), 240)
	out := make([]uint16, 0, min(50, maxChars))
	for _, r := range s {
		if len(out) >= maxChars {
			break
		}
		if r < 32 || r > 0xFFFF {
			r = '?'
		}
		out = append(out, uint16(r))
	}
	if utf8.RuneCountInString(s) > maxChars && maxChars >= 3 {
		out[maxChars-3] = '.'
		out[maxChars-2] = '.'
		out[maxChars-1] = '.'
	}
	return out
}
func (p *xPainter) center(x, y, w int, value string, maxChars int, r, g, b byte) {
	chars := min(maxChars, utf8.RuneCountInString(value))
	p.text(x+(w-chars*p.ui.fontWidth)/2, y, value, maxChars, r, g, b)
}
func (ui *xOverlay) paint(settings Settings, metrics map[string]interface{}, rows []MetricSpec, status GameStatus) error {
	p := &xPainter{ui: ui, color: ^uint32(0)}
	pal := paletteFor(ui.themeState.resolve(settings.Theme, settings.AutoFallbackTheme, metrics))
	p.fill(0, 0, ui.width, ui.height, pal.background[0], pal.background[1], pal.background[2])
	if settings.Layout == "row" || settings.Layout == "tiles" {
		return ui.paintAlternative(p, settings, metrics, rows, pal)
	}
	if len(rows) == 0 {
		switch status {
		case gameMainMenu:
			p.text(12, 27, ui.app.tr("main_menu"), 26, pal.accent[0], pal.accent[1], pal.accent[2])
		case gameInGame:
			p.text(12, 27, ui.app.tr("no_metrics"), 26, pal.accent[0], pal.accent[1], pal.accent[2])
		default:
			p.text(12, 27, ui.app.tr("game_offline"), 26, pal.accent[0], pal.accent[1], pal.accent[2])
		}
		return xWrite(ui.conn, p.data.Bytes())
	}
	y, lastGroup := linuxTop, ""
	contentBottom := ui.height - linuxBottom
	if xOverlayHeight(rows) > ui.height {
		contentBottom -= linuxRowHeight
	}
	for i, item := range rows {
		newGroup := item.Group != lastGroup && item.Group != "wallet"
		needed := linuxRowHeight
		if newGroup {
			needed += linuxGroupHeight
		}
		if y+needed > contentBottom {
			p.center(linuxMargin, ui.height-17, ui.width-2*linuxMargin, fmt.Sprintf(ui.app.tr("more"), len(rows)-i), 35, pal.accent[0], pal.accent[1], pal.accent[2])
			break
		}
		if newGroup {
			title := ui.app.tr(item.Group)
			if title == "" {
				title = item.Group
			}
			titleWidth := len(title)*6 + 14
			mid := ui.width / 2
			if mid-titleWidth/2-6 > linuxMargin {
				p.fill(linuxMargin, y+linuxGroupHeight/2, mid-titleWidth/2-6-linuxMargin, 1, pal.separator[0], pal.separator[1], pal.separator[2])
			}
			if mid+titleWidth/2+6 < ui.width-linuxMargin {
				p.fill(mid+titleWidth/2+6, y+linuxGroupHeight/2, ui.width-linuxMargin-(mid+titleWidth/2+6), 1, pal.separator[0], pal.separator[1], pal.separator[2])
			}
			p.center(mid-titleWidth/2, y+19, titleWidth, title, 30, pal.heading[0], pal.heading[1], pal.heading[2])
			y += linuxGroupHeight
		}
		lastGroup = item.Group
		short := ui.app.metricName(item)
		p.text(linuxMargin, y+17, short+":", max(1, (ui.labelEnd-linuxMargin-4)/ui.fontWidth), pal.accent[0], pal.accent[1], pal.accent[2])
		shipClass, _ := metrics["ship_class"].(string)
		label, ratio, hasBar, over := displayMetricWithShip(item, metrics[item.Key], shipClass)
		label = ui.app.metricText(label)
		fx := ui.app.overlayEffectsSnapshot()
		now := time.Now()
		if item.Bar {
			trackX, trackY, trackW, trackH := ui.labelEnd, y+3, ui.width-linuxMargin-ui.labelEnd, 18
			p.fill(trackX, trackY, trackW, trackH, pal.track[0], pal.track[1], pal.track[2])
			if hasBar {
				fillWidth := int(float64(trackW)*ratio + 0.5)
				if fillWidth > 0 {
					if item.Key == "health" {
						if low, bright := lowHealthFlash(metrics[item.Key], now); low {
							if bright {
								p.fill(trackX, trackY, fillWidth, trackH, 255, 65, 76)
							} else {
								p.fill(trackX, trackY, fillWidth, trackH, 119, 41, 49)
							}
						} else if over {
							p.fill(trackX, trackY, fillWidth, trackH, 245, 97, 101)
						} else {
							p.fill(trackX, trackY, fillWidth, trackH, pal.fill[0], pal.fill[1], pal.fill[2])
						}
					} else if over {
						p.fill(trackX, trackY, fillWidth, trackH, 245, 97, 101)
					} else {
						p.fill(trackX, trackY, fillWidth, trackH, pal.fill[0], pal.fill[1], pal.fill[2])
					}
				}
			}
			if item.Key == "health" && hasBar {
				if damage, tint, from, to, active := healthAnimation(fx.healthDamage, now, pal.track); active {
					left, right := trackX+int(float64(trackW)*from+0.5), trackX+int(float64(trackW)*to+0.5)
					if right > left {
						p.fill(left, trackY, right-left, trackH, 244, 72, 85)
					}
					p.center(trackX, trackY+14, trackW, damage, 26, tint[0], tint[1], tint[2])
					y += linuxRowHeight
					continue
				}
			}
			if label == "—" { // Preserve the long missing-data dash visually.
				p.fill(trackX+trackW/2-6, trackY+9, 12, 1, 236, 249, 248)
			} else if hasBar && ratio >= .65 {
				p.center(trackX, trackY+14, trackW, label, 26, pal.background[0], pal.background[1], pal.background[2])
			} else {
				p.center(trackX, trackY+14, trackW, label, 26, 236, 249, 248)
			}
		} else {
			if item.Key == "uec_balance" && metrics[item.Key] != nil {
				if delta, tint, active := walletAnimation(fx.walletChange, now, pal.background); active {
					p.text(ui.labelEnd, y+17, delta, max(1, (ui.width-linuxMargin-ui.labelEnd)/ui.fontWidth), tint[0], tint[1], tint[2])
					y += linuxRowHeight
					continue
				}
			}
			if label == "—" {
				p.fill(ui.labelEnd, y+13, 12, 1, pal.text[0], pal.text[1], pal.text[2])
			} else {
				switch bodyTemperatureLevel(item, metrics[item.Key]) {
				case 1:
					p.text(ui.labelEnd, y+17, label, max(1, (ui.width-linuxMargin-ui.labelEnd)/ui.fontWidth), 105, 184, 255)
				case 2:
					p.text(ui.labelEnd, y+17, label, max(1, (ui.width-linuxMargin-ui.labelEnd)/ui.fontWidth), 255, 211, 109)
				case 3:
					p.text(ui.labelEnd, y+17, label, max(1, (ui.width-linuxMargin-ui.labelEnd)/ui.fontWidth), 245, 97, 107)
				default:
					p.text(ui.labelEnd, y+17, label, max(1, (ui.width-linuxMargin-ui.labelEnd)/ui.fontWidth), pal.text[0], pal.text[1], pal.text[2])
				}
			}
		}
		y += linuxRowHeight
	}
	return xWrite(ui.conn, p.data.Bytes())
}

func (ui *xOverlay) paintAlternative(p *xPainter, settings Settings, metrics map[string]interface{}, rows []MetricSpec, pal overlayPalette) error {
	rects := ui.tileRects(settings, rows)
	for i, rect := range rects {
		item := rows[i]
		labelEnd := ui.labelEnd
		if settings.Layout == "row" {
			labelEnd = ui.rowCards[i].labelEnd
		}
		p.fill(rect.x, rect.y, rect.w, rect.h, pal.background[0], pal.background[1], pal.background[2])
		if settings.TileBorders {
			p.fill(rect.x, rect.y, rect.w, 1, pal.separator[0], pal.separator[1], pal.separator[2])
			p.fill(rect.x, rect.y+rect.h-1, rect.w, 1, pal.separator[0], pal.separator[1], pal.separator[2])
			p.fill(rect.x, rect.y, 1, rect.h, pal.separator[0], pal.separator[1], pal.separator[2])
			p.fill(rect.x+rect.w-1, rect.y, 1, rect.h, pal.separator[0], pal.separator[1], pal.separator[2])
		}
		short := ui.app.metricName(item)
		p.text(rect.x+6, rect.y+22, short+":", max(1, (labelEnd-10)/ui.fontWidth), pal.accent[0], pal.accent[1], pal.accent[2])
		shipClass, _ := metrics["ship_class"].(string)
		label, ratio, hasBar, over := displayMetricWithShip(item, metrics[item.Key], shipClass)
		label = ui.app.metricText(label)
		fx := ui.app.overlayEffectsSnapshot()
		now := time.Now()
		if item.Bar {
			x, y, w, h := rect.x+labelEnd, rect.y+8, rect.w-labelEnd-6, rect.h-16
			p.fill(x, y, w, h, pal.track[0], pal.track[1], pal.track[2])
			if hasBar {
				fill := int(float64(w)*ratio + 0.5)
				if fill > 0 {
					if item.Key == "health" {
						if low, bright := lowHealthFlash(metrics[item.Key], now); low {
							if bright {
								p.fill(x, y, fill, h, 255, 65, 76)
							} else {
								p.fill(x, y, fill, h, 119, 41, 49)
							}
						} else if over {
							p.fill(x, y, fill, h, 245, 97, 101)
						} else {
							p.fill(x, y, fill, h, pal.fill[0], pal.fill[1], pal.fill[2])
						}
					} else if over {
						p.fill(x, y, fill, h, 245, 97, 101)
					} else {
						p.fill(x, y, fill, h, pal.fill[0], pal.fill[1], pal.fill[2])
					}
				}
			}
			if item.Key == "health" && hasBar {
				if damage, tint, from, to, active := healthAnimation(fx.healthDamage, now, pal.track); active {
					left, right := x+int(float64(w)*from+0.5), x+int(float64(w)*to+0.5)
					if right > left {
						p.fill(left, y, right-left, h, 244, 72, 85)
					}
					p.center(x, y+14, w, damage, max(1, (w-4)/ui.fontWidth), tint[0], tint[1], tint[2])
					continue
				}
			}
			if label == "—" {
				p.fill(x+w/2-6, y+h/2, 12, 1, pal.text[0], pal.text[1], pal.text[2])
			} else if hasBar && ratio >= .65 {
				p.center(x, y+14, w, label, max(1, (w-4)/ui.fontWidth), pal.background[0], pal.background[1], pal.background[2])
			} else {
				p.center(x, y+14, w, label, max(1, (w-4)/ui.fontWidth), pal.text[0], pal.text[1], pal.text[2])
			}
		} else if label == "—" {
			p.fill(rect.x+labelEnd, rect.y+17, 12, 1, pal.text[0], pal.text[1], pal.text[2])
		} else {
			color := pal.text
			switch bodyTemperatureLevel(item, metrics[item.Key]) {
			case 1:
				color = [3]byte{105, 184, 255}
			case 2:
				color = [3]byte{255, 211, 109}
			case 3:
				color = [3]byte{245, 97, 107}
			}
			if item.Key == "uec_balance" && metrics[item.Key] != nil {
				if delta, tint, active := walletAnimation(fx.walletChange, now, pal.background); active {
					p.text(rect.x+labelEnd, rect.y+18, label, max(1, (rect.w-labelEnd-6)/ui.fontWidth), color[0], color[1], color[2])
					p.text(rect.x+labelEnd, rect.y+38, delta, max(1, (rect.w-labelEnd-6)/ui.fontWidth), tint[0], tint[1], tint[2])
					continue
				}
			}
			p.text(rect.x+labelEnd, rect.y+22, label, max(1, (rect.w-labelEnd-6)/ui.fontWidth), color[0], color[1], color[2])
		}
	}
	if settings.Layout == "row" && len(rects) < len(rows) {
		p.text(ui.width-90, 23, fmt.Sprintf("+%d more", len(rows)-len(rects)), 14, pal.accent[0], pal.accent[1], pal.accent[2])
	}
	return xWrite(ui.conn, p.data.Bytes())
}

func (ui *xOverlay) run(changed <-chan struct{}, quit <-chan struct{}) error {
	errs := make(chan error, 1)
	events := make(chan [32]byte, 64)
	saved := make(chan error, 1)
	ui.hotkey.grabResults = make(chan bool, 16)
	go func() {
		grabRefused := false
		for {
			header := make([]byte, 32)
			if _, err := io.ReadFull(ui.conn, header); err != nil {
				errs <- err
				return
			}
			if header[0] == 0 && header[10] == xGrabKey {
				grabRefused = true
				continue
			}
			if header[0] == 0 && header[10] == xSetInputFocus { // the key window has gone already
				continue
			}
			if header[0] == 0 {
				errs <- fmt.Errorf("X11 server protocol error %d (request opcode %d)", header[1], header[10])
				return
			}
			if header[0] == 1 { // The only request with a reply here follows a key grab.
				length := int(x32(header, 4)) * 4
				if length > 1<<20 {
					errs <- errors.New("unexpected X11 reply too large")
					return
				}
				if _, err := io.CopyN(io.Discard, ui.conn, int64(length)); err != nil {
					errs <- err
					return
				}
				ui.hotkey.grabResults <- !grabRefused
				grabRefused = false
				continue
			}
			select {
			case events <- [32]byte(header):
			default:
			}
		}
	}()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	animations := time.NewTicker(140 * time.Millisecond)
	defer animations.Stop()
	orderFrames := time.NewTicker(50 * time.Millisecond) // order plate fold and Comm ticker
	defer orderFrames.Stop()
	if err := ui.showFrame(); err != nil {
		return err
	}
	if err := ui.syncHotkey(); err != nil {
		return err
	}
	for {
		select {
		case <-quit:
			return nil
		case <-changed:
			if err := ui.syncHotkey(); err != nil {
				return err
			}
			if err := ui.showFrame(); err != nil {
				return err
			}
		case err := <-saved:
			if err != nil {
				logLine("Linux tiles: save failed: " + err.Error())
				_ = ui.app.fetchSettings()
			}
			ui.tileOverrides = nil
			if e := ui.showFrame(); e != nil {
				return e
			}
		case <-ui.hotkey.open:
			if err := ui.openHotkeyWindow(); err != nil {
				return err
			}
		case granted := <-ui.hotkey.grabResults:
			if err := ui.onGrabResult(granted); err != nil {
				return err
			}
		case ev := <-events:
			code := ev[0] & 0x7f
			if handled, err := ui.onHotkeyWindowEvent(ev[:]); err != nil {
				return err
			} else if handled {
				continue
			}
			if code == 2 || code == 3 {
				ui.onHotkey(ev[:])
				continue
			}
			if code == 12 && ui.visible {
				if err := ui.showFrame(); err != nil {
					return err
				}
			}
			if ui.editing != nil && ui.editing.Load() {
				x, y := int(int16(x16(ev[:], 24))), int(int16(x16(ev[:], 26)))
				switch code {
				case 4:
					if ev[1] == 1 {
						ui.onButtonDown(x, y)
					}
				case 6:
					if err := ui.onPointerMove(x, y); err != nil {
						return err
					}
				case 5:
					if ev[1] == 1 {
						ui.onButtonUp(saved)
					}
				}
			}
		case <-animations.C:
			if ui.visible {
				_, metrics, _, online := ui.app.renderSnapshot()
				if online {
					low, _ := lowHealthFlash(metrics["health"], time.Now())
					if low || ui.app.overlayEffectsSnapshot().active(time.Now()) {
						if err := ui.showFrame(); err != nil {
							return err
						}
					}
				}
			}
		case <-orderFrames.C:
			if ui.orderNeedsFrame() {
				if err := ui.showOrder(); err != nil {
					return err
				}
			}
		case <-ticker.C:
			if err := ui.showFrame(); err != nil {
				return err
			}
		case err := <-errs:
			return err
		}
	}
}
