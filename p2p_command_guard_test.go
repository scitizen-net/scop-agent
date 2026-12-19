package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestP2PCommandWireTime(t *testing.T) {
	now := time.Unix(1700000000, 0)
	for _, tc := range []struct {
		name   string
		issued int64
		valid  bool
	}{
		{"fresh", now.Unix(), true}, {"old edge", now.Unix() - 12, true},
		{"future edge", now.Unix() + 2, true}, {"missing", 0, false},
		{"expired", now.Unix() - 13, false}, {"future", now.Unix() + 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire, _ := json.Marshal(map[string]interface{}{"type": "command", "id": strings.Repeat("a", 32), "action_name": "v_toggle_landing_system", "issued_at": tc.issued})
			cmd, ok := decodeP2PCommand(wire)
			if !ok || cmd.IssuedAt != tc.issued || (validateGameCommand(cmd, now) == nil) != tc.valid {
				t.Fatalf("unexpected validation result for %s: %+v", wire, cmd)
			}
		})
	}
	if _, ok := decodeP2PCommand([]byte(`{"type":"command","id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","action_name":"v_lights_on","issued_at":"1700000000"}`)); ok {
		t.Fatal("non-numeric timestamp accepted")
	}
	missing, ok := decodeP2PCommand([]byte(`{"type":"command","id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","action_name":"v_lights_on"}`))
	if !ok || validateGameCommand(missing, now) == nil {
		t.Fatal("v2 command without issued_at must not acquire a fresh receive-time timestamp")
	}
	if _, ok := decodeP2PCommand(make([]byte, 513)); ok {
		t.Fatal("oversize command accepted")
	}
}

func TestP2PCommandReplayAndLocalChecks(t *testing.T) {
	a := &Application{config: AppConfig{Token: "test", Settings: Settings{WebRTC: true, RemoteMFD: true}}, gameActionsAllowed: true, session: &gameSession{protocol: protocolTelemetry}, availableActions: allowedGameActions, gameState: 3, gameConnected: true, gameFrameAt: time.Now()}
	calls := 0
	trigger := func(PendingGameCommand) error { calls++; return nil }
	active := func() bool { return true }
	cmd := PendingGameCommand{ID: strings.Repeat("a", 32), ActionName: "v_toggle_landing_system", IssuedAt: time.Now().Unix()}
	if got := a.executeP2PCommand(cmd, active, trigger); got != "ok" {
		t.Fatal(got)
	}
	a.lastGameCommandAt = time.Now().Add(-2 * time.Second)
	cmd.ID = strings.ToUpper(cmd.ID)
	if got := a.executeP2PCommand(cmd, active, trigger); got != "rejected" || calls != 1 {
		t.Fatalf("duplicate executed: %s, %d", got, calls)
	}
	cmd.ID = strings.Repeat("b", 32)
	a.lastGameCommandAt = time.Now()
	if got := a.executeP2PCommand(cmd, active, trigger); got != "rejected" {
		t.Fatal("rate limit bypass")
	}
	a.lastGameCommandAt = time.Now().Add(-2 * time.Second)
	if got := a.executeP2PCommand(cmd, active, trigger); got != "rejected" || calls != 1 {
		t.Fatal("rate-rejected command replayed")
	}
	cmd.ID = strings.Repeat("c", 32)
	if got := a.executeP2PCommand(cmd, active, func(PendingGameCommand) error { calls++; return errors.New("uncertain RPC outcome") }); got != "failed" {
		t.Fatal(got)
	}
	a.lastGameCommandAt = time.Now().Add(-2 * time.Second)
	if got := a.executeP2PCommand(cmd, active, trigger); got != "rejected" || calls != 2 {
		t.Fatal("failed command replayed")
	}
	for _, tc := range []struct {
		name   string
		modify func(*Application, *PendingGameCommand)
		active bool
	}{
		{"expired", func(a *Application, c *PendingGameCommand) { c.IssuedAt = time.Now().Add(-13 * time.Second).Unix() }, true},
		{"missing timestamp", func(a *Application, c *PendingGameCommand) { c.IssuedAt = 0 }, true},
		{"closed peer", func(a *Application, c *PendingGameCommand) {}, false},
		{"unknown action", func(a *Application, c *PendingGameCommand) { c.ActionName = "unknown" }, true},
		{"unknown NAV/SCM", func(a *Application, c *PendingGameCommand) { c.ActionName = "v_master_mode_cycle" }, true},
		{"game control off", func(a *Application, c *PendingGameCommand) { a.gameActionsAllowed = false }, true},
		{"remote MFD off", func(a *Application, c *PendingGameCommand) {
			a.gameActionsAllowed = true
			a.config.Settings.RemoteMFD = false
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := PendingGameCommand{ID: fmt.Sprintf("%032x", len(a.p2pCommands.seen)+100), ActionName: "v_lights_on", IssuedAt: time.Now().Unix()}
			tc.modify(a, &c)
			if got := a.executeP2PCommand(c, func() bool { return tc.active }, trigger); got != "rejected" || calls != 2 {
				t.Fatalf("invalid command executed: %s, %d", got, calls)
			}
		})
	}
}

