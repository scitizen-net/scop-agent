//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

func clipboardPassphrase() string {
	if ok, _, _ := user32.NewProc("OpenClipboard").Call(0); ok == 0 {
		return ""
	}
	defer user32.NewProc("CloseClipboard").Call()
	h, _, _ := user32.NewProc("GetClipboardData").Call(13)
	if h == 0 {
		return ""
	}
	size, _, _ := kernel32.NewProc("GlobalSize").Call(h)
	if size < 2 {
		return ""
	}
	p, _, _ := kernel32.NewProc("GlobalLock").Call(h)
	if p == 0 {
		return ""
	}
	defer kernel32.NewProc("GlobalUnlock").Call(h)
	text := unsafe.Slice((*uint16)(unsafe.Pointer(p)), min(size/2, 129))
	for i, c := range text {
		if c == 0 {
			return syscall.UTF16ToString(text[:i])
		}
	}
	return ""
}
