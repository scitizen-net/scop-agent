package main

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func pbVarint(number int, value uint64) []byte {
	out := binary.AppendUvarint(nil, uint64(number)<<3)
	return binary.AppendUvarint(out, value)
}

func pbBytes(number int, value []byte) []byte {
	return appendLengthField(nil, number, value)
}

func contractFrame(revision uint64, details []byte, withContract bool) []byte {
	state := pbVarint(4, 1250) // uec_balance
	if withContract {
		contract := []byte{}
		if revision != 0 {
			contract = pbVarint(1, revision)
		}
		if details != nil {
			contract = append(contract, pbBytes(2, details)...)
		}
		state = append(state, pbBytes(7, contract)...)
	}
	state = append(state, pbBytes(9, []byte("Pilot"))...) // player_name after the contract
	actor := pbBytes(2, state)
	frame := pbBytes(1, pbVarint(1, 7)) // header.sequence
	return append(frame, pbBytes(6, actor)...)
}

func contractDetails(title string, completed uint64) []byte {
	d := pbBytes(2, []byte(title))
	d = append(d, pbBytes(3, []byte("Wikelo"))...)
	d = append(d, pbBytes(4, pbBytes(1, []byte("Reach the outpost")))...)
	return append(d, pbVarint(5, completed)...)
}

var contractTestCatalog = []MetricSpec{
	{Key: "uec_balance", Group: "wallet", Path: []int{6, 2, 4}, Kind: "int64"},
	{Key: "player_name", Group: "character", Path: []int{6, 2, 9}, Kind: "string", Explicit: true},
	{Key: "contract_title", Group: "character", Path: []int{6, 2, 7, 2, 2}, Kind: "string", Explicit: true},
	{Key: "contract_giver", Group: "character", Path: []int{6, 2, 7, 2, 3}, Kind: "string", Explicit: true},
	{Key: "contract_objective", Group: "character", Path: []int{6, 2, 7, 2, 4, 1}, Kind: "string", Explicit: true},
	{Key: "contract_completed", Group: "character", Path: []int{6, 2, 7, 2, 5}, Kind: "int64", Explicit: true},
}

func TestContractDetailsSurviveRevisionOnlyFrames(t *testing.T) {
	var cache contractCache
	full := contractFrame(3, contractDetails("Bounty", 1), true)
	if got := cache.apply(full); !bytes.Equal(got, full) {
		t.Fatal("a frame that carries details must pass through unchanged")
	}
	for i := 0; i < 3; i++ {
		frame := cache.apply(contractFrame(3, nil, true))
		m := telemetryMessages.decodeMetrics(frame, contractTestCatalog)
		if m["contract_title"] != "Bounty" || m["contract_giver"] != "Wikelo" || m["contract_objective"] != "Reach the outpost" || m["contract_completed"] != int64(1) {
			t.Fatalf("frame %d: cached contract not restored: %#v", i, m)
		}
		if m["uec_balance"] != int64(1250) || m["player_name"] != "Pilot" {
			t.Fatalf("frame %d: neighbouring fields changed: %#v", i, m)
		}
		snap := telemetryMessages.snapshot(frame)
		found := false
		for _, entry := range snap.Entries {
			if entry.Path == "actor.state.tracked_contract.details.title" && entry.Value == "Bounty" {
				found = true
			}
		}
		if snap.Error != "" || !found {
			t.Fatalf("frame %d: Telemetry tab snapshot misses the contract: %#v", i, snap)
		}
	}
}

func TestContractCacheDropsStaleDetails(t *testing.T) {
	var cache contractCache
	cache.apply(contractFrame(3, contractDetails("Bounty", 1), true))

	// A new revision without its details must not show the previous contract.
	m := telemetryMessages.decodeMetrics(cache.apply(contractFrame(4, nil, true)), contractTestCatalog)
	if _, ok := m["contract_title"]; ok {
		t.Fatalf("new revision showed old details: %#v", m)
	}
	m = telemetryMessages.decodeMetrics(cache.apply(contractFrame(3, nil, true)), contractTestCatalog)
	if _, ok := m["contract_title"]; ok {
		t.Fatalf("cleared cache came back: %#v", m)
	}

	// Updated details for the next revision replace the cache.
	cache.apply(contractFrame(5, contractDetails("Delivery", 2), true))
	m = telemetryMessages.decodeMetrics(cache.apply(contractFrame(5, nil, true)), contractTestCatalog)
	if m["contract_title"] != "Delivery" || m["contract_completed"] != int64(2) {
		t.Fatalf("new revision not cached: %#v", m)
	}

	// No tracked contract in the actor state: forget it.
	cache.apply(contractFrame(0, nil, false))
	m = telemetryMessages.decodeMetrics(cache.apply(contractFrame(5, nil, true)), contractTestCatalog)
	if _, ok := m["contract_title"]; ok {
		t.Fatalf("untracked contract came back: %#v", m)
	}
}

func TestContractCacheKeepsFramesWithoutActorState(t *testing.T) {
	var cache contractCache
	cache.apply(contractFrame(0, contractDetails("Salvage", 0), true)) // revision 0 is encoded as absent
	vehicleOnly := pbBytes(3, pbBytes(2, pbBytes(1, []byte("Cutter"))))
	if got := cache.apply(vehicleOnly); !bytes.Equal(got, vehicleOnly) {
		t.Fatal("frame without actor changed")
	}
	m := telemetryMessages.decodeMetrics(cache.apply(contractFrame(0, nil, true)), contractTestCatalog)
	if m["contract_title"] != "Salvage" {
		t.Fatalf("revision 0 details not kept across a frame without actor: %#v", m)
	}
	if got := cache.apply([]byte{0xff}); !bytes.Equal(got, []byte{0xff}) {
		t.Fatal("malformed frame must pass through")
	}
}
