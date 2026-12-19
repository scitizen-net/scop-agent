//go:build linux

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Wine maps the actual PE file in the game process. Never infer the prefix
// from a launcher command line or search unrelated game installations.
func runningGameProcess() (string, uint32) {
	entries, _ := os.ReadDir("/proc")
	var path string
	var pid uint32
	for _, e := range entries {
		n, err := strconv.ParseUint(e.Name(), 10, 32)
		if err != nil || n == 0 {
			continue
		}
		dir := filepath.Join("/proc", e.Name())
		name, err := os.ReadFile(filepath.Join(dir, "comm"))
		if err != nil || !strings.HasPrefix(strings.ToLower(strings.TrimSpace(string(name))), "starcitizen") {
			continue
		}
		maps, err := os.ReadFile(filepath.Join(dir, "maps"))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(maps), "\n") {
			i := strings.IndexByte(line, '/')
			if i < 0 || !strings.HasSuffix(strings.ToLower(line), "/bin64/starcitizen.exe") {
				continue
			}
			if path != "" && (path != line[i:] || pid != uint32(n)) {
				return "", 0
			}
			path, pid = line[i:], uint32(n)
		}
	}
	return path, pid
}
func clipboardPassphrase() string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, cmd := range [][]string{{"wl-paste", "--no-newline"}, {"xclip", "-selection", "clipboard", "-o"}, {"xsel", "--clipboard", "--output"}} {
		if _, err := exec.LookPath(cmd[0]); err != nil {
			continue
		}
		b, err := exec.CommandContext(ctx, cmd[0], cmd[1:]...).Output()
		if err == nil {
			return string(b)
		}
	}
	return ""
}
