//go:build linux

package main

// Separate, synchronous X11 connection for desktop geometry and active game
// detection. The overlay's event connection must never be read from two
// goroutines (a GetProperty reply could otherwise be consumed as an event).
// All queries are strictly bounded and failure only disables auto-discovery;
// telemetry, the tray and the existing display fallback continue operating.

import (
	"fmt"
	"math"
	"net"
	"os"
	"strings"
	"time"
)

type desktopRect struct{ x, y, w, h int }

func (r desktopRect) valid() bool { return r.w > 0 && r.h > 0 }
func overlapArea(a, b desktopRect) int {
	w := max(0, min(a.x+a.w, b.x+b.w)-max(a.x, b.x))
	h := max(0, min(a.y+a.h, b.y+b.h)-max(a.y, b.y))
	return w * h
}
func monitorForGame(monitors []desktopRect, game desktopRect, fallback desktopRect) desktopRect {
	if !game.valid() || len(monitors) == 0 {
		return fallback
	}
	chosen, bestOverlap, bestDistance := fallback, -1, math.MaxFloat64
	cx, cy := float64(game.x)+float64(game.w)/2, float64(game.y)+float64(game.h)/2
	for _, monitor := range monitors {
		if !monitor.valid() {
			continue
		}
		area := overlapArea(game, monitor)
		dx, dy := cx-(float64(monitor.x)+float64(monitor.w)/2), cy-(float64(monitor.y)+float64(monitor.h)/2)
		distance := dx*dx + dy*dy
		if area > bestOverlap || area == bestOverlap && distance < bestDistance {
			chosen, bestOverlap, bestDistance = monitor, area, distance
		}
	}
	return chosen
}
func looksLikeStarCitizen(windowClass, title string) bool {
	c := strings.ToLower(strings.ReplaceAll(windowClass, "\x00", " "))
	n := strings.ToLower(title)
	// Wine's WM_CLASS normally contains StarCitizen.exe, while some Proton
	// compositors only set the full game title on the top-level window.
	return strings.Contains(c, "starcitizen") || strings.Contains(c, "star citizen") || n == "star citizen" || n == "star citizen (ptu)"
}

type xGameProbe struct {
	conn                                                       net.Conn
	root                                                       uint32
	activeAtom, clientsAtom, classAtom, nameAtom, utf8NameAtom uint32
	randr                                                      byte
	gameWindow                                                 uint32
	lastGame                                                   desktopRect
	lastMonitor                                                desktopRect
}

func newXGameProbe(root uint32) (*xGameProbe, error) {
	conn, number, err := dialXDisplay(os.Getenv("DISPLAY"))
	if err != nil {
		return nil, err
	}
	if err = conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		conn.Close()
		return nil, err
	}
	screen, _, _, err := xSetup(conn, number)
	if err != nil {
		conn.Close()
		return nil, err
	}
	if root != screen.root {
		conn.Close()
		return nil, fmt.Errorf("overlay and window probe have different X11 roots")
	}
	p := &xGameProbe{conn: conn, root: root, lastMonitor: desktopRect{0, 0, screen.width, screen.height}}
	helper := &xOverlay{conn: conn}
	for _, target := range []struct {
		name string
		dst  *uint32
	}{
		{"_NET_ACTIVE_WINDOW", &p.activeAtom}, {"_NET_CLIENT_LIST", &p.clientsAtom},
		{"WM_CLASS", &p.classAtom}, {"WM_NAME", &p.nameAtom}, {"_NET_WM_NAME", &p.utf8NameAtom},
	} {
		a, e := helper.atom(target.name)
		if e != nil {
			conn.Close()
			return nil, e
		}
		*target.dst = a
	}
	extension := make([]byte, 4+len("RANDR"))
	xput16(extension, 0, uint16(len("RANDR")))
	copy(extension[4:], "RANDR")
	if result, e := helper.reply(98, 0, extension); e == nil && result[8] == 1 {
		p.randr = result[9]
		version := make([]byte, 8)
		xput32(version, 0, 1)
		xput32(version, 4, 5)
		if reply, e := helper.reply(p.randr, 0, version); e != nil || x32(reply, 8) < 1 || x32(reply, 8) == 1 && x32(reply, 12) < 5 {
			p.randr = 0 // RandR pre-1.5 cannot supply GetMonitors.
		}
	}
	_ = conn.SetDeadline(time.Time{})
	return p, nil
}
func (p *xGameProbe) close() {
	if p != nil && p.conn != nil {
		_ = p.conn.Close()
	}
}
func (p *xGameProbe) query(op, second byte, body []byte) ([]byte, error) {
	if err := p.conn.SetDeadline(time.Now().Add(800 * time.Millisecond)); err != nil {
		return nil, err
	}
	defer p.conn.SetDeadline(time.Time{})
	return (&xOverlay{conn: p.conn}).reply(op, second, body)
}
func (p *xGameProbe) property(window, atom uint32, maxItems uint32) (byte, []byte, error) {
	if atom == 0 || window == 0 {
		return 0, nil, nil
	}
	if maxItems > 1024 {
		maxItems = 1024
	}
	body := make([]byte, 20)
	xput32(body, 0, window)
	xput32(body, 4, atom)
	xput32(body, 8, 0)
	xput32(body, 12, 0)
	xput32(body, 16, maxItems)
	b, e := p.query(20, 0, body)
	if e != nil {
		return 0, nil, e
	}
	format := b[1]
	unit := int(format) / 8
	length := int(x32(b, 16)) * unit
	if length > len(b)-32 || length < 0 {
		return 0, nil, fmt.Errorf("X11 property payload truncated")
	}
	return format, b[32 : 32+length], nil
}
func (p *xGameProbe) activeWindow() (window uint32, available bool, err error) {
	format, data, err := p.property(p.root, p.activeAtom, 1)
	if err != nil {
		return 0, false, err
	}
	if format != 32 || len(data) < 4 {
		return 0, false, nil
	} // No EWMH active-window property.
	return x32(data, 0), true, nil
}
func (p *xGameProbe) isGameWindow(window uint32) bool {
	if window == 0 {
		return false
	}
	_, class, _ := p.property(window, p.classAtom, 256)
	_, name, _ := p.property(window, p.utf8NameAtom, 256)
	if len(name) == 0 {
		_, name, _ = p.property(window, p.nameAtom, 256)
	}
	return looksLikeStarCitizen(string(class), string(name))
}
func (p *xGameProbe) findGameWindow() uint32 {
	format, clients, e := p.property(p.root, p.clientsAtom, 512)
	if e != nil || format != 32 {
		return 0
	}
	for i := 0; i+4 <= len(clients); i += 4 {
		win := x32(clients, i)
		if p.isGameWindow(win) {
			return win
		}
	}
	return 0
}

