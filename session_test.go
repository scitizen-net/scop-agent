package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestExistingBrowserSessionChallenge(t *testing.T) {
	handler := newChallengeHandler(siteURL, "52743", "aabbcc")
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:52743/handshake?state=1234567890abcdef1234567890abcdef", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("bad redirect status: %d", rec.Code)
	}
	location := rec.Header().Get("Location")
	if !strings.HasPrefix(location, "https://scop.scitizen.net/agent/?") ||
		!strings.Contains(location, "sccnc_copilot_challenge=aabbcc") ||
		!strings.Contains(location, "sccnc_copilot_port=52743") ||
		!strings.Contains(location, "sccnc_copilot_state=1234567890abcdef1234567890abcdef") {
		t.Fatalf("invalid redirect: %q", location)
	}
	for _, value := range []string{"", "hack", "../../bad", strings.Repeat("a", 33)} {
		req := httptest.NewRequest("GET", "http://127.0.0.1:52743/handshake?state="+value, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid state %q => %d", value, rec.Code)
		}
	}
	req = httptest.NewRequest("POST", "http://127.0.0.1:52743/handshake?state=1234567890abcdef1234567890abcdef", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST should be rejected: %d", rec.Code)
	}
}
func TestOverlayDoesNotNeedWebsiteToken(t *testing.T) {
	a := newApp()
	a.mu.Lock()
	a.config.Token = ""
	a.sampleAt = time.Now()
	a.gameConnected = true
	a.gameFrameAt = time.Now()
	a.metrics["uec_balance"] = int64(450)
	a.mu.Unlock()
	_, metrics, status, online := a.renderSnapshot()
	if status != gameInGame || !online || metrics["uec_balance"] != int64(450) {
		t.Fatalf("offline despite telemetry without site token: online=%v metrics=%v", online, metrics)
	}
}
