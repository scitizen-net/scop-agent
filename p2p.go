package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
)

var p2pSTUN = []string{"stun:stun.l.google.com:19302", "stun:stun1.l.google.com:19302"}

// Never log raw SDP, IP addresses, ICE credentials or tokens.
func p2pSDPSummary(sdp string) (string, int) {
	var host, srflx, prflx, relay, mdns, udp, tcp int
	for _, line := range strings.Split(sdp, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 8 || !strings.HasPrefix(fields[0], "a=candidate:") || fields[6] != "typ" {
			continue
		}
		switch fields[7] {
		case "host":
			host++
		case "srflx":
			srflx++
		case "prflx":
			prflx++
		case "relay":
			relay++
		}
		if strings.HasSuffix(strings.ToLower(fields[4]), ".local") {
			mdns++
		}
		switch strings.ToLower(fields[2]) {
		case "udp":
			udp++
		case "tcp":
			tcp++
		}
	}
	return fmt.Sprintf("host=%d srflx=%d prflx=%d relay=%d mdns=%d udp=%d tcp=%d", host, srflx, prflx, relay, mdns, udp, tcp), host + srflx + prflx + relay
}

// Diagnostic ping is not a game action.
func p2pPingID(raw []byte) string {
	if len(raw) > 128 {
		return ""
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || len(fields) != 2 {
		return ""
	}
	var kind, id string
	if json.Unmarshal(fields["type"], &kind) != nil || kind != "ping" || json.Unmarshal(fields["id"], &id) != nil || len(id) != 32 || !isHex(id) {
		return ""
	}
	return id
}

// Pion owns the ICE, DTLS and SCTP implementation. No custom cryptography,
// inbound listener, port forwarding or TURN service is introduced.
type p2pManager struct {
	mu    sync.Mutex
	peers map[string]*webrtc.PeerConnection
	open  map[string]bool
	epoch uint64 // advances on shutdown; invalidates in-flight offers
}

type p2pOffer struct {
	ID  string `json:"id"`
	SDP string `json:"sdp"`
}

func (a *Application) closeP2P() {
	a.mu.RLock()
	manager := a.p2p
	a.mu.RUnlock()
	if manager == nil {
		return
	}
	manager.mu.Lock()
	manager.epoch++
	peers := make([]*webrtc.PeerConnection, 0, len(manager.peers))
	for _, peer := range manager.peers {
		peers = append(peers, peer)
	}
	manager.peers = make(map[string]*webrtc.PeerConnection)
	manager.open = make(map[string]bool)
	manager.mu.Unlock()
	for _, p := range peers {
		_ = p.Close()
	}
	a.update()
}

func (a *Application) p2pCount() int {
	a.mu.RLock()
	manager := a.p2p
	a.mu.RUnlock()
	if manager == nil {
		return 0
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	return len(manager.open)
}
func (a *Application) connectionCounts() (p2p, https int) {
	a.mu.RLock()
	https = a.httpConnections
	a.mu.RUnlock()
	return a.p2pCount(), https
}
func (a *Application) connectionActive() bool {
	p2p, https := a.connectionCounts()
	return p2p+https > 0
}
func (a *Application) connectionHint() string {
	p2p, https := a.connectionCounts()
	if p2p+https == 0 {
		return a.tr("connection_offline")
	}
	return fmt.Sprintf("%s · P2P: %d · HTTPS: %d", a.tr("connection_online"), p2p, https)
}

func (a *Application) p2pState() map[string]interface{} {
	a.mu.RLock()
	now := time.Now()
	status := a.gameStatusLocked(now)
	fresh := status == gameInGame && !a.sampleAt.IsZero() && now.Sub(a.sampleAt) < gameFrameFreshness
	metrics := make(map[string]interface{}, len(a.metrics))
	var collections map[string]interface{}
	if fresh {
		for key, val := range a.metrics {
			metrics[key] = val
		}
		collections = a.uploadCollections(now)
	}
	// Do not fabricate a live ship class or full game state on missing frames.
	updated := int64(0)
	if fresh {
		updated = a.sampleAt.Unix()
	}
	lastShipClass := a.lastShipClass
	install := a.gameInstall
	ready := fresh && a.gameActionsAllowed && len(a.availableActions) > 0
	a.mu.RUnlock()
	var vehicleContext interface{}
	if fmt.Sprint(metrics["crew_role"]) == "1" {
		seat, _ := metrics["seat_name"].(string)
		seat = strings.TrimSpace(seat)
		var seatName interface{}
		if seat != "" {
			seatName = seat
		}
		vehiclePresent := false
		// Use explicit ship-group entries from the site's validated catalog.
		for _, spec := range a.getConfig().Settings.Catalog {
			if spec.Group != "ship" || spec.Kind == "unavailable" {
				continue
			}
			if value, ok := metrics[spec.Key]; ok && value != nil {
				if text, isText := value.(string); isText && strings.TrimSpace(text) == "" {
					continue
				}
				vehiclePresent = true
				break
			}
		}
		vehicleContext = map[string]interface{}{"pilot_seat": seatName, "vehicle_present": vehiclePresent}
	}
	// Send only the existing MFD payload shape; the browser's renderer and
	// ship-loadout fetch retain their original behavior.
	return map[string]interface{}{
		"type": "state", "status": status, "online": fresh,
		"commands_enabled": ready, "actions_ready": ready,
		"game_channel": install.Channel, "game_version": install.Version, "game_build": install.Build, "metrics": metrics,
		"collections": collections, "telemetry_updated_at": updated,
		"last_ship_class": lastShipClass,
		"command_clock":   time.Now().UnixMilli(), // desktop clock for direct command age, not telemetry time
		"vehicle_context": vehicleContext,
	}
}

func (a *Application) sendP2PState(dc *webrtc.DataChannel) error {
	msg, e := json.Marshal(a.p2pState())
	if e != nil {
		return e
	}
	if len(msg) > 48*1024 {
		return errors.New("p2p telemetry exceeds message limit")
	}
	// Discard intermediate frames for slow devices instead of buffering an
	// unbounded backlog. The next interval sends a fresh complete snapshot.
	if dc.BufferedAmount() > 128*1024 {
		return nil
	}
	return dc.SendText(string(msg))
}

// Mirror the website's live-mode precondition for NAV/SCM commands. P2P
// bypasses WordPress's command queue but must not bypass its safety checks.
func (a *Application) masterModeActionAllowed(action string) bool {
	if action != "v_master_mode_cycle" && action != "v_master_mode_set_nav" && action != "v_master_mode_set_scm" {
		return true
	}
	a.mu.RLock()
	value, exists := a.metrics["master_mode"]
	observedAt := a.metricAt["master_mode"]
	a.mu.RUnlock()
	if !exists || observedAt.IsZero() || time.Since(observedAt) >= gameFrameFreshness {
		return false
	}
	var mode int64
	switch v := value.(type) {
	case int:
		mode = int64(v)
	case int32:
		mode = int64(v)
	case int64:
		mode = v
	case float64:
		if v != 1 && v != 2 {
			return false
		}
		mode = int64(v)
	default:
		return false
	}
	if mode != 1 && mode != 2 {
		return false
	}
	if action == "v_master_mode_set_nav" {
		return mode == 2
	}
	if action == "v_master_mode_set_scm" {
		return mode == 1
	}
	return true
}

func (a *Application) processP2PCommand(dc *webrtc.DataChannel, raw []byte, active func() bool) {
	request, ok := decodeP2PCommand(raw)
	if !ok {
		return
	}
	status := a.executeP2PCommand(request, active, a.triggerGameAction)
	reply := map[string]interface{}{"type": "command_result", "id": request.ID, "status": status}
	response, e := json.Marshal(reply)
	if e == nil {
		_ = dc.SendText(string(response))
	}
}

// The local RPC is supplied by the caller (triggerGameAction in production),
// so the exact dispatch path can also be regression-tested without the game.
func (a *Application) executeP2PCommand(request PendingGameCommand, active func() bool, trigger func(PendingGameCommand) error) string {
	// Authorization is established by signaling; no website lease is needed.
	// Recheck the local peer and game permission after waiting for the shared RPC lock.
	a.gameCommandMu.Lock()
	defer a.gameCommandMu.Unlock()
	now := time.Now()
	cfg := a.getConfig()
	if !active() || cfg.Token == "" || !cfg.Settings.WebRTC || !cfg.Settings.RemoteMFD ||
		validateGameCommand(request, now) != nil || !a.p2pCommands.reserve(request.ID, now) ||
		a.gameStatus() != gameInGame || !a.actionsReady() ||
		!a.masterModeActionAllowed(request.ActionName) || now.Sub(a.lastGameCommandAt) < time.Second {
		logLine(fmt.Sprintf("P2P command: agent did not send %q to the game", request.ActionName))
		return "rejected"
	}
	a.lastGameCommandAt = now
	if err := trigger(request); err != nil {
		logLine("P2P command: game did not accept " + request.ActionName + ": " + err.Error())
		return "failed"
	}
	logLine("P2P command: game accepted " + request.ActionName)
	return "ok"
}

func (a *Application) p2pHandleOffer(manager *p2pManager, epoch uint64, offer p2pOffer) {
	cfg := a.getConfig()
	if cfg.Token == "" || !cfg.Settings.WebRTC || !cfg.Settings.RemoteMFD ||
		len(offer.ID) != 32 || !isHex(offer.ID) || len(offer.SDP) > 24576 || !strings.HasPrefix(offer.SDP, "v=0") {
		return
	}
	manager.mu.Lock()
	if manager.epoch != epoch || len(manager.peers) >= 12 || manager.peers[offer.ID] != nil {
		manager.mu.Unlock()
		return
	}
	manager.mu.Unlock()
	logPeer := func(message string) { logLine("P2P [" + offer.ID[:12] + "] " + message) }
	diag := func(message string) {
		if a.connectionDebug.Load() {
			logPeer(message)
		}
	}
	if a.connectionDebug.Load() {
		summary, _ := p2pSDPSummary(offer.SDP)
		diag("offer received: " + summary)
	}
	// Resolve Chrome mDNS host candidates; advertise the local interface candidates.
	var settings webrtc.SettingEngine
	settings.SetICEMulticastDNSMode(ice.MulticastDNSModeQueryOnly)
	peer, err := webrtc.NewAPI(webrtc.WithSettingEngine(settings)).NewPeerConnection(webrtc.Configuration{
		ICEServers: []webrtc.ICEServer{{URLs: p2pSTUN}},
	})
	if err != nil {
		logPeer(fmt.Sprintf("peer creation failed (%T)", err))
		return
	}
	manager.mu.Lock()
	if manager.epoch != epoch || len(manager.peers) >= 12 || manager.peers[offer.ID] != nil {
		manager.mu.Unlock()
		_ = peer.Close()
		return
	}
	manager.peers[offer.ID] = peer
	manager.mu.Unlock()
	var once sync.Once
	finish := func(reason string) {
		once.Do(func() {
			logPeer("closing: " + reason)
			manager.mu.Lock()
			if manager.peers[offer.ID] == peer {
				delete(manager.peers, offer.ID)
				delete(manager.open, offer.ID)
			}
			manager.mu.Unlock()
			// Closing synchronously in a Pion event callback can recurse into
			// this same sync.Once through OnConnectionStateChange/OnClose.
			go func() { _ = peer.Close() }()
			a.update()
		})
	}
	peer.OnICEGatheringStateChange(func(state webrtc.ICEGatheringState) { diag("gathering=" + state.String()) })
	peer.OnICEConnectionStateChange(func(state webrtc.ICEConnectionState) { diag("ice=" + state.String()) })
	peer.OnSignalingStateChange(func(state webrtc.SignalingState) { diag("signaling=" + state.String()) })
	if transport := peer.SCTP().Transport(); transport != nil {
		transport.OnStateChange(func(state webrtc.DTLSTransportState) { diag("dtls=" + state.String()) })
		transport.ICETransport().OnSelectedCandidatePairChange(func(pair *webrtc.ICECandidatePair) {
			if a.connectionDebug.Load() && pair != nil && pair.Local != nil && pair.Remote != nil {
				diag(fmt.Sprintf("selected pair: local=%s/%s remote=%s/%s", pair.Local.Typ, pair.Local.Protocol, pair.Remote.Typ, pair.Remote.Protocol))
			}
		})
	}
	peer.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		diag("peer=" + state.String())
		switch state {
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
			finish("peer " + state.String())
		}
	})
	peer.OnDataChannel(func(dc *webrtc.DataChannel) {
		if dc.Label() != "sccnc-mfd" || dc.Protocol() != p2pCommandProtocol {
			_ = dc.Close()
			return
		}
		dc.OnOpen(func() {
			manager.mu.Lock()
			if manager.epoch != epoch || manager.peers[offer.ID] != peer {
				manager.mu.Unlock()
				_ = dc.Close()
				return
			}
			manager.open[offer.ID] = true
			manager.mu.Unlock()
			logPeer("DataChannel open")
			a.update()
			go func() {
				ticker := time.NewTicker(500 * time.Millisecond)
				defer ticker.Stop()
				if err := a.sendP2PState(dc); err != nil {
					finish("initial state send failed")
					return
				}
				for range ticker.C {
					if dc.ReadyState() != webrtc.DataChannelStateOpen {
						finish("DataChannel no longer open")
						return
					}
					if err := a.sendP2PState(dc); err != nil {
						finish("state send failed")
						return
					}
				}
			}()
		})
		var lastPing time.Time // Pion serializes OnMessage callbacks.
		dc.OnMessage(func(message webrtc.DataChannelMessage) {
			if message.IsString {
				if id := p2pPingID(message.Data); id != "" {
					now := time.Now()
					if now.Sub(lastPing) >= time.Second && dc.ReadyState() == webrtc.DataChannelStateOpen && dc.BufferedAmount() < 128*1024 {
						lastPing = now
						_ = dc.SendText(`{"type":"pong","id":"` + id + `"}`)
					}
					return
				}
				// Keep a single receiver per DataChannel; do not create an unbounded
				// queue of goroutines waiting for the game RPC lock.
				a.processP2PCommand(dc, message.Data, func() bool {
					manager.mu.Lock()
					defer manager.mu.Unlock()
					return manager.epoch == epoch && manager.peers[offer.ID] == peer &&
						manager.open[offer.ID] && dc.ReadyState() == webrtc.DataChannelStateOpen
				})
			}
		})
		dc.OnError(func(err error) { finish(fmt.Sprintf("DataChannel error (%T)", err)) })
		dc.OnClose(func() { finish("DataChannel closed") })
	})
	if err := peer.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offer.SDP}); err != nil {
		finish(fmt.Sprintf("remote SDP rejected (%T)", err))
		return
	}
	answer, err := peer.CreateAnswer(nil)
	if err != nil {
		finish("create answer failed")
		return
	}
	gathering := webrtc.GatheringCompletePromise(peer)
	if err = peer.SetLocalDescription(answer); err != nil {
		finish("local SDP failed")
		return
	}
	select {
	case <-gathering:
	case <-time.After(22 * time.Second):
		diag("gathering deadline reached; checking collected candidates")
	}
	local := peer.LocalDescription()
	if local == nil {
		finish("missing local description")
		return
	}
	summary, count := p2pSDPSummary(local.SDP)
	diag("answer prepared: " + summary)
	if count == 0 {
		finish("no local ICE candidates")
		return
	}
	manager.mu.Lock()
	stillActive := manager.epoch == epoch && manager.peers[offer.ID] == peer
	manager.mu.Unlock()
	cfg = a.getConfig()
	if !stillActive || cfg.Token == "" || !cfg.Settings.WebRTC || !cfg.Settings.RemoteMFD || local == nil {
		finish("offer no longer active or permission revoked")
		return
	}
	_, status, e := a.request("POST", "/wp-json/sccnc/v1/copilot/p2p-answer", map[string]string{"id": offer.ID, "sdp": local.SDP}, true)
	if e != nil || status != 200 {
		finish(fmt.Sprintf("signaling answer failed: HTTP %d", status))
		return
	}
	diag("answer accepted by site")
	// Browser must complete ICE/DataChannel setup in a bounded interval.
	go func() {
		time.Sleep(50 * time.Second)
		manager.mu.Lock()
		opened := manager.open[offer.ID]
		manager.mu.Unlock()
		if !opened {
			finish("DataChannel opening deadline")
		}
	}()
}

