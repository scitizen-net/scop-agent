//go:build windows

package main

import (
	"runtime"
	"syscall"
	"unsafe"
)

var playSoundW = syscall.NewLazyDLL("winmm.dll").NewProc("PlaySoundW")

func playCriticalHealthSound() {
	go func() {
		wave := criticalHealthChime()
		// SND_MEMORY requires synchronous playback. Use a goroutine so the
		// telemetry and native UI threads are never blocked by the sound.
		_, _, _ = playSoundW.Call(uintptr(unsafe.Pointer(&wave[0])), 0, 0x0004|0x0002)
		runtime.KeepAlive(wave)
	}()
}
