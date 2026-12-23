package main

import (
	"bytes"
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// gameProfile holds what the agent reads from the game's own profile: whether
// Game Telemetry and its Actions are on, and the telemetry passphrase the game
// saved. Never copy the profile into logs or site settings.
type gameProfile struct {
	actions      bool
	telemetryOff bool // false also when the profile could not be read
	passphrase   string
}

// profileFile returns the newest default profile of the installation,
// matching folder names case-insensitively (Wine prefixes keep game casing).
func profileFile(root string) string {
	clients := childDir(childDir(root, "user"), "client")
	entries, err := os.ReadDir(clients)
	if clients == "" || err != nil {
		return ""
	}
	best, bestTime := "", time.Time{}
	for _, client := range entries {
		if !client.IsDir() {
			continue
		}
		file := childDir(childDir(filepath.Join(clients, client.Name()), "profiles"), "default")
		if file == "" {
			continue
		}
		file = filepath.Join(file, "attributes.xml")
		info, err := os.Stat(file)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if best == "" || info.ModTime().After(bestTime) {
			best, bestTime = file, info.ModTime()
		}
	}
	return best
}
func childDir(dir, name string) string {
	if dir == "" {
		return ""
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if e.IsDir() && strings.EqualFold(e.Name(), name) {
			return filepath.Join(dir, e.Name())
		}
	}
	return ""
}
func readGameProfile(g gameInstallation) gameProfile {
	if protocolFor(g.Build) != protocolTelemetry || g.Root == "" {
		return gameProfile{}
	}
	path := profileFile(g.Root)
	if path == "" {
		return gameProfile{}
	}
	f, err := os.Open(path)
	if err != nil {
		return gameProfile{}
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1024*1024 {
		return gameProfile{}
	}
	data, err := io.ReadAll(io.LimitReader(f, 1024*1024+1))
	if err != nil {
		return gameProfile{}
	}
	return gameProfile{actions: actionFlags(bytes.NewReader(data)), telemetryOff: telemetryIsOff(bytes.NewReader(data)), passphrase: profilePassphrase(bytes.NewReader(data))}
}
func gameAllowsActions(g gameInstallation) bool { return readGameProfile(g).actions }

// profilePassphrase returns the GameTelemetryPassphrase attribute, or "" when
// it is missing or not a valid passphrase.
func profilePassphrase(r io.Reader) string {
	d := xml.NewDecoder(r)
	depth := 0
	for {
		token, err := d.Token()
		if err != nil {
			return ""
		}
		switch t := token.(type) {
		case xml.StartElement:
			depth++
			if depth != 2 || t.Name.Local != "Attr" {
				continue
			}
			name, value := "", ""
			for _, attr := range t.Attr {
				switch attr.Name.Local {
				case "name":
					name = attr.Value
				case "value":
					value = attr.Value
				}
			}
			if name == "GameTelemetryPassphrase" {
				value = strings.TrimSpace(value)
				if validPassphrase(value) {
					return value
				}
				return ""
			}
		case xml.EndElement:
			depth--
		}
	}
}

// telemetryIsOff reports a complete profile without GameTelemetryEnabled=1.
// A broken or half-written profile says nothing, so it is not "off".
func telemetryIsOff(r io.Reader) bool {
	var profile struct {
		XMLName xml.Name `xml:"Attributes"`
		Attrs   []struct {
			Name  string `xml:"name,attr"`
			Value string `xml:"value,attr"`
		} `xml:"Attr"`
	}
	if xml.NewDecoder(r).Decode(&profile) != nil {
		return false
	}
	for _, attr := range profile.Attrs {
		if attr.Name == "GameTelemetryEnabled" && attr.Value == "1" {
			return false
		}
	}
	return true
}
func actionFlags(r io.Reader) bool {
	d := xml.NewDecoder(r)
	depth, roots := 0, 0
	var telemetry, actions bool
	for {
		token, err := d.Token()
		if err == io.EOF {
			return roots == 1 && depth == 0 && telemetry && actions
		}
		if err != nil {
			return false
		}
		switch t := token.(type) {
		case xml.StartElement:
			depth++
			if depth == 1 {
				roots++
				if t.Name.Local != "Attributes" || roots != 1 {
					return false
				}
			}
			if depth != 2 || t.Name.Local != "Attr" {
				continue
			}
			name, value := "", ""
			for _, attr := range t.Attr {
				switch attr.Name.Local {
				case "name":
					name = attr.Value
				case "value":
					value = attr.Value
				}
			}
			switch name {
			case "GameTelemetryEnabled":
				if telemetry || value != "1" {
					return false
				}
				telemetry = true
			case "GameTelemetryTriggerActions":
				if actions || value != "1" {
					return false
				}
				actions = true
			}
		case xml.EndElement:
			depth--
		}
	}
}
func (a *Application) setGamePermissionLocked(allowed bool) {
	if a.gameActionsAllowed == allowed {
		return
	}
	a.gameActionsAllowed = allowed
	a.gameSince = time.Now()
}
