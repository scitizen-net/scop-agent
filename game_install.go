package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Installation details are determined exclusively from the RUNNING game's
// executable path. The launcher, registry, disk scans and guessed paths are not
// consulted. The manifest is read only inside that exact installation.
type gameInstallation struct {
	PID        uint32
	Executable string
	Root       string
	Channel    string
	Version    string
	Build      string
	Major      int
}

func inspectRunningInstallation(executable string) (gameInstallation, error) {
	var result gameInstallation
	if !strings.EqualFold(filepath.Base(executable), "StarCitizen.exe") ||
		!strings.EqualFold(filepath.Base(filepath.Dir(executable)), "Bin64") {
		return result, errors.New("unexpected Star Citizen process path")
	}
	root := filepath.Dir(filepath.Dir(executable))
	channel := strings.ToUpper(filepath.Base(root))
	// The channel folder is an explicit RSI installation component, not a
	// guessed release inferred from the file name.
	if channel == "" || channel == "." || len(channel) > 32 || !regexp.MustCompile(`^[A-Z][A-Z0-9_-]*$`).MatchString(channel) {
		channel = ""
	}
	raw, err := os.ReadFile(filepath.Join(root, "build_manifest.id"))
	if err != nil {
		return result, fmt.Errorf("read build_manifest.id: %w", err)
	}
	if len(raw) == 0 || len(raw) > 64*1024 || !utf8.Valid(raw) {
		return result, errors.New("invalid build manifest")
	}
	var manifest struct {
		Data struct {
			Version              string
			RequestedP4ChangeNum json.RawMessage
		}
	}
	if json.Unmarshal(raw, &manifest) != nil {
		return result, errors.New("invalid build manifest JSON")
	}
	build := string(manifest.Data.RequestedP4ChangeNum)
	if strings.HasPrefix(build, "\"") {
		if json.Unmarshal(manifest.Data.RequestedP4ChangeNum, &build) != nil {
			build = ""
		}
	}
	if !buildPattern.MatchString(build) {
		build = ""
	}
	version := manifest.Data.Version
	if !regexp.MustCompile(`^[0-9]{1,2}(?:\.[0-9]{1,9}){1,4}$`).MatchString(version) {
		version = ""
	}
	majorStr, _, _ := strings.Cut(version, ".")
	major, _ := strconv.Atoi(majorStr)
	return gameInstallation{Executable: executable, Root: root, Channel: channel, Version: version, Build: build, Major: major}, nil
}

// The public patch number (for example 4.10.3) is not present in
// build_manifest.id. Instead display only confirmed details of the RUNNING
// installation: Data.Version's major/minor, its channel folder, and the
// exact Data.RequestedP4ChangeNum changelist. No launcher, lookup table or
// other game installation is consulted.
func (a *Application) gameVersionLabel() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	install := a.gameInstall
	if install.Version == "" || install.Channel == "" {
		return ""
	}
	major, remainder, ok := strings.Cut(install.Version, ".")
	if !ok {
		return ""
	}
	minor, _, _ := strings.Cut(remainder, ".")
	label := major + "." + minor + "-" + strings.ToLower(install.Channel)
	if regexp.MustCompile(`^[0-9]{6,12}$`).MatchString(install.Build) {
		label += "." + install.Build
	}
	return "Star Citizen " + label
}

type gameProtocol uint8

const (
	protocolUnknown gameProtocol = iota
	protocolTelemetry
)

// First build with the official Game Telemetry service (Alpha 5.0).
const minimumBuild = 13461600

var buildPattern = regexp.MustCompile("^[1-9][0-9]{0,19}$")
var errNoSession = errors.New("game session unavailable")
var errPassphrase = errors.New("game telemetry authentication failed")

func protocolFor(build string) gameProtocol {
	if !buildPattern.MatchString(build) {
		return protocolUnknown
	}
	n, err := strconv.ParseUint(build, 10, 64)
	if err != nil {
		return protocolUnknown
	}
	if n >= minimumBuild {
		return protocolTelemetry
	}
	return protocolUnknown
}
func (a *Application) gameSupportsActionCatalog() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return protocolFor(a.gameInstall.Build) == protocolTelemetry
}

type gameSession struct {
	ctx        context.Context
	cancel     context.CancelFunc
	protocol   gameProtocol
	messages   messageSchema
	passphrase string // saved locally by passphrase_store.go, never part of AppConfig
	install    gameInstallation
}

