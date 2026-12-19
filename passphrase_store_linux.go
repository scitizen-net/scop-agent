//go:build linux

package main

// On Linux the passphrase file is readable only by the current user (0600),
// like the rest of the agent configuration.
func protectSecret(plain []byte) ([]byte, error) { return append([]byte(nil), plain...), nil }

func unprotectSecret(data []byte) ([]byte, error) { return append([]byte(nil), data...), nil }
