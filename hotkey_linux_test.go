//go:build linux

package main

import (
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// xTestClient is a second X11 client that presses keys through XTEST.
type xTestClient struct {
	*xOverlay
	t      *testing.T
	opcode byte
}

func (c *xTestClient) key(kind, code byte) {
	body := make([]byte, 32)
	body[0], body[1] = kind, code // 2 press, 3 release
	if err := c.req(c.opcode, 2, body); err != nil {
		c.t.Fatal(err)
	}
}

func (c *xTestClient) press(syms ...uint32) {
	for _, sym := range syms {
		c.key(2, c.keyCodes[sym])
	}
	for i := len(syms) - 1; i >= 0; i-- {
		c.key(3, c.keyCodes[syms[i]])
	}
}

func TestLinuxHotkeyTogglesOverlay(t *testing.T) {
	path, err := exec.LookPath("Xvfb")
	if err != nil {
		t.Skip("Xvfb is not installed")
	}
	const display = ":197"
	server := exec.Command(path, display, "-screen", "0", "1024x768x24", "-ac", "-nolisten", "tcp")
	if err := server.Start(); err != nil {
		t.Skip(err)
	}
	defer func() { _ = server.Process.Kill(); _, _ = server.Process.Wait() }()
	t.Setenv("DISPLAY", display)
	t.Setenv("XAUTHORITY", filepath.Join(t.TempDir(), "absent"))
	open := func() *xOverlay {
		app := &Application{config: AppConfig{Settings: defaultSettings()}, metrics: map[string]interface{}{}}
		ui, err := newXOverlay(app)
		for i := 0; err != nil && i < 60; i++ { // Xvfb is starting
			time.Sleep(50 * time.Millisecond)
			ui, err = newXOverlay(app)
		}
		if err != nil {
			t.Fatal(err)
		}
		if ui.keyCodes == nil {
			t.Fatal("no keyboard map")
		}
		return ui
	}
	ui, client := open(), &xTestClient{xOverlay: open(), t: t}
	defer ui.close()
	defer client.close()
	query := append([]byte{5, 0, 0, 0}, "XTEST"...)
	ext, err := client.reply(98, 0, query)
	if err != nil || ext[8] != 1 {
		t.Skip("no XTEST")
	}
	client.opcode = ext[9]

	var toggles atomic.Int32
	ui.toggle = func() { toggles.Add(1) }
	changed, quit := make(chan struct{}, 1), make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- ui.run(changed, quit) }()
	setKey := func(value string) {
		ui.app.mu.Lock()
		ui.app.config.Settings.OverlayHotkey = value
		ui.app.mu.Unlock()
		changed <- struct{}{}
		time.Sleep(300 * time.Millisecond)
	}
	expect := func(step string, want int32, active string) {
		t.Helper()
		time.Sleep(300 * time.Millisecond)
		if got := toggles.Swap(0); got != want {
			t.Errorf("%s: %d toggles, want %d", step, got, want)
		}
		if _, got := ui.app.overlayMenuItem(true); got != active {
			t.Errorf("%s: menu shows %q, want %q", step, got, active)
		}
	}
	const ctrl, alt, shift, capsLock, home, letterO = 0xffe3, 0xffe9, 0xffe1, 0xffe5, 0xff50, 'o'
	time.Sleep(300 * time.Millisecond)
	client.press(ctrl, alt, home)
	expect("default key", 1, defaultOverlayHotkey)
	client.press(ctrl, alt, home)
	client.press(home)
	client.press(ctrl, home)
	expect("second press; key without its modifiers", 1, defaultOverlayHotkey)

	client.press(capsLock)
	client.press(ctrl, alt, home)
	client.press(capsLock)
	expect("with CapsLock on", 1, defaultOverlayHotkey)

	client.key(2, client.keyCodes[ctrl])
	client.key(2, client.keyCodes[alt])
	client.key(2, client.keyCodes[home])
	time.Sleep(1200 * time.Millisecond) // long enough for autorepeat
	client.key(3, client.keyCodes[home])
	client.key(3, client.keyCodes[alt])
	client.key(3, client.keyCodes[ctrl])
	expect("held key", 1, defaultOverlayHotkey)

	setKey("Ctrl+Shift+O")
	client.press(ctrl, alt, home)
	expect("old key after a change", 0, "Ctrl+Shift+O")
	client.press(ctrl, shift, letterO)
	expect("new key", 1, "Ctrl+Shift+O")

	setKey("")
	client.press(ctrl, shift, letterO)
	expect("turned off", 0, "")

	taken, _ := parseHotkey("Ctrl+Alt+End")
	if err := client.grabHotkey(taken, client.keyCodes[0xff57], true); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	setKey("Ctrl+Alt+End")
	expect("used by another program", 0, "")
	setKey("Ctrl+Alt+Home")
	client.press(ctrl, alt, home)
	expect("works again with a free key", 1, "Ctrl+Alt+Home")

	close(quit)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
