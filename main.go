package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type GameStatus string

const (
	gameOffline        GameStatus = "offline"
	gameMainMenu       GameStatus = "main_menu"
	gameInGame         GameStatus = "in_game"
	gameFrameFreshness            = 5 * time.Second
)

type rawPart struct {
	data []byte
	at   time.Time
}

type Application struct {
	connectionDebug    atomic.Bool
	mu                 sync.RWMutex
	saveMu             sync.Mutex
	gameCommandMu      sync.Mutex
	lastGameCommandAt  time.Time             // protected by gameCommandMu
	p2pCommands        p2pCommandReplayGuard // protected by gameCommandMu
	p2p                *p2pManager
	config             AppConfig
	metrics            map[string]interface{}
	metricAt           map[string]time.Time
	sampleAt           time.Time
	gameConnected      bool
	gameActionsAllowed bool
	httpConnections    int
	gameInstall        gameInstallation
	session            *gameSession
	gameState          uint64
	availableActions   map[string]bool
	authRejected       bool
	gamePassphrase     string // last pasted passphrase, saved locally
	rejectedPassphrase string // last passphrase the game refused; not retried
	scopedTelemetry    bool
	gameSince          time.Time

	lastShipClass              string
	capabilities               CapabilityReport
	capabilityRevision         uint64
	capabilityUploadedRevision uint64
	capabilityUploadedToken    string
	capabilityLastAttempt      time.Time
	capabilityRetryAfter       time.Time
	capabilityNotified         bool
	discoveryActionsProbed     bool
	discoveryFields            map[string]bool
	discoveryEnums             map[string]bool
	diagLatest                 map[string]diagnosticValue
	gameFrameAt                time.Time
	rawParts                   map[int]rawPart
	weapons                    []WeaponTelemetry
	weaponsAt                  time.Time
	countermeasures            []CountermeasureTelemetry
	countermeasuresAt          time.Time
	events                     []GameEventTelemetry
	shieldFaces                []float64
	shieldFacesAt              time.Time
	collectionIssue            string
	eventQueue                 *EventQueue
	eventQueueID               string
	renderTick                 time.Time
	overlayFX                  overlayEffects
	lastErr                    string
	catalogIssue               string
	pairing                    bool
	notify                     func()
	client                     *http.Client
	configPath                 string
	launchID                   string
	languageChoice             string
	dataSharing                dataSharingState
	language                   string
	newVersion                 string
	telemetryHint              telemetryHintState
	activeHotkey               string // the overlay key while the desktop grants it
}