func TestP2PCommandReplayConcurrent(t *testing.T) {
	a := &Application{config: AppConfig{Token: "test", Settings: Settings{WebRTC: true, RemoteMFD: true}}, gameActionsAllowed: true, session: &gameSession{protocol: protocolTelemetry}, availableActions: allowedGameActions, gameState: 3, gameConnected: true, gameFrameAt: time.Now()}
	cmd := PendingGameCommand{ID: strings.Repeat("f", 32), ActionName: "v_lights_on", IssuedAt: time.Now().Unix()}
	var wg sync.WaitGroup
	calls := 0
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a.executeP2PCommand(cmd, func() bool { return true }, func(PendingGameCommand) error { calls++; return nil })
		}()
	}
	wg.Wait()
	if calls != 1 {
		t.Fatalf("%d RPC calls for one command", calls)
	}
}

func TestP2PReplayCacheBoundAndExpiry(t *testing.T) {
	var g p2pCommandReplayGuard
	now := time.Now()
	for i := 0; i < p2pReplayLimit; i++ {
		if !g.reserve(fmt.Sprintf("%032x", i), now) {
			t.Fatal("early cache exhaustion")
		}
	}
	if g.reserve(strings.Repeat("f", 32), now) || g.reserve(strings.Repeat("0", 32), now) {
		t.Fatal("cache evicted a live ID or accepted replay")
	}
	if !g.reserve(strings.Repeat("f", 32), now.Add(p2pReplayRetention)) || len(g.seen) != 1 {
		t.Fatal("expired IDs not pruned")
	}
}

// A command can age out while another MFD or HTTPS request owns the RPC lock.
// The decision must use the time after acquiring the lock, not receive time.
func TestP2PCommandExpiresWhileWaitingForRPC(t *testing.T) {
	a := &Application{config: AppConfig{Token: "test", Settings: Settings{WebRTC: true, RemoteMFD: true}}, gameActionsAllowed: true, session: &gameSession{protocol: protocolTelemetry}, availableActions: allowedGameActions, gameState: 3, gameConnected: true, gameFrameAt: time.Now()}
	a.gameCommandMu.Lock()
	issued := time.Now().Unix() - 12
	cmd := PendingGameCommand{ID: strings.Repeat("e", 32), ActionName: "v_lights_on", IssuedAt: issued}
	got := make(chan string, 1)
	go func() {
		got <- a.executeP2PCommand(cmd, func() bool { return true }, func(PendingGameCommand) error { t.Error("expired command reached RPC"); return nil })
	}()
	time.Sleep(time.Until(time.Unix(issued+13, 0)) + 20*time.Millisecond)
	a.gameCommandMu.Unlock()
	if status := <-got; status != "rejected" {
		t.Fatalf("expired while queued: %s", status)
	}
}

// Commands without a sender timestamp are never executed.
func TestP2PCommandWithoutTimestampRejected(t *testing.T) {
	now := time.Now()
	for _, wire := range []string{
		`{"type":"command","id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","action_name":"v_lights_on"}`,
		`{"type":"command","id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","action_name":"v_lights_on","issued_at":null}`,
	} {
		cmd, ok := decodeP2PCommand([]byte(wire))
		if ok && validateGameCommand(cmd, now) == nil {
			t.Fatalf("command without timestamp accepted: %s", wire)
		}
	}
}
