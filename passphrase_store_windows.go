//go:build windows

package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// DPAPI ties the saved passphrase to the current Windows user account.
func protectSecret(plain []byte) ([]byte, error) {
	return dpapi(plain, true)
}

func unprotectSecret(data []byte) ([]byte, error) {
	return dpapi(data, false)
}

func dpapi(in []byte, protect bool) ([]byte, error) {
	if len(in) == 0 {
		return nil, windows.ERROR_INVALID_DATA
	}
	src := windows.DataBlob{Size: uint32(len(in)), Data: &in[0]}
	var out windows.DataBlob
	var err error
	if protect {
		err = windows.CryptProtectData(&src, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptUnprotectData(&src, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...), nil
}