func defaultSettings() Settings {
	return Settings{Position: "top-right", Layout: "stacked", Theme: "classic", AutoFallbackTheme: "classic", TileBorders: true, BackgroundOpacity: 50, OverlayHotkey: defaultOverlayHotkey, TilePositions: map[string]TilePoint{}, RemoteMFD: true, WebRTC: true, TelemetrySync: true, Revision: 1, Catalog: defaultCatalog(), Overlay: map[string]bool{
		"uec_balance": true, "health": true, "hunger": true, "thirst": true,
		"body_temperature": true, "external_temperature": true, "breathable_atmosphere": true,
		"ship_class": true, "hydrogen_fuel": true, "speed": true, "boost": true,
	}}
}
func newApp() *Application {
	dir, err := os.UserConfigDir()
	if err != nil {
		showError("SCOP Agent", "Could not locate the user configuration directory: "+err.Error())
		return nil
	}
	folder := filepath.Join(dir, "SCOPAgent")
	if err := os.MkdirAll(folder, 0700); err != nil {
		showError("SCOP Agent", "Could not create the user configuration directory: "+err.Error())
		return nil
	}
	a := &Application{configPath: filepath.Join(folder, "config.json"), client: &http.Client{Timeout: 7 * time.Second}, metrics: map[string]interface{}{}, metricAt: map[string]time.Time{}}
	// A fresh process identifier lets the website count actual launches exactly
	// once, even though the authenticated presence heartbeat repeats every 5s.
	var launch [16]byte
	if _, err := rand.Read(launch[:]); err == nil {
		a.launchID = hex.EncodeToString(launch[:])
	} else {
		logLine("startup: launch accounting unavailable: " + err.Error())
	}
	logLine("startup: configuration directory " + folder)
	a.config = AppConfig{Server: "https://scitizen.net", Settings: defaultSettings()}
	if data, err := os.ReadFile(a.configPath); err == nil {
		var saved AppConfig
		if json.Unmarshal(data, &saved) == nil && saved.Server != "" && strings.HasPrefix(saved.Server, "https://") {
			// Only connection details survive a restart. Until WordPress actually
			// responds in this run, the native overlay always has its own known
			// set of rows and order, not stale or incomplete remote preferences.
			a.config.Server = saved.Server
			a.config.Token = saved.Token
			logLine(fmt.Sprintf("startup: cached connection loaded paired=%t; local overlay defaults active until settings sync", saved.Token != ""))
		}
	}
	a.loadLanguage()
	a.loadDataSharing()
	a.loadTelemetryHint()
	a.loadCachedSchema()
	a.gamePassphrase = a.loadPassphrase()
	logLine(fmt.Sprintf("startup: saved game passphrase=%t", a.gamePassphrase != ""))
	if userID := tokenUserID(a.config.Token); userID > 0 {
		a.bindEventOutbox(userID)
	}
	logLine(fmt.Sprintf("startup: configuration ready revision=%d paired=%t", a.config.Settings.Revision, a.config.Token != ""))
	return a
}
func (a *Application) save() {
	a.saveMu.Lock()
	defer a.saveMu.Unlock()
	a.mu.RLock()
	data, e := json.MarshalIndent(a.config, "", "  ")
	a.mu.RUnlock()
	if e != nil {
		logLine("config save: JSON encoding failed: " + e.Error())
		return
	}
	tmp := a.configPath + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		logLine("config save: temporary write failed: " + err.Error())
		return
	}
	if err := os.Rename(tmp, a.configPath); err != nil {
		logLine("config save: rename failed: " + err.Error())
		return
	}
	logLine("config save: completed")
}
func (a *Application) update() {
	a.mu.RLock()
	notify := a.notify
	a.mu.RUnlock()
	if notify != nil {
		notify()
	}
}
func (a *Application) getConfig() AppConfig { a.mu.RLock(); defer a.mu.RUnlock(); return a.config }
func (a *Application) gameStatusLocked(now time.Time) GameStatus {
	if !a.gameConnected {
		return gameOffline
	}
	if a.session != nil && a.session.protocol == protocolTelemetry && a.gameState != 3 {
		return gameMainMenu
	}
	if !a.gameFrameAt.IsZero() && now.Sub(a.gameFrameAt) < gameFrameFreshness {
		return gameInGame
	}
	return gameMainMenu
}
func (a *Application) gameStatus() GameStatus {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.gameStatusLocked(time.Now())
}
func (a *Application) setGameConnected(connected bool) {
	a.mu.Lock()
	a.resetConnectionLocked(connected)
	a.mu.Unlock()
	a.update()
}
func (a *Application) resetConnectionLocked(connected bool) {
	a.availableActions = nil
	a.gameState = 0
	a.gameSince = time.Now()
	a.gameConnected = connected
	a.gameFrameAt = time.Time{}
	a.sampleAt = time.Time{}
	a.metrics = make(map[string]interface{})
	a.metricAt = make(map[string]time.Time)
	a.overlayFX = overlayEffects{}
	a.rawParts = nil
	a.diagLatest = nil
	a.weapons, a.countermeasures, a.events, a.shieldFaces = nil, nil, nil, nil
	a.weaponsAt, a.countermeasuresAt, a.shieldFacesAt = time.Time{}, time.Time{}, time.Time{}
	a.collectionIssue = ""
	if !connected {
		// Retain discoveries across a disconnect so the site can still receive
		// them; re-check actions against the next game process on reconnect.
		a.discoveryActionsProbed = false
	}
	a.renderTick = time.Time{}
}
func (a *Application) recordGameFrame(metrics map[string]interface{}) {
	a.mu.Lock()
	now := time.Now()
	a.gameFrameAt = now
	beep := false
	if len(metrics) != 0 {
		observeGunfire(metrics, now)
		beep = a.observeOverlayEffectsLocked(metrics, now)
		for key, val := range metrics {
			a.metrics[key] = val
			a.metricAt[key] = now
		}
		for key, previous := range a.metricAt {
			if now.Sub(previous) > gameFrameFreshness {
				delete(a.metricAt, key)
				delete(a.metrics, key)
			}
		}
		a.sampleAt = now
	}
	a.mu.Unlock()
	if beep {
		playCriticalHealthSound()
	}
	a.update()
}
func (a *Application) renderSnapshot() (Settings, map[string]interface{}, GameStatus, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	selected := a.config.Settings
	state := make(map[string]interface{}, len(a.metrics))
	for key, value := range a.metrics {
		state[key] = value
	}
	now := time.Now()
	if len(selected.DiagnosticOverlay) > 0 {
		selected.Catalog = append([]MetricSpec(nil), selected.Catalog...)
		selected.Overlay = make(map[string]bool, len(selected.Overlay)+len(selected.DiagnosticOverlay))
		for key, val := range a.config.Settings.Overlay {
			selected.Overlay[key] = val
		}
		for path := range selected.DiagnosticOverlay {
			spec := diagnosticOverlaySpec(path)
			selected.Catalog = append(selected.Catalog, spec)
			selected.Overlay[spec.Key] = true
			if entry, ok := a.diagLatest[path]; ok && now.Sub(entry.At) < 5*time.Second {
				state[spec.Key] = entry.Value
			}
		}
	}
	status := a.gameStatusLocked(now)
	return selected, state, status, status == gameInGame && !a.sampleAt.IsZero() && now.Sub(a.sampleAt) < gameFrameFreshness
}
func (a *Application) request(method, path string, request interface{}, withToken bool, capturedToken ...string) (map[string]json.RawMessage, int, error) {
	cfg := a.getConfig()
	if len(capturedToken) != 0 {
		cfg.Token = capturedToken[0]
	}
	var body io.Reader
	if request != nil {
		data, e := json.Marshal(request)
		if e != nil {
			return nil, 0, e
		}
		body = bytes.NewReader(data)
	}
	req, e := http.NewRequest(method, cfg.Server+path, body)
	if e != nil {
		return nil, 0, e
	}
	req.Header.Set("Accept", "application/json")
	if request != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if withToken {
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
	}
	quiet := path == "/wp-json/sccnc/v1/copilot/telemetry" || path == "/wp-json/sccnc/v1/copilot/p2p-next"
	// Routine successful polling is useful only during connection debugging.
	if !a.connectionDebug.Load() {
		switch strings.SplitN(path, "?", 2)[0] {
		case "/wp-json/sccnc/v1/copilot/settings", "/wp-json/sccnc/v1/copilot/presence", "/wp-json/sccnc/v1/copilot/command-next", "/wp-json/sccnc/v1/copilot/orders":
			quiet = true
		}
	}
	if !quiet {
		logLine(fmt.Sprintf("HTTP %s %s: started", method, path))
	}
	start := time.Now()
	resp, e := a.client.Do(req)
	if e != nil {
		logLine(fmt.Sprintf("HTTP %s %s: failed after %s: %v", method, path, time.Since(start).Round(time.Millisecond), e))
		return nil, 0, e
	}
	if !quiet || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		logLine(fmt.Sprintf("HTTP %s %s: status=%d elapsed=%s", method, path, resp.StatusCode, time.Since(start).Round(time.Millisecond)))
	}
	defer resp.Body.Close()
	if resp.StatusCode == 204 {
		return nil, resp.StatusCode, nil
	}
	responseLimit := int64(32 * 1024)
	if strings.SplitN(path, "?", 2)[0] == "/wp-json/sccnc/v1/copilot/settings" {
		responseLimit = 256 * 1024 // catalog plus, once per version, the field-name schema
	}
	data, e := io.ReadAll(io.LimitReader(resp.Body, responseLimit+1))
	if int64(len(data)) > responseLimit {
		return nil, resp.StatusCode, errors.New("website response exceeds limit")
	}
	if e != nil {
		return nil, resp.StatusCode, e
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var detail struct {
			Code string `json:"code"`
		}
		if json.Unmarshal(data, &detail) == nil && detail.Code != "" {
			logLine(fmt.Sprintf("HTTP %s %s: website error code=%s", method, path, detail.Code))
		}
		return nil, resp.StatusCode, fmt.Errorf("site response %d", resp.StatusCode)
	}
	var result map[string]json.RawMessage
	if e = json.Unmarshal(data, &result); e != nil {
		return nil, resp.StatusCode, e
	}
	return result, resp.StatusCode, nil
}
func (a *Application) fetchSettings() error {
	// The site sends the field-name schema only when this version is outdated.
	result, status, err := a.request("GET", "/wp-json/sccnc/v1/copilot/settings?schema="+url.QueryEscape(currentSchema().version), nil, true)
	if status == 401 {
		a.revoke()
	}
	if err != nil {
		return err
	}
	var cfg Settings
	if e := json.Unmarshal(must(result, "position", "layout", "theme", "auto_fallback_theme", "tile_borders", "tile_positions", "overlay", "remote_mfd", "revision", "catalog", "background_opacity", "overlay_hotkey", "diagnostic_overlay", "diagnostic_mfd", "webrtc", "telemetry_sync"), &cfg); e != nil {
		return e
	}
	// Field names from the official proto, served by the site. On any
	// problem the last good schema (or the built-in one) stays active.
	if err := a.applyRemoteSchema(result["telemetry_schema"], true); err != nil {
		logLine("telemetry schema: " + err.Error())
	}
	var connectionDebug bool
	_ = json.Unmarshal(result["connection_debug"], &connectionDebug)
	a.connectionDebug.Store(connectionDebug)
	// Only a website advertising the new transport may enable it. Earlier
	// websites remain HTTPS-only without changes to their contracts.
	if _, ok := result["webrtc"]; !ok {
		cfg.WebRTC = false
	}
	if _, ok := result["telemetry_sync"]; !ok {
		cfg.TelemetrySync = true
	}
	var counts struct {
		HTTPS int `json:"https"`
		P2P   int `json:"p2p"`
	}
	if len(result["connections"]) != 0 {
		_ = json.Unmarshal(result["connections"], &counts)
	}
	// Servers prior to the opacity setting omit the field; zero remains a
	// valid explicit preference on updated servers.
	if _, hasOpacity := result["background_opacity"]; !hasOpacity {
		cfg.BackgroundOpacity = 50
	} else if cfg.BackgroundOpacity < 0 || cfg.BackgroundOpacity > 100 {
		return errors.New("invalid background opacity")
	}
	// An empty value is the player's choice to have no key; a site that does
	// not know the setting omits it.
	if _, ok := result["overlay_hotkey"]; !ok {
		cfg.OverlayHotkey = defaultOverlayHotkey
	} else if _, ok := parseHotkey(cfg.OverlayHotkey); !ok {
		cfg.OverlayHotkey = ""
	}
	// Older site versions do not send these new preferences.
	if _, ok := result["tile_borders"]; !ok {
		cfg.TileBorders = true
	}
	if _, ok := result["auto_fallback_theme"]; !ok {
		cfg.AutoFallbackTheme = "classic"
	}
	if cfg.AutoFallbackTheme == "" {
		cfg.AutoFallbackTheme = "classic"
	}
	if !validTheme(cfg.AutoFallbackTheme) || cfg.AutoFallbackTheme == "auto" {
		return errors.New("invalid auto theme fallback")
	}
	if cfg.Overlay == nil || !validPosition(cfg.Position) {
		return errors.New("settings missing or invalid position")
	}
	if cfg.Layout == "" {
		cfg.Layout = "stacked"
	}
	if cfg.Theme == "" {
		cfg.Theme = "classic"
	}
	if !validLayout(cfg.Layout) || !validTheme(cfg.Theme) {
		return errors.New("invalid overlay layout or theme")
	}
	if cfg.TilePositions == nil {
		cfg.TilePositions = map[string]TilePoint{}
	}
	if !validDiagnosticSelections(cfg.DiagnosticOverlay) || !validDiagnosticSelections(cfg.DiagnosticMFD) {
		return errors.New("invalid diagnostic selections")
	}
	// An invalid/mismatched website metric catalog must not prevent the
	// user's position, metric visibility, and remote MFD settings syncing.
	// Retain the most recent valid catalog (or verified built-in defaults).
	catalogErr := catalogValidationError(cfg.Catalog)
	a.mu.Lock()
	oldIssue := a.catalogIssue
	if catalogErr != nil {
		a.catalogIssue = catalogErr.Error()
		cfg.Catalog = a.config.Settings.Catalog
	} else {
		a.catalogIssue = ""
	}
	for key, pos := range cfg.TilePositions {
		if !validTilePoint(pos) || !tileKeyAllowed(cfg, key) {
			delete(cfg.TilePositions, key)
		}
	}
	var siteUser int
	if json.Unmarshal(result["user_id"], &siteUser) != nil || siteUser <= 0 {
		siteUser = 0
	}
	a.scopedTelemetry = string(result["scoped_telemetry"]) == "true"
	a.httpConnections = counts.HTTPS
	if siteUser > 0 && siteUser == tokenUserID(a.config.Token) {
		a.bindEventOutbox(siteUser)
	} else {
		a.eventQueue = nil
		a.eventQueueID = ""
	}
	previousWebRTC := a.config.Settings.WebRTC
	previousRemoteMFD := a.config.Settings.RemoteMFD
	// Drop locally spooled events when the account opts out; otherwise old
	// events could be uploaded later when synchronization is re-enabled.
	eventOutbox := a.eventQueue
	changed := !reflect.DeepEqual(a.config.Settings, cfg)
	if changed {
		a.config.Settings = cfg
	}
	a.mu.Unlock()

	if catalogErr != nil && catalogErr.Error() != oldIssue {
		logLine("settings: rejected website metric catalog (keeping last valid): " + catalogErr.Error())
	} else if catalogErr == nil && oldIssue != "" {
		logLine("settings: website metric catalog recovered")
	}
	if (previousWebRTC && !cfg.WebRTC) || (previousRemoteMFD && !cfg.RemoteMFD) {
		a.closeP2P()
	}
	if !cfg.TelemetrySync && eventOutbox != nil {
		if err := eventOutbox.dropPending(); err != nil {
			logLine("telemetry privacy: discard pending events: " + err.Error())
		}
	}
	if changed {
		logLine(fmt.Sprintf("settings: received revision=%d position=%s remote_mfd=%t", cfg.Revision, cfg.Position, cfg.RemoteMFD))
		a.save()
		a.update()
	}
	return nil
}

