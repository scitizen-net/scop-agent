//go:build webrtc_integration

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

func TestDirectWebRTCDataChannelHandshake(t *testing.T) {
	for _, protocol := range []string{"", p2pCommandProtocol} {
		t.Run("protocol="+protocol, func(t *testing.T) { testDirectWebRTCDataChannelHandshake(t, protocol) })
	}
}

func testDirectWebRTCDataChannelHandshake(t *testing.T, protocol string) {
	peerA, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer peerA.Close()
	peerB, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer peerB.Close()
	got := make(chan string, 1)
	peerB.OnDataChannel(func(dc *webrtc.DataChannel) {
		if dc.Label() != "sccnc-mfd" || dc.Protocol() != protocol {
			t.Errorf("remote channel label/protocol mismatch: %s / %s", dc.Label(), dc.Protocol())
		}
		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			select {
			case got <- string(msg.Data):
			default:
			}
		})
	})
	ch, err := peerA.CreateDataChannel("sccnc-mfd", &webrtc.DataChannelInit{Protocol: &protocol})
	if err != nil {
		t.Fatal(err)
	}
	opened := make(chan struct{}, 1)
	ch.OnOpen(func() { opened <- struct{}{} })
	offer, err := peerA.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	iceA := webrtc.GatheringCompletePromise(peerA)
	if err = peerA.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	select {
	case <-iceA:
	case <-time.After(5 * time.Second):
		t.Fatal("A ICE timeout")
	}
	if err = peerB.SetRemoteDescription(*peerA.LocalDescription()); err != nil {
		t.Fatal(err)
	}
	answer, err := peerB.CreateAnswer(nil)
	if err != nil {
		t.Fatal(err)
	}
	iceB := webrtc.GatheringCompletePromise(peerB)
	if err = peerB.SetLocalDescription(answer); err != nil {
		t.Fatal(err)
	}
	select {
	case <-iceB:
	case <-time.After(5 * time.Second):
		t.Fatal("B ICE timeout")
	}
	if err = peerA.SetRemoteDescription(*peerB.LocalDescription()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-opened:
	case <-time.After(8 * time.Second):
		t.Fatal("DataChannel did not open")
	}
	if err = ch.SendText("state"); err != nil {
		t.Fatal(err)
	}
	select {
	case msg := <-got:
		if msg != "state" {
			t.Fatalf("got %q", msg)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("DataChannel message lost")
	}
}

// Exercise the actual companion offer handler, not just two standalone Pion peers.
// No STUN/network service or game is needed for this local integration test.
func TestCompanionDirectOfferAndDiagnosticPing(t *testing.T) {
	oldSTUN := p2pSTUN
	p2pSTUN = nil
	defer func() { p2pSTUN = oldSTUN }()
	answerSDP := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/wp-json/sccnc/v1/copilot/p2p-answer" || r.Header.Get("Authorization") != "Bearer test" {
			t.Error("unexpected signaling request")
			w.WriteHeader(400)
			return
		}
		var offer p2pOffer
		if json.NewDecoder(r.Body).Decode(&offer) != nil || offer.ID != strings.Repeat("a", 32) {
			t.Error("invalid answer")
			w.WriteHeader(400)
			return
		}
		answerSDP <- offer.SDP
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	manager := &p2pManager{peers: map[string]*webrtc.PeerConnection{}, open: map[string]bool{}}
	a := &Application{p2p: manager, config: AppConfig{Server: server.URL, Token: "test", Settings: Settings{WebRTC: true, RemoteMFD: true}}, client: server.Client()}
	defer a.closeP2P()
	browser, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	protocol := p2pCommandProtocol
	dc, err := browser.CreateDataChannel("sccnc-mfd", &webrtc.DataChannelInit{Protocol: &protocol})
	if err != nil {
		t.Fatal(err)
	}
	open := make(chan struct{}, 1)
	dc.OnOpen(func() { open <- struct{}{} })
	pong := make(chan struct{}, 1)
	state := make(chan struct{}, 1)
	id := strings.Repeat("b", 32)
	dc.OnMessage(func(msg webrtc.DataChannelMessage) {
		var data map[string]interface{}
		if json.Unmarshal(msg.Data, &data) != nil {
			return
		}
		if data["type"] == "pong" && data["id"] == id {
			select {
			case pong <- struct{}{}:
			default:
			}
		}
		if data["type"] == "state" {
			select {
			case state <- struct{}{}:
			default:
			}
		}
	})
	offer, err := browser.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathering := webrtc.GatheringCompletePromise(browser)
	if err = browser.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gathering:
	case <-time.After(5 * time.Second):
		t.Fatal("offer gathering timeout")
	}
	go a.p2pHandleOffer(manager, 0, p2pOffer{ID: strings.Repeat("a", 32), SDP: browser.LocalDescription().SDP})
	select {
	case sdp := <-answerSDP:
		if err = browser.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: sdp}); err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no companion answer")
	}
	select {
	case <-open:
	case <-time.After(8 * time.Second):
		t.Fatal("no direct channel")
	}
	if err = dc.SendText(`{"type":"ping","id":"` + id + `"}`); err != nil {
		t.Fatal(err)
	}
	select {
	case <-pong:
	case <-time.After(3 * time.Second):
		t.Fatal("no pong")
	}
	select {
	case <-state:
	case <-time.After(3 * time.Second):
		t.Fatal("no state")
	}
	if a.p2pCount() != 1 {
		t.Fatal("unexpected active peer count")
	}
}
