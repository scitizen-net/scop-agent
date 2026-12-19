package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Version checks are advisory only: they never replace a running executable,
// affect pairing, or invalidate a previous protocol version.
func parseAppVersion(value string) ([3]int, bool) {
	var result [3]int
	parts := strings.Split(value, ".")
	if len(parts) != 3 || len(value) > 32 {
		return result, false
	}
	for i, part := range parts {
		if len(part) == 0 || len(part) > 8 {
			return result, false
		}
		for _, c := range part {
			if c < '0' || c > '9' {
				return result, false
			}
		}
		n, err := strconv.Atoi(part)
		if err != nil {
			return result, false
		}
		result[i] = n
	}
	return result, true
}
func newerAppVersion(candidate, current string) bool {
	newer, ok1 := parseAppVersion(candidate)
	older, ok2 := parseAppVersion(current)
	if !ok1 || !ok2 {
		return false
	}
	for i := range newer {
		if newer[i] != older[i] {
			return newer[i] > older[i]
		}
	}
	return false
}
func (a *Application) updateVersion() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.newVersion
}

// The latest GitHub release is the single source of new versions.
const releaseDownload = "https://github.com/scitizen-net/scop-agent/releases/latest/download/"

var releaseAPI = "https://api.github.com/repos/scitizen-net/scop-agent/releases/latest"

func agentFileName() string {
	if runtime.GOOS == "windows" {
		return "SCOPAgent.exe"
	}
	return "SCOPAgent.bin"
}

// updateDownloadURL always points at the newest published file.
func updateDownloadURL() string {
	return releaseDownload + agentFileName()
}

// latestRelease returns the version of the newest release that has a file for this system.
func latestRelease(body []byte) (string, error) {
	var release struct {
		Tag    string `json:"tag_name"`
		Assets []struct {
			Name string `json:"name"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(body, &release); err != nil {
		return "", err
	}
	version := strings.TrimPrefix(release.Tag, "v")
	if _, ok := parseAppVersion(version); !ok {
		return "", fmt.Errorf("invalid release version %q", release.Tag)
	}
	for _, asset := range release.Assets {
		if asset.Name == agentFileName() {
			return version, nil
		}
	}
	return "", nil
}

func (a *Application) checkForUpdates() error {
	req, err := http.NewRequest(http.MethodGet, releaseAPI, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "SCOP-Agent/"+appVersion)
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("latest release: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	available, err := latestRelease(body)
	if err != nil {
		return err
	}
	next := ""
	if newerAppVersion(available, appVersion) {
		next = available
	}
	a.mu.Lock()
	changed := a.newVersion != next
	a.newVersion = next
	a.mu.Unlock()
	if changed {
		if next != "" {
			logLine("update available: " + next)
		} else {
			logLine("update: running companion is current")
		}
		a.update()
	}
	return nil
}
func (a *Application) runUpdateChecks() {
	// Check once on launch, then only twice daily. Network errors are
	// non-fatal and the previous known available version stays visible.
	if err := a.checkForUpdates(); err != nil {
		logLine("version check: " + err.Error())
	}
	ticker := time.NewTicker(12 * time.Hour)
	defer ticker.Stop()
	for range ticker.C {
		if err := a.checkForUpdates(); err != nil {
			logLine("version check: " + err.Error())
		}
	}
}

// The website pages live on the SCOP host; the API address stays in the config.
const (
	siteURL       = "https://scop.scitizen.net"
	agentPagePath = "/agent/"
)

func (a *Application) downloadPageURL() string {
	return siteURL + agentPagePath
}
