//go:build linux

package main

// StatusNotifierItem (SNI) + DBusMenu integration. KDE Plasma, Unity, Cinnamon,
// MATE, XFCE (StatusNotifier plugin), LXQt and GNOME with AppIndicator support
// use the same freedesktop session bus protocol. This is intentionally separate
// from the X11 overlay so it works in a native Wayland session as well.

import (
	"bytes"
	_ "embed"
	"fmt"
	"image/png"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

const (
	trayItemPath            = "/StatusNotifierItem"
	trayMenuPath            = "/MenuBar"
	trayItemInterface       = "org.kde.StatusNotifierItem"
	trayMenuInterface       = "com.canonical.dbusmenu"
	trayPropsInterface      = "org.freedesktop.DBus.Properties"
	trayIntrospectInterface = "org.freedesktop.DBus.Introspectable"
)

//go:embed assets/icon128.png
var linuxTrayPNG []byte

type trayIcon struct {
	width, height int32
	bytes         []byte
}

func makeTrayIcons() ([]trayIcon, error) {
	img, e := png.Decode(bytes.NewReader(linuxTrayPNG))
	if e != nil {
		return nil, e
	}
	var result []trayIcon
	for _, size := range []int{22, 32, 48, 64} {
		pixels := make([]byte, size*size*4)
		bounds := img.Bounds()
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				r, g, b, a := img.At(bounds.Min.X+x*bounds.Dx()/size, bounds.Min.Y+y*bounds.Dy()/size).RGBA()
				i := (y*size + x) * 4
				// The SNI IconPixmap protocol specifies network-order A,R,G,B octets.
				// Go's Color.RGBA returns premultiplied components. Undo premultiplication
				// because the icon pixmap is straight-alpha ARGB, not an RGBA PNG stream.
				if a != 0 {
					r = (r * 0xffff) / a
					g = (g * 0xffff) / a
					b = (b * 0xffff) / a
				}
				if r > 0xffff {
					r = 0xffff
				}
				if g > 0xffff {
					g = 0xffff
				}
				if b > 0xffff {
					b = 0xffff
				}
				pixels[i], pixels[i+1], pixels[i+2], pixels[i+3] = byte(a>>8), byte(r>>8), byte(g>>8), byte(b>>8)
			}
		}
		result = append(result, trayIcon{int32(size), int32(size), pixels})
	}
	return result, nil
}

type linuxTray struct {
	app                   *Application
	hidden                *atomic.Bool
	editing               *atomic.Bool
	changed               chan<- struct{}
	quit                  chan<- struct{}
	openKeyWindow         chan struct{}
	icons                 []trayIcon
	dbMu                  sync.RWMutex
	db                    *dbusConnection
	name                  string
	rev                   atomic.Uint32
	settingsRevision      atomic.Int64
	shownUpdate           string
	lastUpdateAttempt     time.Time
	lastUpdateFailure     string
	lastCapabilityAttempt time.Time
	lastCapabilityFailure string
	lastConnectionHint    string
}

