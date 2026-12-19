package main

import (
	"encoding/json"
	"strings"
	"time"
)

// The same 12-second age / 2-second future tolerance as the HTTPS queue
// applies to the original issue time, not the time the desktop received it.
const p2pCommandProtocol = "sccnc-command-v2"

type p2pCommand struct {
	Type       string          `json:"type"`
	ID         string          `json:"id"`
	ActionName string          `json:"action_name"`
	HoldMS     uint32          `json:"hold_ms"`
	IssuedAt   json.RawMessage `json:"issued_at"`
}

func decodeP2PCommand(raw []byte) (PendingGameCommand, bool) {
	var cmd p2pCommand
	if len(raw) > 512 || json.Unmarshal(raw, &cmd) != nil || cmd.Type != "command" || len(cmd.ID) != 32 || !isHex(cmd.ID) {
		return PendingGameCommand{}, false
	}
	issuedAt := int64(0)
	if cmd.IssuedAt != nil {
		if json.Unmarshal(cmd.IssuedAt, &issuedAt) != nil {
			return PendingGameCommand{}, false
		}
	}
	return PendingGameCommand{ID: cmd.ID, ActionName: cmd.ActionName, HoldMS: cmd.HoldMS, IssuedAt: issuedAt}, true
}

// Shared across all direct MFDs, including reconnects. A syntactically valid,
// fresh request consumes its ID before permission/rate checks and before the
// RPC: a refused command or uncertain RPC outcome must not be retried by replay.
// Retain IDs longer than the full validation window. Never evict a live ID
// to make space; refuse new commands if the bounded cache is full.
const p2pReplayRetention = 30 * time.Second
const p2pReplayLimit = 2048

type p2pCommandReplayGuard struct {
	seen map[string]time.Time
}

// Caller holds Application.gameCommandMu and has already validated freshness.
func (g *p2pCommandReplayGuard) reserve(id string, now time.Time) bool {
	if g.seen == nil {
		g.seen = make(map[string]time.Time)
	}
	for key, until := range g.seen {
		if !now.Before(until) {
			delete(g.seen, key)
		}
	}
	id = strings.ToLower(id)
	if _, exists := g.seen[id]; exists || len(g.seen) >= p2pReplayLimit {
		return false
	}
	g.seen[id] = now.Add(p2pReplayRetention)
	return true
}
