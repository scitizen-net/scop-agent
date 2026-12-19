//go:build linux

package main

import (
	"bytes"
	"os/exec"
)

func playCriticalHealthSound() {
	go func() {
		wave := criticalHealthChime()
		// Use an available host sound server, never install a dependency or
		// create a temporary file. Headless hosts stay silent.
		for _, args := range [][]string{{"paplay", "/dev/stdin"}, {"aplay", "-q", "-"}} {
			if _, err := exec.LookPath(args[0]); err != nil {
				continue
			}
			cmd := exec.Command(args[0], args[1:]...)
			cmd.Stdin = bytes.NewReader(wave)
			if cmd.Run() == nil {
				return
			}
		}
	}()
}
