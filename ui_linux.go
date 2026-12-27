//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"sync/atomic"
	"syscall"
	"time"
)

// The tray has its own session-bus connection, independent from the X11 overlay.
// The application remains headless when DISPLAY or a compatible compositor is
// missing, but its telemetry relay and (when available) tray remain functional.
func runUI(a *Application) {
	fmt.Println("SCOP Agent: Linux desktop telemetry relay. Ctrl+C to exit.")
	changed := make(chan struct{}, 1)
	quit := make(chan struct{}, 1)
	stopTray := make(chan struct{})
	var hidden, editing atomic.Bool
	tray, err := newLinuxTray(a, &hidden, changed, quit)
	if err != nil {
		logLine("Linux tray: icon unavailable: " + err.Error())
	} else {
		tray.editing = &editing
	}
	a.mu.Lock()
	a.notify = func() {
		select {
		case changed <- struct{}{}:
		default:
		}
		// The menu is cached by StatusNotifier hosts. A revised website layout
		// must invalidate its enabled/disabled Free tiles item immediately.
		if tray != nil {
			settings, _, _, _ := a.renderSnapshot()
			if tray.settingsRevision.Swap(settings.Revision) != settings.Revision {
				tray.menuChanged()
			}
		}
	}
	a.mu.Unlock()
	defer func() { a.mu.Lock(); a.notify = nil; a.mu.Unlock(); close(stopTray) }()
	if tray != nil {
		go tray.run(stopTray)
	}
	for {
		select {
		case <-quit:
			return
		default:
		}
		overlay, err := newXOverlay(a)
		if err != nil {
			logLine("Linux overlay: unavailable (telemetry relay and tray remain active): " + err.Error())
			select {
			case <-quit:
				return
			case <-time.After(15 * time.Second):
			}
			continue
		}
		overlay.hidden = &hidden
		overlay.editing = &editing
		if tray != nil {
			overlay.hotkey.open = tray.openKeyWindow
			overlay.hotkey.toggle = func() { tray.toggleOverlay(hidden.Load()) }
			overlay.hotkey.changed = tray.menuChanged
		}
		logLine("Linux overlay: X11 window initialized; dynamic cards; click-through enabled when X Shape is supported")
		err = overlay.run(changed, quit)
		overlay.close()
		overlay.setActiveHotkey("")
		if err == nil {
			return
		} // User selected Exit from the tray.
		logLine("Linux overlay: disconnected; retrying: " + err.Error())
		select {
		case <-quit:
			return
		case <-time.After(3 * time.Second):
		}
	}
}
func openBrowser(address string) {
	if err := exec.Command("xdg-open", address).Start(); err != nil {
		logLine("browser: xdg-open failed: " + err.Error())
	}
}

// askYesNo uses the desktop's own dialog tool when one is installed.
func askYesNo(title, message string) (yes, shown bool) {
	var cmd *exec.Cmd
	if path, err := exec.LookPath("zenity"); err == nil {
		cmd = exec.Command(path, "--question", "--no-markup", "--width=480", "--title", title, "--text", message)
	} else if path, err := exec.LookPath("kdialog"); err == nil {
		cmd = exec.Command(path, "--title", title, "--yesno", message)
	} else {
		fmt.Fprintln(os.Stderr, title+"\n\n"+message)
		return false, false
	}
	err := cmd.Run()
	if err == nil {
		return true, true
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, true
	}
	logLine("data sharing: dialog failed: " + err.Error())
	return false, false
}

func showError(title, message string) { fmt.Fprintln(os.Stderr, title+": "+message) }

// Preserve Go runtime failures alongside application diagnostics.
func initRuntimeLogging() {
	dir, err := os.UserConfigDir()
	if err != nil {
		return
	}
	dir = filepath.Join(dir, "SCOPAgent")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return
	}
	file, err := os.OpenFile(filepath.Join(dir, "client.log"), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0600)
	if err != nil {
		return
	}
	if err := syscall.Dup2(int(file.Fd()), 2); err != nil {
		file.Close()
		return
	}
	os.Stderr = file
	debug.SetTraceback("all")
	logLine("diagnostics: Linux runtime stderr redirected to client.log")
}
