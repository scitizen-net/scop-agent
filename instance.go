package main

import (
	"os"
	"path/filepath"
)

// Lock the same per-user directory that owns the configuration and logs.
// Never delete the lock file: a different process may already own its inode.
func acquireInstance() (*os.File, bool, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil, false, err
	}
	dir = filepath.Join(dir, "SCOPAgent")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return nil, false, err
	}
	return lockInstanceFile(filepath.Join(dir, "instance.lock"))
}