// Reconstruct full JSON from decoded object while retaining explicit field types.
func must(m map[string]json.RawMessage, keys ...string) []byte {
	out := make(map[string]json.RawMessage)
	for _, key := range keys {
		out[key] = m[key]
	}
	raw, _ := json.Marshal(out)
	return raw
}
func (a *Application) revoke() {
	a.connectionDebug.Store(false)
	logLine("authorization: website rejected stored session; reconnecting with browser")
	a.mu.Lock()
	a.config.Token = ""
	a.eventQueue = nil
	a.eventQueueID = ""
	a.scopedTelemetry = false
	a.gameSince = time.Now()
	a.mu.Unlock()
	a.save()
	a.closeP2P()
	a.update()
	go runWorker("pairing", a.beginPairing)
}

// A top-level browser navigation to localhost avoids browser local-network
// fetch permissions while preserving the authenticated website session.
// The browser generates a temporary state, and only the running desktop can
// return its challenge to that same browser tab. Neither side copies cookies.
func newChallengeHandler(origin, port, challenge string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/handshake", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		logLine("pairing callback: browser reached local application")
		state := r.URL.Query().Get("state")
		if len(state) != 32 || !isHex(state) {
			logLine("pairing callback: browser state invalid")
			http.Error(w, "invalid state", http.StatusBadRequest)
			return
		}
		logLine("pairing callback: browser state validated; returning to the authorized website")
		u := origin + agentPagePath + "?sccnc_copilot_port=" + port +
			"&sccnc_copilot_challenge=" + challenge + "&sccnc_copilot_state=" + state
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		http.Redirect(w, r, u, http.StatusSeeOther)
	})
	return mux
}