func newLinuxTray(app *Application, hidden *atomic.Bool, changed chan<- struct{}, quit chan<- struct{}) (*linuxTray, error) {
	icons, e := makeTrayIcons()
	if e != nil {
		return nil, e
	}
	t := &linuxTray{app: app, hidden: hidden, changed: changed, quit: quit, openKeyWindow: make(chan struct{}, 1), icons: icons, name: fmt.Sprintf("org.freedesktop.StatusNotifierItem-%d-1", os.Getpid())}
	t.rev.Store(1)
	settings, _, _, _ := app.renderSnapshot()
	t.settingsRevision.Store(settings.Revision)
	return t, nil
}
func (t *linuxTray) setDBus(d *dbusConnection) { t.dbMu.Lock(); t.db = d; t.dbMu.Unlock() }
func (t *linuxTray) getDBus() *dbusConnection  { t.dbMu.RLock(); defer t.dbMu.RUnlock(); return t.db }
func (t *linuxTray) notify() {
	// Called from arbitrary game/network workers. Keep the
	// notification path non-blocking and free of D-Bus/menu mutations.
	select {
	case t.changed <- struct{}{}:
	default:
	}
}
func (t *linuxTray) menuChanged() {
	t.rev.Add(1)
	if d := t.getDBus(); d != nil {
		b := &dbusEncoder{}
		b.u32(t.rev.Load())
		b.i32(0)
		_ = d.signal(trayMenuPath, trayMenuInterface, "LayoutUpdated", "ui", b.data)
	}
}
func (t *linuxTray) sendNotification(d *dbusConnection, title, body string) error {
	b := &dbusEncoder{}
	b.str("SCOP Agent") // application name
	b.u32(0)            // replacement id
	b.str("")           // icon name (the tray already provides the icon)
	b.str(title)
	b.str(body)
	b.array(4, func(*dbusEncoder) {}) // actions
	b.array(8, func(*dbusEncoder) {}) // hints
	b.i32(10000)                      // milliseconds
	_, err := d.call("org.freedesktop.Notifications", "/org/freedesktop/Notifications", "org.freedesktop.Notifications", "Notify", "susssasa{sv}i", b.data)
	return err
}
func (t *linuxTray) toggleOverlay(show bool) {
	if t.hidden.Swap(!show) == !show {
		return
	}
	t.notify()
	t.menuChanged()
	logLine(fmt.Sprintf("Linux tray: overlay visible preference=%t", show))
}
func (t *linuxTray) click(id int32) {
	switch id {
	case 1:
		t.toggleOverlay(t.hidden.Load()) // invert current hidden state
	case 2:
		openBrowser(t.app.downloadPageURL())
	case 4:
		settings, _, _, _ := t.app.renderSnapshot()
		if id == 4 && settings.Layout != "tiles" {
			return
		}
		if t.editing != nil {
			active := !t.editing.Load()
			t.editing.Store(active)
			t.notify()
			t.menuChanged()
		}
	case 8:
		go t.app.pastePassphrase()
	case 12:
		go func() {
			t.app.toggleDataSharing()
			t.menuChanged()
		}()
	case 7:
		current := t.app.getConfig().Settings.WebRTC
		go func() {
			if err := t.app.setWebRTCPreference(!current); err != nil {
				logLine("WebRTC preference: " + err.Error())
			}
			t.menuChanged()
		}()
	case 20:
		if t.app.updateVersion() != "" {
			openBrowser(updateDownloadURL())
		}
	case 31, 32, 33, 34:
		choices := map[int32]string{31: "auto", 32: "en", 33: "ru", 34: "uk"}
		if err := t.app.setLanguage(choices[id]); err != nil {
			logLine("language: save failed: " + err.Error())
		}
		t.menuChanged()
	case 14:
		select {
		case t.openKeyWindow <- struct{}{}:
		default:
		}
	case 15:
		t.app.saveOverlayHotkey("")
		t.notify()
		t.menuChanged()
	case 3:
		logLine("Linux tray: Exit selected")
		select {
		case t.quit <- struct{}{}:
		default:
		}
	}
}
func (t *linuxTray) pixmaps(b *dbusEncoder) {
	b.array(8, func(b *dbusEncoder) {
		for _, p := range t.icons {
			b.align(8)
			b.i32(p.width)
			b.i32(p.height)
			b.array(1, func(b *dbusEncoder) { b.data = append(b.data, p.bytes...) })
		}
	})
}
func (t *linuxTray) property(iface, name string) (string, func(*dbusEncoder), bool) {
	if iface == trayItemInterface || iface == "org.freedesktop.StatusNotifierItem" {
		text := func(v string) (string, func(*dbusEncoder), bool) { return "s", func(b *dbusEncoder) { b.str(v) }, true }
		pix := func() (string, func(*dbusEncoder), bool) { return "a(iiay)", t.pixmaps, true }
		emptyPix := func() (string, func(*dbusEncoder), bool) {
			return "a(iiay)", func(b *dbusEncoder) { b.array(8, func(*dbusEncoder) {}) }, true
		}
		switch name {
		case "Category":
			return text("ApplicationStatus")
		case "Id":
			return text("scop-agent")
		case "Title":
			return text("SCOP Agent")
		case "Status":
			return text("Active")
		case "WindowId":
			return "u", func(b *dbusEncoder) { b.u32(0) }, true
		case "IconName", "AttentionIconName", "OverlayIconName", "AttentionMovieName", "IconThemePath":
			return text("")
		case "IconPixmap":
			return pix()
		case "AttentionIconPixmap", "OverlayIconPixmap":
			return emptyPix()
		case "ItemIsMenu":
			return "b", func(b *dbusEncoder) { b.bool(true) }, true
		case "Menu":
			return "o", func(b *dbusEncoder) { b.str(trayMenuPath) }, true
		case "ToolTip":
			return "(sa(iiay)ss)", func(b *dbusEncoder) {
				b.align(8)
				b.str("")
				b.array(8, func(*dbusEncoder) {})
				b.str("SCOP Agent")
				b.str(t.app.connectionHint())
			}, true
		}
	}
	if iface == trayMenuInterface {
		switch name {
		case "Version":
			return "u", func(b *dbusEncoder) { b.u32(3) }, true
		case "TextDirection":
			return "s", func(b *dbusEncoder) { b.str("ltr") }, true
		case "Status":
			return "s", func(b *dbusEncoder) { b.str("normal") }, true
		case "IconThemePath":
			return "as", func(b *dbusEncoder) { b.array(4, func(*dbusEncoder) {}) }, true
		}
	}
	return "", nil, false
}