func (a *Application) runP2P() {
	manager := &p2pManager{peers: make(map[string]*webrtc.PeerConnection), open: make(map[string]bool)}
	a.mu.Lock()
	a.p2p = manager
	a.mu.Unlock()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		cfg := a.getConfig()
		if cfg.Token == "" || !cfg.Settings.WebRTC || !cfg.Settings.RemoteMFD || !a.dataSharingEnabled() {
			continue
		}
		result, status, err := a.request("GET", "/wp-json/sccnc/v1/copilot/p2p-next", nil, true)
		if status == 401 {
			a.revoke()
			continue
		}
		if err != nil {
			logLine("P2P signaling: " + err.Error())
			continue
		}
		if string(result["offer"]) == "null" || len(result["offer"]) == 0 {
			continue
		}
		var offer p2pOffer
		if json.Unmarshal(result["offer"], &offer) != nil {
			continue
		}
		manager.mu.Lock()
		epoch := manager.epoch
		manager.mu.Unlock()
		go a.p2pHandleOffer(manager, epoch, offer)
	}
}

func (a *Application) setWebRTCPreference(enabled bool) error {
	cfg := a.getConfig()
	if cfg.Token == "" {
		return errors.New("pair with the website before changing WebRTC")
	}
	_, status, err := a.request("POST", "/wp-json/sccnc/v1/copilot/p2p-preference", map[string]bool{"webrtc": enabled}, true)
	if err != nil {
		return fmt.Errorf("save WebRTC preference: %w", err)
	}
	if status != 200 {
		return fmt.Errorf("save WebRTC preference: HTTP %d", status)
	}
	return a.fetchSettings()
}
