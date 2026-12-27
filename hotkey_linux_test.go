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

func (c *xTestClient) press(codes ...byte) {
	for _, code := range codes {
		c.key(2, code)
	}
	for i := len(codes) - 1; i >= 0; i-- {
		c.key(3, codes[i])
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
		app := &Application{config: AppConfig{Settings: defaultSettings()}, metrics: map[string]interface{}{}, configPath: filepath.Join(t.TempDir(), "config.json")}
		app.loadOverlayHotkey()
		ui, err := newXOverlay(app)
		for i := 0; err != nil && i < 60; i++ { // Xvfb is starting
			time.Sleep(50 * time.Millisecond)
			ui, err = newXOverlay(app)
		}
		if err != nil {
			t.Fatal(err)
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
	ui.hotkey.toggle = func() { toggles.Add(1) }
	ui.hotkey.open = make(chan struct{})
	changed, quit := make(chan struct{}, 1), make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- ui.run(changed, quit) }()
	setKey := func(value string) {
		ui.app.saveOverlayHotkey(value)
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
	const ctrl, alt, shift, capsLock, home, letterO = 37, 64, 50, 66, 110, 32
	time.Sleep(300 * time.Millisecond)
	client.press(alt, home)
	expect("default key", 1, defaultOverlayHotkey)
	client.press(alt, home)
	client.press(home)
	client.press(ctrl, alt, home)
	expect("second press; key without or with other modifiers", 1, defaultOverlayHotkey)

	client.press(capsLock)
	client.press(alt, home)
	client.press(capsLock)
	expect("with CapsLock on", 1, defaultOverlayHotkey)

	client.key(2, alt)
	client.key(2, home)
	time.Sleep(1200 * time.Millisecond) // long enough for autorepeat
	client.key(3, home)
	client.key(3, alt)
	expect("held key", 1, defaultOverlayHotkey)

	setKey("Ctrl+Shift+O")
	client.press(alt, home)
	expect("old key after a change", 0, "Ctrl+Shift+O")
	client.press(ctrl, shift, letterO)
	expect("new key", 1, "Ctrl+Shift+O")

	setKey("")
	client.press(ctrl, shift, letterO)
	expect("turned off", 0, "")

	taken, _ := parseHotkey("Ctrl+Alt+End")
	if err := client.grabHotkey(taken, true); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	setKey("Ctrl+Alt+End")
	expect("used by another program", 0, "")
	setKey("Home")
	client.press(home)
	expect("a single key, after a refused one", 1, "Home")

	// The window where the player presses a new key.
	const escape, insert, end = 9, 118, 115
	openWindow := func() {
		ui.hotkey.open <- struct{}{}
		time.Sleep(300 * time.Millisecond)
	}
	expectSaved := func(step, want string) {
		t.Helper()
		if got := ui.app.savedOverlayHotkey(); got != want {
			t.Errorf("%s: saved %q, want %q", step, got, want)
		}
	}
	openWindow()
	client.press(home)
	expect("the current key chosen again", 0, "Home")
	openWindow()
	client.press(escape)
	expect("cancelled", 0, "Home")
	expectSaved("cancelled", "Home")
	time.Sleep(hotkeyHeldFor)
	client.press(home)
	expect("works after cancelling", 1, "Home")

	openWindow()
	client.press(ctrl, alt, end)
	expect("chose a key of another program", 0, "")
	expectSaved("chose a key of another program", "Home")
	client.key(2, alt)
	client.key(2, insert)
	time.Sleep(1200 * time.Millisecond) // held: its repeats must not toggle
	client.key(3, insert)
	client.key(3, alt)
	expect("chose another key", 0, "Alt+Insert")
	expectSaved("chose another key", "Alt+Insert")
	time.Sleep(hotkeyHeldFor)
	client.press(alt, insert)
	client.press(home)
	expect("the new key only", 1, "Alt+Insert")

	close(quit)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