func isHex(s string) bool {
	_, err := hex.DecodeString(s)
	return err == nil
}

// The default browser already owns the WordPress session. A short-lived localhost
// challenge confirms that the browser is paired with *this* running process,
// without displaying a second approval step or extracting browser cookies.
func (a *Application) beginPairing() {
	a.mu.Lock()
	if a.pairing || a.config.Token != "" {
		logLine(fmt.Sprintf("pairing: ignored duplicate request; in_progress=%t paired=%t", a.pairing, a.config.Token != ""))
		a.mu.Unlock()
		return
	}
	if !a.dataSharing.Share {
		logLine("pairing: skipped; game data sharing is off")
		a.mu.Unlock()
		return
	}
	a.pairing = true
	a.mu.Unlock()
	defer func() { a.mu.Lock(); a.pairing = false; a.mu.Unlock() }()

	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		logLine("pairing: random challenge unavailable")
		return
	}
	sum := sha256.Sum256(secret)
	challenge := hex.EncodeToString(sum[:])
	secretHex := hex.EncodeToString(secret)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		logLine("pairing: local listener unavailable: " + err.Error())
		return
	}
	defer func() {
		_ = listener.Close()
		logLine("pairing: local handshake listener closed")
	}()
	port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	logLine("pairing: local handshake listener started on 127.0.0.1:" + port)
	origin := siteURL
	mux := newChallengeHandler(origin, port, challenge)
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 3 * time.Second}
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logLine("pairing: " + err.Error())
		}
	}()
	defer server.Close()

	url := origin + agentPagePath + "?sccnc_copilot_port=" + port
	logLine("pairing: opening the SCOP Agent page using existing browser session")
	openBrowser(url)

	deadline := time.Now().Add(5 * time.Minute)
	for time.Now().Before(deadline) {
		if a.getConfig().Token != "" {
			logLine("pairing: already authenticated; ending session handoff")
			return
		}
		out, _, err := a.request("POST", "/wp-json/sccnc/v1/copilot/poll", map[string]string{"secret": secretHex}, false)
		if err != nil {
			logLine("pairing poll: " + err.Error())
		}
		if err == nil {
			var token string
			if json.Unmarshal(out["token"], &token) == nil && token != "" {
				a.mu.Lock()
				a.config.Token = token
				if userID := tokenUserID(token); userID > 0 {
					a.bindEventOutbox(userID)
				}
				a.mu.Unlock()
				a.save()
				logLine("pairing success: browser session authorized")
				if err := a.fetchSettings(); err != nil {
					logLine("settings: " + err.Error())
				}
				a.update()
				return
			}
			logLine("pairing poll: waiting for browser session handoff")
		}
		time.Sleep(2 * time.Second)
	}
	logLine("pairing timeout: authorization not completed; local overlay remains available")
}
func (a *Application) runGame() {
	for {
		a.mu.RLock()
		session := a.session
		a.mu.RUnlock()
		if session == nil {
			time.Sleep(300 * time.Millisecond)
			continue
		}
		c, closeConn, err := session.dial()
		if err != nil {
			time.Sleep(2 * time.Second)
			continue
		}
		var frames, decoded int
		var firstFrame, firstDecoded bool
		lastSummary := time.Now()
		// Per game connection: contract details arrive once per revision.
		var contracts contractCache
		err = consumeStream(c, session.passphrase, func() {
			a.mu.Lock()
			if session == a.session {
				a.resetConnectionLocked(true)
			}
			a.mu.Unlock()
			a.update()
		}, func(frame []byte) {
			frames++
			frame = contracts.apply(frame)
			a.mu.RLock()
			catalog := a.config.Settings.Catalog
			a.mu.RUnlock()
			metrics := currentMessages().decodeMetrics(frame, catalog)
			// Detect new protobuf tags and enum values without relying on the MFD.
			a.observeCapabilities(frame, session)
			a.mu.RLock()
			selectedFields := a.config.Settings.DiagnosticOverlay
			a.mu.RUnlock()
			var chosenEntries []DiagnosticEntry
			if len(selectedFields) != 0 {
				parsed := currentMessages().snapshot(frame)
				if parsed.Error == "" {
					for _, entry := range parsed.Entries {
						if selectedFields[entry.Path] && entry.Kind != "unknown" && entry.Kind != "object" {
							chosenEntries = append(chosenEntries, entry)
						}
					}
				}
			}
			if !firstFrame {
				logLine(fmt.Sprintf("game frame: first protobuf message size=%d bytes decoded_metrics=%d", len(frame), len(metrics)))

				firstFrame = true
			}
			if len(metrics) > 0 {
				decoded++
				if !firstDecoded {
					keys := make([]string, 0, len(metrics))
					for key := range metrics {
						keys = append(keys, key)
					}
					// Diagnostic once per game session, not every frame.
					logLine("telemetry decoded: " + strings.Join(keys, ", "))
					firstDecoded = true
				}
			}
			now := time.Now()
			a.mu.Lock()
			if a.session != session {
				a.mu.Unlock()
				return
			}
			if session.protocol == protocolTelemetry {
				if state, ok := path(frame, 9, 1); ok && state.typ == 0 {
					if state.u != a.gameState && a.gameState == 3 {
						a.resetConnectionLocked(true)
						a.discoveryActionsProbed = false
					}
					a.gameState = state.u
				}
			}
			beep := a.observeOverlayEffectsLocked(metrics, now)
			for key, val := range metrics {
				a.metrics[key] = val
				a.metricAt[key] = now
			}
			if shipClass, ok := metrics["ship_class"].(string); ok && shipClass != "" {
				a.lastShipClass = shipClass
			}
			if len(selectedFields) != 0 {
				if a.diagLatest == nil {
					a.diagLatest = make(map[string]diagnosticValue)
				}
				for _, entry := range chosenEntries {
					if selectedFields[entry.Path] {
						a.diagLatest[entry.Path] = diagnosticValue{Value: convertDiagnosticOverlayValue(entry), At: now}
					}
				}
			}
			for field, entry := range a.diagLatest {
				if now.Sub(entry.At) >= 5*time.Second || !selectedFields[field] {
					delete(a.diagLatest, field)
				}
			}
			for key, last := range a.metricAt {
				if now.Sub(last) > 5*time.Second {
					delete(a.metricAt, key)
					delete(a.metrics, key)
				}
			}
			a.recordCollections(frame, now)
			// Retain the entire wire message: unknown/new proto fields are not
			// discarded just because there is no UI control for them yet.
			if a.rawParts == nil {
				a.rawParts = make(map[int]rawPart)
			}
			if parts, ok := splitTopLevel(frame); ok {
				for tag, part := range parts {
					a.rawParts[tag] = rawPart{data: append([]byte(nil), part...), at: now}
				}
			}
			for tag, part := range a.rawParts {
				if now.Sub(part.at) > 5*time.Second {
					delete(a.rawParts, tag)
				}
			}
			a.gameFrameAt = now
			a.sampleAt = now
			refresh := now.Sub(a.renderTick) >= 250*time.Millisecond
			if refresh {
				a.renderTick = now
			}
			a.mu.Unlock()
			if beep {
				playCriticalHealthSound()
			}
			if refresh {
				a.update()
			}
			if time.Since(lastSummary) >= 60*time.Second {
				logLine(fmt.Sprintf("telemetry summary: protobuf_frames=%d with_metrics=%d last_frame_bytes=%d", frames, decoded, len(frame)))
				frames, decoded = 0, 0
				lastSummary = time.Now()
			}
		})
		closeConn()
		a.mu.Lock()
		if a.session == session {
			a.resetConnectionLocked(false)
			if errors.Is(err, errPassphrase) {
				a.rejectedPassphrase = session.passphrase
				a.replaceSessionLocked(a.gameInstall, "")
				a.authRejected = true
			}
		}
		a.mu.Unlock()
		a.update()
		logLine("game: telemetry stream ended")
		time.Sleep(3 * time.Second)
	}
}
func (a *Application) runSync() {
	settingsTicker := time.NewTicker(3 * time.Second)
	defer settingsTicker.Stop()
	uploadTicker := time.NewTicker(2 * time.Second)
	defer uploadTicker.Stop()
	lastUploaded := time.Time{}
	lastHeartbeat := time.Time{}
	lastPresenceSent := time.Time{}
	lastPresenceAttempt := time.Time{}
	lastPresenceStatus := GameStatus("")
	lastPresenceCommands := false
	var lastPresenceGame gameInstallation
	lastUploadState := ""
	lastInvalidUploadFields := map[string]string{}
	recordUploadState := func(state string) {
		if state != lastUploadState {
			logLine("website upload state: " + state)
			lastUploadState = state
		}
	}
	for {
		select {
		case <-settingsTicker.C:
			if a.getConfig().Token != "" {
				if e := a.fetchSettings(); e != nil {
					logLine("settings: " + e.Error())
				}
			}
			a.update()
		case <-uploadTicker.C:
			// Expires the overlay if the game stops emitting frames.
			a.update()
			if !a.dataSharingEnabled() {
				recordUploadState("game data sharing is off")
				continue
			}
			// Capability reports are independent of Remote MFD and telemetry uploads.
			if code := a.syncCapabilityReport(); code == 401 {
				a.revoke()
				continue
			}
			cfg := a.getConfig()
			if cfg.Token == "" {
				recordUploadState("waiting for browser session authorization")
				continue
			}
			a.mu.RLock()
			status := a.gameStatusLocked(time.Now())
			presenceGame := a.gameInstall
			scoped := a.scopedTelemetry
			a.mu.RUnlock()
			now := time.Now()
			// Presence is independent of the browser MFD toggle. Redis TTL is 15s;
			// 5s heartbeats minimize calls while keeping status fresh.
			localCommands := a.actionsReady()
			if presenceGame != lastPresenceGame || status != lastPresenceStatus || localCommands != lastPresenceCommands || now.Sub(lastPresenceSent) >= 5*time.Second {
				if now.Sub(lastPresenceAttempt) >= 2*time.Second {
					lastPresenceAttempt = now
					_, code, err := a.request("POST", "/wp-json/sccnc/v1/copilot/presence", map[string]interface{}{"status": status, "game_build": presenceGame.Build, "game_channel": presenceGame.Channel, "actions_ready": localCommands, "launch_id": a.launchID, "client_version": appVersion}, true)
					if code == 401 {
						a.revoke()
						continue
					}
					if err != nil {
						logLine("presence upload: " + err.Error())
					} else {
						if status != lastPresenceStatus {
							logLine("website presence: " + string(status))
						}
						lastPresenceStatus = status
						lastPresenceGame = presenceGame
						lastPresenceCommands = localCommands
						lastPresenceSent = now
					}
				}
			}
			// Reliable game events use an independently acknowledged outbox.
			// A successful telemetry heartbeat is not an event acknowledgement.
			a.mu.RLock()
			eventOutbox := a.eventQueue
			a.mu.RUnlock()
			if cfg.Settings.RemoteMFD && cfg.Settings.TelemetrySync && eventOutbox != nil {
				if code := a.syncQueuedEvents(eventOutbox); code == 401 {
					a.revoke()
					continue
				}
			}
			if !cfg.Settings.RemoteMFD {
				recordUploadState("remote MFD disabled in settings")
				continue
			}
			if !cfg.Settings.TelemetrySync {
				recordUploadState("telemetry sync disabled by account preference")
				continue
			}
			a.mu.RLock()
			fresh := a.gameStatusLocked(time.Now()) == gameInGame && !a.sampleAt.IsZero() && time.Since(a.sampleAt) < 4*time.Second
			changed := a.sampleAt.After(lastUploaded)
			when := a.sampleAt
			install := a.gameInstall
			session := a.session
			metrics := make(map[string]interface{}, len(a.metrics))
			for key, val := range a.metrics {
				metrics[key] = val
			}
			collections := a.uploadCollections(time.Now())
			if a.eventQueue != nil {
				delete(collections, "events")
			} // v2: events come from acknowledged server outbox
			var wire []byte
			if fresh && (changed || time.Since(lastHeartbeat) >= 4*time.Second) {
				tags := make([]int, 0, len(a.rawParts))
				for tag, part := range a.rawParts {
					if time.Since(part.at) < 5*time.Second {
						tags = append(tags, tag)
					}
				}
				sort.Ints(tags)
				for _, tag := range tags {
					wire = append(wire, a.rawParts[tag].data...)
				}
			}
			a.mu.RUnlock()
			if !fresh {
				recordUploadState("no recent telemetry frames")
				continue
			}
			if !changed && time.Since(lastHeartbeat) < 4*time.Second {
				continue
			}
			if len(wire) > 96*1024 {
				recordUploadState("game frame exceeds 96 KiB upload limit")
				continue
			}
			// Preserve valid game measurements even when a single field fails the
			// site's strict telemetry validation (seen on some game builds).
			metrics, invalid := filterUploadMetrics(metrics, cfg.Settings.Catalog)
			for key, reason := range invalid {
				if lastInvalidUploadFields[key] != reason {
					logLine(fmt.Sprintf("upload: excluded invalid metric %q: %s", key, reason))
				}
			}
			lastInvalidUploadFields = invalid
			if session == nil || install != detectedInstall() {
				continue
			}
			if !scoped {
				recordUploadState("waiting for channel-aware website")
				continue
			}
			diagnostic := currentMessages().snapshot(wire)
			attachDiagnosticMetricKeys(&diagnostic, cfg.Settings.Catalog)
			recordUploadState("sending telemetry")
			// Do not label a new game stream with the previous installation while
			// the existing game detector is catching up. Unknown stays empty.
			a.mu.RLock()
			current := a.session == session
			a.mu.RUnlock()
			if !current {
				continue
			}
			// One full protobuf snapshot each 2s, not one HTTP call per game frame.
			// Server retains original bytes in Redis to handle new fields later.
			_, uploadCode, e := a.request("POST", "/wp-json/sccnc/v1/copilot/telemetry", map[string]interface{}{
				"metrics": metrics, "collections": collections, "frame": base64.StdEncoding.EncodeToString(wire), "diagnostic": diagnostic,
				"agent":        map[string]interface{}{"combat_fire": combatFire(time.Now())},
				"game_version": install.Version, "game_build": install.Build, "game_channel": install.Channel,
			}, true)
			if uploadCode == 401 {
				a.revoke()
				continue
			}
			if e != nil {
				logLine("upload: " + e.Error())
				continue
			}
			lastUploaded = when
			lastHeartbeat = time.Now()
		}
	}
}