var trayItemPropertyNames = []string{"Category", "Id", "Title", "Status", "WindowId", "IconName", "IconPixmap", "AttentionIconName", "AttentionIconPixmap", "AttentionMovieName", "OverlayIconName", "OverlayIconPixmap", "ItemIsMenu", "Menu", "ToolTip"}
var trayMenuPropertyNames = []string{"Version", "TextDirection", "Status", "IconThemePath"}

func (t *linuxTray) propertyMap(b *dbusEncoder, iface string, names []string) {
	b.array(8, func(b *dbusEncoder) {
		for _, name := range names {
			sig, write, ok := t.property(iface, name)
			if !ok {
				continue
			}
			b.align(8)
			b.str(name)
			b.variant(sig, write)
		}
	})
}
func validTrayMenuID(id int32) bool {
	switch id {
	case 0, 1, 2, 3, 4, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 20, 30, 31, 32, 33, 34:
		return true
	}
	return false
}
func (t *linuxTray) menuNames(id int32) []string {
	switch id {
	case 8:
		return []string{t.app.tr("paste_pass")}
	case 9:
		return []string{t.app.telemetryLabel()}
	case 10:
		return []string{"SCOP Agent " + appVersion}
	case 11:
		if v := t.app.gameVersionLabel(); v != "" {
			return []string{v}
		}
	case 1:
		label, key := t.app.overlayMenuItem(!t.hidden.Load())
		if key != "" {
			label += " (" + key + ")"
		}
		return []string{label}
	case 13:
		return []string{t.app.hotkeyMenuLabel()}
	case 14:
		return []string{t.app.tr("key_change")}
	case 15:
		return []string{t.app.tr("key_off")}
	case 2:
		return []string{t.app.tr("open_site")}
	case 4:
		return []string{t.app.tr("edit_tiles")}
	case 6:
		if !t.app.connectionActive() {
			return []string{t.app.tr("connection_offline")}
		}
		return []string{t.app.tr("connection_online")}
	case 7:
		return []string{t.app.tr("webrtc_toggle")}
	case 12:
		return []string{t.app.tr("share_data")}
	case 20:
		if v := t.app.updateVersion(); v != "" {
			return []string{fmt.Sprintf(t.app.tr("update_menu"), v)}
		}
	case 30:
		return []string{t.app.tr("language")}
	case 31:
		return []string{t.app.tr("automatic")}
	case 32:
		return []string{"English"}
	case 33:
		return []string{"Русский"}
	case 34:
		return []string{"Українська"}
	case 3:
		return []string{t.app.tr("exit")}
	}
	return nil
}
func (t *linuxTray) menuProperties(b *dbusEncoder, id int32) {
	b.array(8, func(b *dbusEncoder) {
		if labels := t.menuNames(id); len(labels) > 0 {
			b.align(8)
			b.str("label")
			b.variant("s", func(b *dbusEncoder) { b.str(labels[0]) })
		}
		if id == 4 || id == 7 || id == 12 {
			settings, _, _, _ := t.app.renderSnapshot()
			if id == 4 && settings.Layout != "tiles" {
				b.align(8)
				b.str("enabled")
				b.variant("b", func(b *dbusEncoder) { b.bool(false) })
			}
			b.align(8)
			b.str("toggle-type")
			b.variant("s", func(b *dbusEncoder) { b.str("checkmark") })
			b.align(8)
			b.str("toggle-state")
			b.variant("i", func(b *dbusEncoder) {
				state := int32(0)
				if (id == 4 && t.editing != nil && t.editing.Load()) || (id == 7 && t.app.getConfig().Settings.WebRTC) || (id == 12 && t.app.dataSharingEnabled()) {
					state = 1
				}
				b.i32(state)
			})
		}
		if id == 9 || id == 6 || id == 10 || id == 11 {
			b.align(8)
			b.str("enabled")
			b.variant("b", func(b *dbusEncoder) { b.bool(false) })
		}
		if id >= 31 && id <= 34 {
			b.align(8)
			b.str("toggle-type")
			b.variant("s", func(b *dbusEncoder) { b.str("radio") })
			choice, _ := t.app.languageState()
			value := map[int32]string{31: "auto", 32: "en", 33: "ru", 34: "uk"}[id]
			b.align(8)
			b.str("toggle-state")
			b.variant("i", func(b *dbusEncoder) {
				if choice == value {
					b.i32(1)
				} else {
					b.i32(0)
				}
			})
		}
		if id == 0 || id == 13 || id == 30 {
			b.align(8)
			b.str("children-display")
			b.variant("s", func(b *dbusEncoder) { b.str("submenu") })
		}
	})
}
func (t *linuxTray) menuLayout(b *dbusEncoder, id int32, withChildren bool) {
	b.align(8)
	b.i32(id)
	t.menuProperties(b, id)
	b.array(1, func(b *dbusEncoder) {
		if !withChildren {
			return
		}
		var children []int32
		if id == 0 {
			children = []int32{10}
			if t.app.gameVersionLabel() != "" {
				children = append(children, 11)
			}
			if t.app.telemetryLabel() != "" {
				children = append(children, 9)
			}
			if t.app.gameSupportsActionCatalog() {
				children = append(children, 8)
			}
			children = append(children, 6, 1, 13, 2, 4, 12, 7)
			if t.app.updateVersion() != "" {
				children = append(children, 20)
			}
			children = append(children, 30, 3)
		} else if id == 13 {
			children = []int32{14}
			if t.app.savedOverlayHotkey() != "" {
				children = append(children, 15)
			}
		} else if id == 30 {
			children = []int32{31, 32, 33, 34}
		}
		for _, child := range children {
			b.variant("(ia{sv}av)", func(b *dbusEncoder) { t.menuLayout(b, child, false) })
		}
	})
}
func (t *linuxTray) handleCall(d *dbusConnection, m dbusMessage) {
	respond := func(sig string, b *dbusEncoder) { _ = d.reply(m, sig, b.data) }
	bad := func(reason string) { _ = d.errorReply(m, "org.freedesktop.DBus.Error.InvalidArgs", reason) }
	r := &dbusReader{data: m.body}
	b := &dbusEncoder{}
	switch m.iface {
	case trayPropsInterface:
		iface, e := r.str()
		if e != nil {
			bad("missing interface")
			return
		}
		switch m.member {
		case "Get":
			name, e := r.str()
			if e != nil {
				bad("missing property")
				return
			}
			sig, write, ok := t.property(iface, name)
			if !ok {
				bad("unknown property")
				return
			}
			b.variant(sig, write)
			respond("v", b)
			return
		case "GetAll":
			names := trayItemPropertyNames
			if iface == trayMenuInterface {
				names = trayMenuPropertyNames
			} else if iface != trayItemInterface && iface != "org.freedesktop.StatusNotifierItem" {
				bad("unknown interface")
				return
			}
			t.propertyMap(b, iface, names)
			respond("a{sv}", b)
			return
		case "Set":
			_ = d.errorReply(m, "org.freedesktop.DBus.Error.PropertyReadOnly", "properties are read-only")
			return
		}
	case trayItemInterface, "org.freedesktop.StatusNotifierItem":
		switch m.member {
		case "Activate":
			t.toggleOverlay(true)
		case "SecondaryActivate":
			t.toggleOverlay(!t.hidden.Load())
		case "ContextMenu": // Context menu is exported via Menu on the same bus.
		case "Scroll": // No background state is changed by scroll input.
		default:
			bad("unknown StatusNotifierItem method")
			return
		}
		respond("", b)
		return
	case trayMenuInterface:
		switch m.member {
		case "GetLayout":
			parent, e := r.i32()
			if e != nil {
				bad("missing parent id")
				return
			}
			depth, e := r.i32()
			if e != nil {
				bad("missing recursion depth")
				return
			}
			if !validTrayMenuID(parent) {
				bad("unknown menu item")
				return
			}
			b.u32(t.rev.Load())
			t.menuLayout(b, parent, depth != 0)
			respond("u(ia{sv}av)", b)
			return
		case "GetGroupProperties":
			// Input: ai, as. Return each known requested node with its properties.
			ids, e := readDBusIntArray(r)
			if e != nil {
				bad("invalid ids")
				return
			}
			b.array(8, func(b *dbusEncoder) {
				for _, id := range ids {
					if !validTrayMenuID(id) {
						continue
					}
					b.align(8)
					b.i32(id)
					t.menuProperties(b, id)
				}
			})
			respond("a(ia{sv})", b)
			return
		case "GetProperty":
			id, e := r.i32()
			if e != nil {
				bad("invalid id")
				return
			}
			key, e := r.str()
			if e != nil {
				bad("invalid property")
				return
			}
			if (id == 0 || id == 30) && key == "children-display" {
				b.variant("s", func(b *dbusEncoder) { b.str("submenu") })
				respond("v", b)
				return
			}
			if validTrayMenuID(id) && id != 0 && len(t.menuNames(id)) != 0 && key == "label" {
				b.variant("s", func(b *dbusEncoder) { b.str(t.menuNames(id)[0]) })
				respond("v", b)
				return
			}
			bad("property not present")
			return
		case "Event":
			id, e := r.i32()
			if e != nil {
				bad("missing id")
				return
			}
			event, e := r.str()
			if e != nil {
				bad("missing event")
				return
			}
			if event == "clicked" {
				t.click(id)
			}
			respond("", b)
			return
		case "EventGroup":
			// Some hosts batch DBusMenu activations. Always reply with the standard
			// array of invalid IDs, even if no event had to be rejected.
			size, e := r.u32()
			if e != nil {
				bad("invalid event group")
				return
			}
			if e = r.align(8); e != nil {
				bad("invalid event group")
				return
			}
			if size > 65536 || int(size) > len(r.data)-r.offset {
				bad("event group too large")
				return
			}
			end := r.offset + int(size)
			var invalid []int32
			for r.offset < end {
				if e = r.align(8); e != nil {
					bad("truncated event group")
					return
				}
				id, e := r.i32()
				if e != nil {
					bad("invalid event id")
					return
				}
				event, e := r.str()
				if e != nil {
					bad("invalid event type")
					return
				}
				sig, _, e := r.variant()
				if e != nil {
					bad("invalid event payload")
					return
				}
				if e = skipDBusValue(r, sig); e != nil {
					bad("invalid event value")
					return
				}
				if _, e = r.u32(); e != nil {
					bad("missing event timestamp")
					return
				}
				if !validTrayMenuID(id) || id == 0 {
					invalid = append(invalid, id)
				} else if event == "clicked" {
					t.click(id)
				}
			}
			b.array(4, func(b *dbusEncoder) {
				for _, id := range invalid {
					b.i32(id)
				}
			})
			respond("ai", b)
			return
		case "AboutToShow":
			respond("b", func() *dbusEncoder { b.bool(false); return b }())
			return
		case "AboutToShowGroup":
			b.array(4, func(*dbusEncoder) {})
			b.array(4, func(*dbusEncoder) {})
			respond("aiai", b)
			return
		}
	case trayIntrospectInterface:
		if m.member == "Introspect" {
			switch m.path {
			case trayItemPath:
				b.str(trayItemXML)
			case trayMenuPath:
				b.str(trayMenuXML)
			default:
				bad("unknown object")
				return
			}
			respond("s", b)
			return
		}
	case "org.freedesktop.DBus.Peer":
		switch m.member {
		case "Ping":
			respond("", b)
			return
		case "GetMachineId":
			bad("GetMachineId not available")
			return
		}
	}
	_ = d.errorReply(m, "org.freedesktop.DBus.Error.UnknownMethod", "no such method")
}
func readDBusIntArray(r *dbusReader) ([]int32, error) {
	size, e := r.u32()
	if e != nil {
		return nil, e
	}
	if e = r.align(4); e != nil {
		return nil, e
	}
	if size > 65536 || int(size) > len(r.data)-r.offset || size%4 != 0 {
		return nil, fmt.Errorf("invalid D-Bus integer array size %d", size)
	}
	end := r.offset + int(size)
	items := make([]int32, 0, size/4)
	for r.offset < end {
		v, e := r.i32()
		if e != nil {
			return nil, e
		}
		items = append(items, v)
	}
	return items, nil
}
func skipDBusValue(r *dbusReader, sig string) error {
	switch sig {
	case "s", "o":
		_, e := r.str()
		return e
	case "g":
		_, e := r.sig()
		return e
	case "i", "u", "b":
		_, e := r.u32()
		return e
	case "y":
		_, e := r.byte()
		return e
	case "ay":
		size, e := r.u32()
		if e != nil {
			return e
		}
		if int(size) > len(r.data)-r.offset {
			return fmt.Errorf("truncated byte array")
		}
		r.offset += int(size)
		return nil
	default:
		return fmt.Errorf("unsupported D-Bus event payload signature %q", sig)
	}
}
func (t *linuxTray) register(d *dbusConnection) error {
	b := &dbusEncoder{}
	b.str(t.name)
	// KDE's watcher is widely deployed. The freedesktop name is supported by
	// other implementations; on reconnect the first available watcher wins.
	for _, w := range []string{"org.kde.StatusNotifierWatcher", "org.freedesktop.StatusNotifierWatcher"} {
		if _, e := d.call(w, "/StatusNotifierWatcher", w, "RegisterStatusNotifierItem", "s", b.data); e == nil {
			return nil
		}
	}
	return fmt.Errorf("no StatusNotifierWatcher available (GNOME may need the AppIndicator extension)")
}
func (t *linuxTray) watcherOwner(d *dbusConnection) string {
	for _, w := range []string{"org.kde.StatusNotifierWatcher", "org.freedesktop.StatusNotifierWatcher"} {
		b := &dbusEncoder{}
		b.str(w)
		resp, e := d.call("org.freedesktop.DBus", "/org/freedesktop/DBus", "org.freedesktop.DBus", "GetNameOwner", "s", b.data)
		if e == nil {
			r := &dbusReader{data: resp.body}
			owner, _ := r.str()
			if owner != "" {
				return w + ":" + owner
			}
		}
	}
	return ""
}
func (t *linuxTray) run(stop <-chan struct{}) {
	var issue string
	report := func(s string) {
		if s != issue {
			issue = s
			if s != "" {
				logLine("Linux tray: " + s)
			}
		}
	}
	for {
		select {
		case <-stop:
			return
		default:
		}
		// The bus can be started after login; don't make missing tray support fatal.
		var d *dbusConnection
		var err error
		d, err = newDBusConnection(func(m dbusMessage) {
			if active := t.getDBus(); active != nil {
				t.handleCall(active, m)
			}
		})
		if err != nil {
			report("session bus unavailable: " + err.Error())
		} else {
			t.setDBus(d)
			b := &dbusEncoder{}
			b.str(t.name)
			b.u32(0)
			resp, e := d.call("org.freedesktop.DBus", "/org/freedesktop/DBus", "org.freedesktop.DBus", "RequestName", "su", b.data)
			if e != nil {
				err = e
			} else {
				r := &dbusReader{data: resp.body}
				result, e := r.u32()
				if e != nil {
					err = e
				} else if result != 1 && result != 4 {
					err = fmt.Errorf("cannot own tray service name (reply=%d)", result)
				}
			}
			if err != nil {
				report("service registration failed: " + err.Error())
				d.close()
			} else {
				logLine("Linux tray: D-Bus StatusNotifierItem service ready")
				ticker := time.NewTicker(10 * time.Second)
				lastOwner := ""
				lastKnownUpdate := ""
				lastGameVersion := ""
				refresh := func() {
					owner := t.watcherOwner(d)
					if owner == "" {
						report("no StatusNotifierWatcher (GNOME may need AppIndicator and KStatusNotifierItem Support)")
						lastOwner = ""
						return
					}
					actions, fields, enums, pending := t.app.capabilityAlertCounts()
					if pending && (t.lastCapabilityAttempt.IsZero() || time.Since(t.lastCapabilityAttempt) >= time.Minute) {
						t.lastCapabilityAttempt = time.Now()
						if err := t.sendNotification(d, t.app.tr("capability_title"), fmt.Sprintf(t.app.tr("capability_body"), actions, fields+enums)); err == nil {
							t.app.markCapabilityNotified()
							t.lastCapabilityFailure = ""
							logLine("Linux tray: new game capability notification displayed")
						} else if err.Error() != t.lastCapabilityFailure {
							t.lastCapabilityFailure = err.Error()
							logLine("Linux tray: capability notification unavailable: " + err.Error())
						}
					}
					if t.app.gameOfflineNoticePending() {
						t.app.markGameOfflineNotified() // one try: a missed notice is not worth repeating
						if err := t.sendNotification(d, t.app.tr("offline_title"), t.app.tr("offline_body")); err != nil {
							logLine("Linux tray: game offline notification unavailable: " + err.Error())
						} else {
							logLine("Linux tray: game offline notification shown")
						}
					}
					hint := t.app.connectionHint()
					if hint != t.lastConnectionHint {
						t.lastConnectionHint = hint
						t.menuChanged()
					}
					gameVersion := t.app.gameVersionLabel() + t.app.telemetryLabel()
					if gameVersion != lastGameVersion {
						lastGameVersion = gameVersion
						t.menuChanged()
					}
					latest := t.app.updateVersion()
					if latest != lastKnownUpdate {
						lastKnownUpdate = latest
						t.menuChanged()
					}
					if latest != "" && latest != t.shownUpdate && time.Since(t.lastUpdateAttempt) >= time.Minute && (t.lastCapabilityAttempt.IsZero() || time.Since(t.lastCapabilityAttempt) >= 15*time.Second) {
						t.lastUpdateAttempt = time.Now()
						if err := t.sendNotification(d, t.app.tr("update_title"), fmt.Sprintf(t.app.tr("update_body"), latest)); err == nil {
							t.shownUpdate = latest
							t.lastUpdateFailure = ""
							logLine("Linux tray: update notification shown for " + latest)
						} else if err.Error() != t.lastUpdateFailure {
							t.lastUpdateFailure = err.Error()
							logLine("Linux tray: update notification unavailable: " + err.Error())
						}
					}
					if owner != lastOwner {
						if e := t.register(d); e != nil {
							report(e.Error())
							return
						}
						lastOwner = owner
						report("")
						logLine("Linux tray: registered with " + owner)
					}
				}
				refresh()
				running := true
				for running {
					select {
					case <-stop:
						running = false
					case <-d.closed:
						running = false
					case <-ticker.C:
						refresh()
					}
				}
				ticker.Stop()
				d.close()
				t.setDBus(nil)
				select {
				case <-stop:
					return
				default:
				}
			}
		}
		select {
		case <-stop:
			return
		case <-time.After(5 * time.Second):
		}
	}
}

