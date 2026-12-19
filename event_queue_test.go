package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestDurableEventQueueReloadAckAndIsolation(t *testing.T) {
	dir := t.TempDir()
	q, err := newEventQueue(dir, "https://example.test", 42)
	if err != nil {
		t.Fatal(err)
	}
	batch := []GameEventTelemetry{{Type: 3, At: 1710000000000}, {Type: 4, At: 1710000000100}, {Type: 6, At: 1710000000200}}
	if err = q.enqueue(batch); err != nil {
		t.Fatal(err)
	}
	stream, got := q.batch()
	if len(got) != 3 || got[0].Seq != 1 || got[2].Seq != 3 {
		t.Fatalf("initial: %+v", got)
	}
	reloaded, err := newEventQueue(dir, "https://example.test", 42)
	if err != nil {
		t.Fatal(err)
	}
	stream2, saved := reloaded.batch()
	if stream != stream2 || len(saved) != 3 || saved[2] != got[2] {
		t.Fatal("outbox was not preserved on restart")
	}
	if err = reloaded.ack(stream, 2); err != nil {
		t.Fatal(err)
	}
	if err = reloaded.ack(stream, 2); err != nil {
		t.Fatal("ack retry not idempotent", err)
	}
	_, remaining := reloaded.batch()
	if len(remaining) != 1 || remaining[0].Seq != 3 {
		t.Fatalf("incorrect acknowledgement: %+v", remaining)
	}
	if err = reloaded.enqueue([]GameEventTelemetry{{Type: 1, At: 1710000000500}}); err != nil {
		t.Fatal(err)
	}
	again, err := newEventQueue(dir, "https://example.test", 42)
	if err != nil {
		t.Fatal(err)
	}
	_, last := again.batch()
	if len(last) != 2 || last[0].Seq != 3 || last[1].Seq != 4 {
		t.Fatalf("monotonic seq lost: %+v", last)
	}
	other, err := newEventQueue(dir, "https://example.test", 43)
	if err != nil {
		t.Fatal(err)
	}
	otherStream, otherEvents := other.batch()
	if otherStream == stream || len(otherEvents) != 0 {
		t.Fatal("cross-user outbox leak")
	}
	if err = again.ack(otherStream, 4); err == nil {
		t.Fatal("accepted foreign stream ack")
	}
	if err = again.ack(stream, 100); err == nil {
		t.Fatal("accepted future ack")
	}
}

func TestEventQueueOverflowNoSilentTruncation(t *testing.T) {
	q, err := newEventQueue(t.TempDir(), "https://example.test", 1)
	if err != nil {
		t.Fatal(err)
	}
	many := make([]GameEventTelemetry, maxPendingGameEvents)
	for i := range many {
		many[i] = GameEventTelemetry{Type: 1, At: 1710000000000}
	}
	if err = q.enqueue(many); err != nil {
		t.Fatal(err)
	}
	if err = q.enqueue([]GameEventTelemetry{{Type: 2, At: 1710000000001}}); err != errEventQueueFull {
		t.Fatalf("expected explicit overflow error, got %v", err)
	}
	reloaded, err := newEventQueue(filepath.Dir(q.path), "https://example.test", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.state.Pending) != maxPendingGameEvents || reloaded.state.NextSeq != int64(maxPendingGameEvents+1) {
		t.Fatal("committed event lost or fabricated")
	}
}

func TestEventQueueCorruptionPreserved(t *testing.T) {
	dir := t.TempDir()
	q, err := newEventQueue(dir, "https://example.test", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(q.path, []byte(`{"stream":"corrupted"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = newEventQueue(dir, "https://example.test", 1); err == nil {
		t.Fatal("overwrote unreadable outbox")
	}
	raw, err := os.ReadFile(q.path)
	if err != nil || string(raw) != `{"stream":"corrupted"}` {
		t.Fatal("damaged file replaced")
	}
}

func TestEventOutboxTokenIdentity(t *testing.T) {
	if tokenUserID("42."+makeString('a', 64)) != 42 {
		t.Fatal("legitimate token not parsed")
	}
	for _, bad := range []string{"abc", "-1." + makeString('a', 64), "42." + makeString('z', 64)} {
		if tokenUserID(bad) != 0 {
			t.Fatalf("accepted %q", bad)
		}
	}
}
func makeString(ch byte, n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = ch
	}
	return string(b)
}

func TestEventQueueJSONWire(t *testing.T) {
	q, _ := newEventQueue(t.TempDir(), "https://example.test", 2)
	q.enqueue([]GameEventTelemetry{{Type: 3, At: 1710000000000}})
	_, events := q.batch()
	raw, _ := json.Marshal(events)
	var decoded []map[string]interface{}
	json.Unmarshal(raw, &decoded)
	for _, field := range []string{"seq", "type", "at"} {
		if _, ok := decoded[0][field]; !ok {
			t.Fatalf("missing wire field %s", field)
		}
	}
}

func TestDiscardPendingTelemetryEventsOnPrivacyOptOut(t *testing.T) {
	q, err := newEventQueue(t.TempDir(), "https://example.test", 8)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.enqueue([]GameEventTelemetry{{Type: 3, At: 100}}); err != nil {
		t.Fatal(err)
	}
	oldStream, oldEvents := q.batch()
	if len(oldEvents) != 1 {
		t.Fatalf("expected a queued event")
	}
	if err := q.dropPending(); err != nil {
		t.Fatal(err)
	}
	newStream, events := q.batch()
	if len(events) != 0 || newStream == oldStream {
		t.Fatalf("queued events were not discarded and stream rotated")
	}
	if err := q.enqueue([]GameEventTelemetry{{Type: 4, At: 200}}); err != nil {
		t.Fatal(err)
	}
	_, events = q.batch()
	if len(events) != 1 || events[0].Seq != 1 || events[0].Type != 4 {
		t.Fatalf("invalid queue after opt-out: %+v", events)
	}
}