// High-frequency frames are summarized by runGame rather than logged individually.
// All normal diagnostics and runtime failures share the same client.log. Rotating
// by copying and truncating retains the file handle used by Windows stderr.
var logMu sync.Mutex

func rotateClientLog(path string) error {
	if err := os.Remove(path + ".2"); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(path+".1", path+".2"); err != nil && !os.IsNotExist(err) {
		return err
	}
	src, err := os.Open(path)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(path+".1", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(dst, src)
	closeErr := dst.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	// The runtime may hold an open append handle to client.log. Renaming that
	// file would fail on Windows and could redirect crash output into .1.
	// Truncation preserves the original file identity and its stderr handle.
	return os.Truncate(path, 0)
}

func logLine(message string) {
	logMu.Lock()
	defer logMu.Unlock()
	dir, e := os.UserConfigDir()
	if e != nil {
		fmt.Fprintln(os.Stderr, "SCOP Agent logging: "+e.Error())
		return
	}
	dir = filepath.Join(dir, "SCOPAgent")
	if e = os.MkdirAll(dir, 0700); e != nil {
		fmt.Fprintln(os.Stderr, "SCOP Agent logging: "+e.Error())
		return
	}
	path := filepath.Join(dir, "client.log")
	if info, err := os.Stat(path); err == nil && info.Size() > 8*1024*1024 {
		if err := rotateClientLog(path); err != nil {
			fmt.Fprintln(os.Stderr, "SCOP Agent log rotation: "+err.Error())
		}
	}
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0600)
	if e != nil {
		fmt.Fprintln(os.Stderr, "SCOP Agent logging: "+e.Error())
		return
	}
	defer f.Close()
	fmt.Fprintln(f, time.Now().Format(time.RFC3339Nano), message)
}
func runWorker(name string, fn func()) {
	defer func() {
		if p := recover(); p != nil {
			logLine(fmt.Sprintf("FATAL worker panic %s: %v\n%s", name, p, debug.Stack()))
		}
	}()
	fn()
}
func main() {
	lock, acquired, err := acquireInstance()
	if err != nil {
		showError("SCOP Agent", "Could not acquire the application instance lock: "+err.Error())
		return
	}
	if !acquired {
		return
	}
	defer lock.Close()
	initRuntimeLogging()
	defer func() {
		if p := recover(); p != nil {
			logLine(fmt.Sprintf("FATAL main panic: %v\n%s", p, debug.Stack()))
			showError("SCOP Agent", "Application error. See client.log.")
		}
	}()
	logLine(fmt.Sprintf("app startup: SCOP Agent desktop %s pid=%d", appVersion, os.Getpid()))
	a := newApp()
	if a == nil {
		return
	}
	a.askDataSharingAtFirstStart()
	logLine("app startup: starting local gRPC reader")
	go runWorker("game", a.runGame)
	go runWorker("game detection", a.runGameDetection)
	go runWorker("p2p", a.runP2P)
	go runWorker("capability discovery", a.runCapabilityProbe)
	logLine("app startup: starting website synchronization")
	go runWorker("sync", a.runSync)
	// Isolate command execution from presence heartbeats and telemetry uploads.
	go runWorker("commands", a.runCommandPoller)
	// Ops Board orders shown in game (website 9.0.0+).
	go runWorker("orders", a.runOrders)
	logLine("app startup: starting non-blocking version check")
	go runWorker("updates", a.runUpdateChecks)
	if !a.dataSharingEnabled() {
		logLine("app startup: game data sharing is off; website connection paused")
	} else if a.getConfig().Token == "" {
		logLine("app startup: no existing site credential; opening browser session")
		go runWorker("pairing", a.beginPairing)
	} else {
		logLine("app startup: site credential cached; refreshing website settings")
		go runWorker("initial settings", func() {
			if err := a.fetchSettings(); err != nil {
				logLine("startup settings: " + err.Error())
			}
		})
	}
	logLine("app startup: entering desktop UI")
	runUI(a)
	logLine("app exit: desktop UI returned")
}

// Explicit user drag updates use the paired session credential and optimistic revision.
// The website is the authoritative preference store.
func (a *Application) commitTilePositions(revision int64, positions map[string]TilePoint) error {
	settings := a.getConfig().Settings
	accepted := make(map[string]TilePoint, len(positions))
	for key, pos := range positions {
		if !validTilePoint(pos) {
			return fmt.Errorf("invalid tile coordinate for %q", key)
		}
		// A field the user has since removed is simply no longer saved.
		if tileKeyAllowed(settings, key) {
			accepted[key] = pos
		}
	}
	out, _, err := a.request("POST", "/wp-json/sccnc/v1/copilot/tiles", map[string]interface{}{
		"revision": revision, "tile_positions": accepted,
	}, true)
	if err != nil {
		return err
	}
	var updated int64
	if err := json.Unmarshal(out["revision"], &updated); err != nil || updated <= revision {
		return errors.New("invalid tile update response")
	}
	// Fetch the authoritative complete settings (the concurrent site UI may
	// have changed another preference). No global cached write is required.
	return a.fetchSettings()
}