const trayItemXML = `<!DOCTYPE node PUBLIC "-//freedesktop//DTD D-BUS Object Introspection 1.0//EN" "http://www.freedesktop.org/standards/dbus/1.0/introspect.dtd"><node><interface name="org.kde.StatusNotifierItem"><method name="Activate"><arg type="i" direction="in"/><arg type="i" direction="in"/></method><method name="SecondaryActivate"><arg type="i" direction="in"/><arg type="i" direction="in"/></method><method name="ContextMenu"><arg type="i" direction="in"/><arg type="i" direction="in"/></method><method name="Scroll"><arg type="i" direction="in"/><arg type="s" direction="in"/></method><property name="Category" type="s" access="read"/><property name="Id" type="s" access="read"/><property name="Title" type="s" access="read"/><property name="Status" type="s" access="read"/><property name="WindowId" type="u" access="read"/><property name="IconName" type="s" access="read"/><property name="IconPixmap" type="a(iiay)" access="read"/><property name="AttentionIconName" type="s" access="read"/><property name="AttentionIconPixmap" type="a(iiay)" access="read"/><property name="OverlayIconName" type="s" access="read"/><property name="OverlayIconPixmap" type="a(iiay)" access="read"/><property name="ItemIsMenu" type="b" access="read"/><property name="Menu" type="o" access="read"/><property name="ToolTip" type="(sa(iiay)ss)" access="read"/></interface><interface name="org.freedesktop.DBus.Properties"><method name="Get"><arg name="interface" type="s" direction="in"/><arg name="name" type="s" direction="in"/><arg name="value" type="v" direction="out"/></method><method name="GetAll"><arg name="interface" type="s" direction="in"/><arg name="properties" type="a{sv}" direction="out"/></method></interface><interface name="org.freedesktop.DBus.Introspectable"><method name="Introspect"><arg type="s" direction="out"/></method></interface></node>`
const trayMenuXML = `<!DOCTYPE node PUBLIC "-//freedesktop//DTD D-BUS Object Introspection 1.0//EN" "http://www.freedesktop.org/standards/dbus/1.0/introspect.dtd"><node><interface name="com.canonical.dbusmenu"><method name="GetLayout"><arg name="parentId" type="i" direction="in"/><arg name="depth" type="i" direction="in"/><arg name="propertyNames" type="as" direction="in"/><arg name="revision" type="u" direction="out"/><arg name="layout" type="(ia{sv}av)" direction="out"/></method><method name="GetGroupProperties"><arg type="ai" direction="in"/><arg type="as" direction="in"/><arg type="a(ia{sv})" direction="out"/></method><method name="GetProperty"><arg type="i" direction="in"/><arg type="s" direction="in"/><arg type="v" direction="out"/></method><method name="Event"><arg type="i" direction="in"/><arg type="s" direction="in"/><arg type="v" direction="in"/><arg type="u" direction="in"/></method><method name="EventGroup"><arg type="a(isvu)" direction="in"/><arg type="ai" direction="out"/></method><method name="AboutToShow"><arg type="i" direction="in"/><arg type="b" direction="out"/></method><method name="AboutToShowGroup"><arg type="ai" direction="in"/><arg type="ai" direction="out"/><arg type="ai" direction="out"/></method><property name="Version" type="u" access="read"/><property name="TextDirection" type="s" access="read"/><property name="Status" type="s" access="read"/><property name="IconThemePath" type="as" access="read"/><signal name="LayoutUpdated"><arg type="u"/><arg type="i"/></signal></interface><interface name="org.freedesktop.DBus.Properties"><method name="Get"><arg type="s" direction="in"/><arg type="s" direction="in"/><arg type="v" direction="out"/></method><method name="GetAll"><arg type="s" direction="in"/><arg type="a{sv}" direction="out"/></method></interface><interface name="org.freedesktop.DBus.Introspectable"><method name="Introspect"><arg type="s" direction="out"/></method></interface></node>`
