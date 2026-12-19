//go:build linux

package main

import (
	"bytes"
	"encoding/binary"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDBusWireRoundTrip(t *testing.T) {
	left, right := net.Pipe()
	defer left.Close()
	defer right.Close()
	b := &dbusEncoder{}
	b.str("example")
	expected := dbusMessage{kind: 1, serial: 37, path: "/StatusNotifierItem", iface: "org.kde.StatusNotifierItem", member: "Activate", destination: "org.freedesktop.StatusNotifierItem-55-1", signature: "s", body: b.data}
	errch := make(chan error, 1)
	go func() { _, err := left.Write(dbusEncode(expected)); errch <- err }()
	got, err := dbusDecode(right)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-errch; err != nil {
		t.Fatal(err)
	}
	if got.kind != expected.kind || got.serial != expected.serial || got.path != expected.path || got.iface != expected.iface || got.member != expected.member || got.destination != expected.destination || got.signature != expected.signature || !bytes.Equal(got.body, expected.body) {
		t.Fatalf("wrong decoded message: %#v", got)
	}
}
func TestLinuxTrayIconAndMenu(t *testing.T) {
	icons, err := makeTrayIcons()
	if err != nil {
		t.Fatal(err)
	}
	if len(icons) != 4 {
		t.Fatalf("expected 4 tray image sizes, got %d", len(icons))
	}
	for _, p := range icons {
		if len(p.bytes) != int(p.width*p.height*4) {
			t.Fatalf("bad %dx%d icon: %d", p.width, p.height, len(p.bytes))
		}
	}
	var hidden atomic.Bool
	app := &Application{config: AppConfig{Server: "https://scitizen.net"}}
	tray, err := newLinuxTray(app, &hidden, make(chan struct{}, 1), make(chan struct{}, 1))
	if err != nil {
		t.Fatal(err)
	}
	b := &dbusEncoder{}
	tray.menuLayout(b, 0, true)
	if len(b.data) < 40 {
		t.Fatal("empty tray layout")
	}
	if got := binary.LittleEndian.Uint32(b.data[:4]); got != 0 {
		t.Fatalf("root menu id is %d", got)
	}
	tray.click(1)
	if !hidden.Load() || !strings.Contains(tray.menuNames(1)[0], "Show") {
		t.Fatal("tray did not hide overlay")
	}
	tray.click(1)
	if hidden.Load() || !strings.Contains(tray.menuNames(1)[0], "Hide") {
		t.Fatal("tray did not show overlay")
	}
}
func TestLinuxTraySessionBus(t *testing.T) {
	if os.Getenv("SCOP_DBUS_TEST") != "1" {
		t.Skip("run under dbus-run-session to test live D-Bus integration")
	}
	registered := make(chan string, 4)
	var watcher *dbusConnection
	var err error
	watcher, err = newDBusConnection(func(m dbusMessage) {
		if m.member != "RegisterStatusNotifierItem" {
			_ = watcher.errorReply(m, "org.freedesktop.DBus.Error.UnknownMethod", "not supported")
			return
		}
		r := &dbusReader{data: m.body}
		v, e := r.str()
		if e == nil {
			select {
			case registered <- v:
			default:
			}
		}
		_ = watcher.reply(m, "", nil)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer watcher.close()
	b := &dbusEncoder{}
	b.str("org.kde.StatusNotifierWatcher")
	b.u32(0)
	reply, err := watcher.call("org.freedesktop.DBus", "/org/freedesktop/DBus", "org.freedesktop.DBus", "RequestName", "su", b.data)
	if err != nil {
		t.Fatal(err)
	}
	r := &dbusReader{data: reply.body}
	ownerCode, _ := r.u32()
	if ownerCode != 1 {
		t.Fatalf("could not own fake watcher name: %d", ownerCode)
	}
	app := &Application{config: AppConfig{Server: "https://scitizen.net"}}
	changed := make(chan struct{}, 2)
	quit := make(chan struct{}, 1)
	stop := make(chan struct{})
	finished := make(chan struct{})
	var hidden atomic.Bool
	tray, err := newLinuxTray(app, &hidden, changed, quit)
	if err != nil {
		t.Fatal(err)
	}
	go func() { defer close(finished); tray.run(stop) }()
	defer func() {
		close(stop)
		select {
		case <-finished:
		case <-time.After(5 * time.Second):
			t.Error("tray did not shut down")
		}
	}()
	select {
	case name := <-registered:
		if name != tray.name {
			t.Fatalf("wrong watcher registration: %q", name)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("watcher did not receive tray registration")
	}
	client, err := newDBusConnection(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.close()
	prop := &dbusEncoder{}
	prop.str(trayItemInterface)
	prop.str("Title")
	response, err := client.call(tray.name, trayItemPath, trayPropsInterface, "Get", "ss", prop.data)
	if err != nil {
		t.Fatal(err)
	}
	rr := &dbusReader{data: response.body}
	sig, _, err := rr.variant()
	if err != nil {
		t.Fatal(err)
	}
	title, err := rr.str()
	if err != nil || sig != "s" || title != "SCOP Agent" {
		t.Fatalf("unexpected title %q %q: %v", sig, title, err)
	}
	layout := &dbusEncoder{}
	layout.i32(0)
	layout.i32(1)
	layout.array(4, func(*dbusEncoder) {})
	response, err = client.call(tray.name, trayMenuPath, trayMenuInterface, "GetLayout", "iias", layout.data)
	if err != nil {
		t.Fatal(err)
	}
	if response.signature != "u(ia{sv}av)" {
		t.Fatalf("wrong layout signature %q", response.signature)
	}
	invoke := func(id int32) {
		evt := &dbusEncoder{}
		evt.i32(id)
		evt.str("clicked")
		evt.variant("s", func(b *dbusEncoder) { b.str("") })
		evt.u32(0)
		if _, err := client.call(tray.name, trayMenuPath, trayMenuInterface, "Event", "isvu", evt.data); err != nil {
			t.Fatal(err)
		}
	}
	invoke(1)
	if !hidden.Load() {
		t.Fatal("hide event not dispatched")
	}
	invoke(1)
	if hidden.Load() {
		t.Fatal("show event not dispatched")
	}
	invoke(3)
	select {
	case <-quit:
	case <-time.After(4 * time.Second):
		t.Fatal("exit event not dispatched")
	}
}