// X11 TranslateCoordinates reply stores dst_x/dst_y at byte offsets 12/14,
// immediately after the child-window ID (the bytes at 16+ are padding).
func coordsFromTranslateReply(reply []byte) (int, int, bool) {
	if len(reply) < 16 || reply[0] != 1 || reply[1] == 0 {
		return 0, 0, false
	}
	return int(int16(x16(reply, 12))), int(int16(x16(reply, 14))), true
}
func (p *xGameProbe) geometry(window uint32) desktopRect {
	if window == 0 {
		return desktopRect{}
	}
	b, e := p.query(14, 0, u32(window))
	if e != nil {
		return desktopRect{}
	}
	result := desktopRect{x: int(int16(x16(b, 12))), y: int(int16(x16(b, 14))), w: int(x16(b, 16)), h: int(x16(b, 18))}
	body := make([]byte, 12)
	xput32(body, 0, window)
	xput32(body, 4, p.root)
	if translated, e := p.query(40, 0, body); e == nil {
		if x, y, ok := coordsFromTranslateReply(translated); ok {
			result.x, result.y = x, y
		}
	}
	return result
}
func (p *xGameProbe) monitors() []desktopRect {
	if p.randr == 0 {
		return nil
	}
	body := make([]byte, 8)
	xput32(body, 0, p.root)
	body[4] = 1 // GetMonitors(activeOnly=true)
	b, e := p.query(p.randr, 42, body)
	if e != nil || len(b) < 32 {
		return nil
	}
	count := int(x32(b, 12))
	if count < 1 || count > 32 {
		return nil
	}
	monitors := make([]desktopRect, 0, count)
	at := 32
	for i := 0; i < count; i++ {
		if at+24 > len(b) {
			return nil
		}
		nOutputs := int(x16(b, at+6))
		r := desktopRect{x: int(int16(x16(b, at+8))), y: int(int16(x16(b, at+10))), w: int(x16(b, at+12)), h: int(x16(b, at+14))}
		if r.valid() {
			monitors = append(monitors, r)
		}
		at += 24 + 4*nOutputs
		if at > len(b) {
			return nil
		}
	}
	return monitors
}

// Discover an output at game-window coordinates, not at desktop/root (0,0).
// focused is false only when the desktop reports a different active window and
// an actual game window was identified. Unknown WM support retains the old UI.
func (p *xGameProbe) poll(root desktopRect) (monitor desktopRect, focused bool, known bool, err error) {
	monitor, focused = root, true
	if p == nil {
		return monitor, true, false, nil
	}
	active, activeAvailable, e := p.activeWindow()
	if e != nil {
		return monitor, true, false, e
	}
	if active != 0 && p.isGameWindow(active) {
		p.gameWindow = active
	} else if p.gameWindow == 0 || !p.isGameWindow(p.gameWindow) {
		p.gameWindow = p.findGameWindow()
	}
	if p.gameWindow == 0 {
		return root, true, false, nil
	}
	focused = active == p.gameWindow && active != 0
	// Check the actual game window, not the X11 root or primary output.
	if bounds := p.geometry(p.gameWindow); bounds.valid() {
		p.lastGame = bounds
	}
	monitor = monitorForGame(p.monitors(), p.lastGame, root)
	if !monitor.valid() {
		monitor = root
	}
	p.lastMonitor = monitor
	return monitor, focused, activeAvailable, nil
}
