package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// EventQueue is a per-site/per-WordPress-user durable, ordered outbox. A server
// acknowledgement is the only reason to remove an event. Its identity remains
// stable across application and game restarts, but not across user accounts.
var errEventQueueFull = errors.New("event queue full; events not accepted")

const maxPendingGameEvents = 4096
const maxUploadGameEvents = 64

type QueuedGameEvent struct {
	Channel string `json:"game_channel,omitempty"`
	Build   string `json:"game_build,omitempty"`
	Seq     int64  `json:"seq"`
	Type    int64  `json:"type"`
	At      int64  `json:"at"`
}
type eventQueueState struct {
	Stream  string            `json:"stream"`
	NextSeq int64             `json:"next_seq"`
	Pending []QueuedGameEvent `json:"pending"`
}
type EventQueue struct {
	userID          int
	server          string
	mu              sync.Mutex
	path            string
	state           eventQueueState
	lastOverflowLog time.Time
}

// The claimed uid is not trusted for authorizing anything; the WordPress
// API still authenticates the bearer token before accepting an event. It is
// only used to select a private local spool immediately at startup/pairing.
func tokenUserID(token string) int {
	prefix, digest, found := strings.Cut(token, ".")
	if !found || len(digest) != 64 {
		return 0
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return 0
	}
	id, err := strconv.Atoi(prefix)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

// Requires Application.mu when invoked after startup.
func (a *Application) bindEventOutbox(userID int) {
	queueID := a.config.Server + ":" + strconv.Itoa(userID)
	if queueID == a.eventQueueID && a.eventQueue != nil {
		return
	}
	queue, err := newEventQueue(filepath.Dir(a.configPath), a.config.Server, userID)
	if err != nil {
		logLine("event outbox unavailable: " + err.Error())
		a.eventQueue = nil
	} else {
		a.eventQueue = queue
	}
	a.eventQueueID = queueID
}

func newEventQueue(configDir, server string, userID int) (*EventQueue, error) {
	if userID <= 0 || server == "" {
		return nil, errors.New("missing verified user context")
	}
	hash := sha256.Sum256([]byte(server + "\x00" + fmt.Sprint(userID)))
	q := &EventQueue{userID: userID, server: server, path: filepath.Join(configDir, "events-"+hex.EncodeToString(hash[:12])+".json")}
	raw, err := os.ReadFile(q.path)
	if err == nil {
		if len(raw) > 1024*1024 || json.Unmarshal(raw, &q.state) != nil || !validEventQueueState(q.state) {
			return nil, fmt.Errorf("invalid event queue %s (preserved for recovery)", q.path)
		}
		return q, nil
	}
	if !os.IsNotExist(err) {
		return nil, err
	}
	stream := make([]byte, 16)
	if _, err = rand.Read(stream); err != nil {
		return nil, err
	}
	q.state = eventQueueState{Stream: hex.EncodeToString(stream), NextSeq: 1, Pending: []QueuedGameEvent{}}
	if err = q.persist(q.state); err != nil {
		return nil, err
	}
	return q, nil
}

func validEventQueueState(state eventQueueState) bool {
	if len(state.Stream) != 32 || state.NextSeq < 1 || len(state.Pending) > maxPendingGameEvents {
		return false
	}
	if _, err := hex.DecodeString(state.Stream); err != nil {
		return false
	}
	previous := int64(0)
	for _, event := range state.Pending {
		if event.Seq <= previous || event.Seq >= state.NextSeq || event.Type < 0 || event.Type > 255 || event.At < 0 {
			return false
		}
		if previous != 0 && event.Seq != previous+1 {
			return false
		}
		previous = event.Seq
	}
	return true
}

func (q *EventQueue) persist(state eventQueueState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	tmp := q.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	if err = os.Rename(tmp, q.path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// Events are committed to disk before they can be transmitted. Overflows are
// explicitly reported; the already committed outbox is never truncated.
func (q *EventQueue) enqueue(events []GameEventTelemetry, source ...gameInstallation) error {
	if len(events) == 0 {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(events) > maxPendingGameEvents-len(q.state.Pending) {
		if time.Since(q.lastOverflowLog) > 10*time.Second {
			logLine(fmt.Sprintf("EVENT QUEUE FULL: %d pending, %d new events cannot be stored; check website connection", len(q.state.Pending), len(events)))
			q.lastOverflowLog = time.Now()
		}
		return errEventQueueFull
	}
	next := q.state
	next.Pending = append([]QueuedGameEvent(nil), q.state.Pending...)
	var g gameInstallation
	if len(source) > 0 {
		g = source[0]
	}
	for _, event := range events {
		next.Pending = append(next.Pending, QueuedGameEvent{Channel: g.Channel, Build: g.Build, Seq: next.NextSeq, Type: event.Type, At: event.At})
		next.NextSeq++
	}
	if err := q.persist(next); err != nil {
		return fmt.Errorf("durable event write: %w", err)
	}
	q.state = next
	return nil
}

// Opting out must not defer sensitive game events for a later upload.
// Rotate the stream when clearing pending events so there is no sequence gap
// against the server's last acknowledged event for the previous stream.
func (q *EventQueue) dropPending() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.state.Pending) == 0 {
		return nil
	}
	stream := make([]byte, 16)
	if _, err := rand.Read(stream); err != nil {
		return err
	}
	next := eventQueueState{Stream: hex.EncodeToString(stream), NextSeq: 1, Pending: []QueuedGameEvent{}}
	if err := q.persist(next); err != nil {
		return fmt.Errorf("discard unsent events: %w", err)
	}
	q.state = next
	return nil
}

func (q *EventQueue) batch() (string, []QueuedGameEvent) {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := len(q.state.Pending)
	if n > maxUploadGameEvents {
		n = maxUploadGameEvents
	}
	return q.state.Stream, append([]QueuedGameEvent(nil), q.state.Pending[:n]...)
}

func (q *EventQueue) ack(stream string, seq int64) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if stream != q.state.Stream || seq < 0 || seq >= q.state.NextSeq {
		return errors.New("invalid event acknowledgement")
	}
	index := 0
	for index < len(q.state.Pending) && q.state.Pending[index].Seq <= seq {
		index++
	}
	if index == 0 {
		return nil
	}
	next := q.state
	next.Pending = append([]QueuedGameEvent{}, next.Pending[index:]...)
	if err := q.persist(next); err != nil {
		return err
	}
	q.state = next
	return nil
}

// Website commits an entire ordered batch atomically and responds with the
// highest durable sequence. The same batch may be replayed after a lost reply.
func (a *Application) syncQueuedEvents(q *EventQueue) int {
	cfg := a.getConfig()
	if cfg.Server != q.server || tokenUserID(cfg.Token) != q.userID {
		return 0
	}
	stream, events := q.batch()
	if len(events) == 0 {
		return 0
	}
	a.mu.RLock()
	scoped := a.scopedTelemetry
	a.mu.RUnlock()
	if !scoped {
		return 0
	}
	response, code, err := a.request("POST", "/wp-json/sccnc/v1/copilot/events", map[string]interface{}{
		"stream": stream, "events": events,
	}, true, cfg.Token)
	if code == 401 && a.getConfig().Token != cfg.Token {
		return 0
	}
	if err != nil {
		logLine("event sync: " + err.Error())
		return code
	}
	if response["disabled"] != nil {
		return code
	} // Server privacy setting changed mid-request.
	var acknowledged int64
	if err := json.Unmarshal(response["ack"], &acknowledged); err != nil {
		logLine("event sync: missing or invalid server acknowledgement")
		return code
	}
	if err := q.ack(stream, acknowledged); err != nil {
		logLine("event sync: failed to persist acknowledgement: " + err.Error())
	}
	return code
}