func validPassphrase(s string) bool {
	if len(s) == 0 || len(s) > 128 || s[0] == ' ' || s[len(s)-1] == ' ' {
		return false
	}
	for i := range s {
		if s[i] < 32 || s[i] > 126 {
			return false
		}
	}
	return true
}
func detectedInstall() gameInstallation {
	path, pid := runningGameProcess()
	if path == "" {
		return gameInstallation{}
	}
	g, err := inspectRunningInstallation(path)
	if err != nil {
		g = gameInstallation{Executable: path}
	}
	g.PID = pid
	return g
}
func (s *gameSession) dial() (net.Conn, func(), error) {
	if s == nil || s.protocol == protocolUnknown || s.ctx.Err() != nil || s.install != detectedInstall() {
		return nil, nil, errNoSession
	}
	if s.protocol == protocolTelemetry && !validPassphrase(s.passphrase) {
		return nil, nil, errPassphrase
	}
	d := net.Dialer{Timeout: 3 * time.Second, KeepAlive: 15 * time.Second}
	c, err := d.DialContext(s.ctx, "tcp", grpcPort)
	if err != nil {
		return nil, nil, err
	}
	stop := context.AfterFunc(s.ctx, func() { c.Close() })
	return c, func() { stop(); c.Close() }, nil
}
func (a *Application) replaceSessionLocked(g gameInstallation, pass string) {
	if a.session != nil {
		a.session.cancel()
	}
	a.session = nil
	a.gameInstall = g
	a.gameActionsAllowed = false
	a.resetConnectionLocked(false)
	a.lastShipClass = ""
	a.authRejected = false
	a.capabilities = CapabilityReport{}
	a.capabilityRevision++
	a.discoveryFields = nil
	a.discoveryEnums = nil
	a.capabilityNotified = false
	a.capabilityRetryAfter = time.Time{}
	a.capabilityLastAttempt = time.Time{}
	proto := protocolFor(g.Build)
	if proto == protocolUnknown {
		return
	}
	if !validPassphrase(pass) {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.session = &gameSession{ctx, cancel, proto, telemetryMessages, pass, g}
}
func (a *Application) runGameDetection() {
	for {
		g := detectedInstall()
		profile := readGameProfile(g)
		allowed := profile.actions
		a.mu.Lock()
		changed := a.gameInstall != g
		pass := a.effectivePassphraseLocked(profile.passphrase)
		if changed {
			a.replaceSessionLocked(g, pass)
		} else if pass != "" && (a.session == nil || a.session.passphrase != pass) {
			// The game wrote a new passphrase to its profile, or a rejected one was replaced.
			a.replaceSessionLocked(g, pass)
			changed = true
		}
		permissionChanged := allowed != a.gameActionsAllowed
		a.setGamePermissionLocked(allowed)
		a.telemetryHint.observeGameLocked(g.Executable != "", profile.telemetryOff)
		a.mu.Unlock()
		if permissionChanged && !changed {
			a.update()
		}
		if changed {
			a.update()
			if g.Executable != "" {
				logLine(fmt.Sprintf("game detected: channel=%s version=%s build=%s", g.Channel, g.Version, g.Build))
				if protocolFor(g.Build) == protocolUnknown {
					logLine("game: unknown or unsupported build; telemetry disabled")
				} else if profile.passphrase == "" {
					logLine("game: no passphrase in the game profile yet; enable Game Telemetry in Options")
				}
			}
		}
		time.Sleep(time.Second)
	}
}

// A pasted passphrase wins until the game rejects it; otherwise the agent
// uses the passphrase the game saved in its profile. A rejected passphrase is
// not retried until it changes.
func (a *Application) effectivePassphraseLocked(profile string) string {
	if validPassphrase(a.gamePassphrase) && a.gamePassphrase != a.rejectedPassphrase {
		return a.gamePassphrase
	}
	if validPassphrase(profile) && profile != a.rejectedPassphrase {
		return profile
	}
	return ""
}
func (a *Application) pastePassphrase() {
	a.mu.RLock()
	g := a.gameInstall
	a.mu.RUnlock()
	if protocolFor(g.Build) != protocolTelemetry {
		return
	}
	pass := clipboardPassphrase()
	if !validPassphrase(pass) {
		showError("SCOP Agent", a.tr("invalid_pass"))
		return
	}
	a.mu.Lock()
	a.gamePassphrase = pass
	a.rejectedPassphrase = ""
	if a.gameInstall == g {
		a.replaceSessionLocked(g, pass)
	}
	a.mu.Unlock()
	a.storePassphrase(pass)
	a.update()
}
func (a *Application) telemetryLabel() string {
	a.mu.RLock()
	g, s, rejected, online, checked := a.gameInstall, a.session, a.authRejected, a.gameConnected, a.discoveryActionsProbed
	a.mu.RUnlock()
	if g.Executable == "" {
		return ""
	}
	if protocolFor(g.Build) == protocolUnknown {
		return a.tr("unknown_build")
	}
	if rejected {
		return a.tr("wrong_pass")
	}
	if s == nil {
		return a.tr("need_pass")
	}
	if !online {
		return a.tr("waiting_game")
	}
	if s.protocol == protocolTelemetry && (!checked || !a.actionsReady()) {
		return a.tr("no_catalog")
	}
	return a.tr("game_ready")
}
