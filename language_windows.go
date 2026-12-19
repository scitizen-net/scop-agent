//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

var getUserDefaultLocaleName = syscall.NewLazyDLL("kernel32.dll").NewProc("GetUserDefaultLocaleName")

func platformSystemLanguage() string {
	var locale [85]uint16 // LOCALE_NAME_MAX_LENGTH
	n, _, _ := getUserDefaultLocaleName.Call(uintptr(unsafe.Pointer(&locale[0])), uintptr(len(locale)))
	if n == 0 {
		return "en"
	}
	return syscall.UTF16ToString(locale[:])
}
