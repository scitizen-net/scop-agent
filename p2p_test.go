package main

import (
	"github.com/pion/webrtc/v4"
	"strings"
	"testing"
	"time"
)

func TestP2PCommandMasterModeRequiresFreshExplicitState(t *testing.T) {
	a := &Application{
		metrics:  map[string]interface{}{},
		metricAt: map[string]time.Time{},
	}
	if a.masterModeActionAllowed("v_master_mode_set_nav") {
		t.Fatal("must reject unobserved current mode")
	}
	a.metrics["master_mode"] = int64(2)
	a.metricAt["master_mode"] = time.Now()
	if !a.masterModeActionAllowed("v_master_mode_set_nav") || a.masterModeActionAllowed("v_master_mode_set_scm") {
		t.Fatal("SCM should only allow switching to NAV")
	}
	a.metrics["master_mode"] = int64(1)
	if !a.masterModeActionAllowed("v_master_mode_set_scm") || a.masterModeActionAllowed("v_master_mode_set_nav") {
		t.Fatal("NAV should only allow switching to SCM")
	}
	a.metricAt["master_mode"] = time.Now().Add(-30 * time.Second)
	if a.masterModeActionAllowed("v_master_mode_cycle") {
		t.Fatal("stale mode cannot authorize an action")
	}
	if !a.masterModeActionAllowed("v_toggle_landing_system") {
		t.Fatal("unrelated commands should use their existing rules")
	}
}

func TestMFDConnectionHintShowsOnlyOnlineOfflineWithProtocolCounts(t *testing.T) {
	a := &Application{}
	if got := a.connectionHint(); got != a.tr("connection_offline") {
		t.Fatalf("no devices: %s", got)
	}
	a.p2p = &p2pManager{open: map[string]bool{"a": true, "b": true}}
	a.httpConnections = 1
	if got := a.connectionHint(); !strings.Contains(got, a.tr("connection_online")) || !strings.Contains(got, "P2P: 2") || !strings.Contains(got, "HTTPS: 1") {
		t.Fatalf("mixed protocols: %s", got)
	}
}

// An old signaling offer must not resurrect a peer after a preference change.
func TestP2PShutdownInvalidatesOutstandingOffers(t *testing.T) {
	a := &Application{config: AppConfig{Token: "test", Settings: Settings{WebRTC: true, RemoteMFD: true}}}
	manager := &p2pManager{peers: make(map[string]*webrtc.PeerConnection), open: make(map[string]bool)}
	a.p2p = manager
	a.closeP2P()
	if manager.epoch != 1 {
		t.Fatalf("closing P2P did not revoke outstanding offers")
	}
	a.p2pHandleOffer(manager, 0, p2pOffer{ID: strings.Repeat("a", 32), SDP: "v=0\r\n"})
	if len(manager.peers) != 0 {
		t.Fatal("stale offer created new peer")
	}
}
