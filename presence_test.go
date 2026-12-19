package main

import (
	"bytes"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/scitizen-net/scop-agent/hpack"
)

func TestPresenceTransitionsAndNoStaleMetrics(t *testing.T) {
	a := &Application{metrics: make(map[string]interface{}), metricAt: make(map[string]time.Time), config: AppConfig{Settings: defaultSettings()}}
	if got := a.gameStatus(); got != gameOffline {
		t.Fatalf("initial state: %s", got)
	}
	a.setGameConnected(true)
	if got := a.gameStatus(); got != gameMainMenu {
		t.Fatalf("connected without frames: %s", got)
	}
	a.recordGameFrame(map[string]interface{}{})
	if got := a.gameStatus(); got != gameInGame {
		t.Fatalf("empty Protobuf frame must mean in_game: %s", got)
	}
	a.recordGameFrame(map[string]interface{}{"speed": float64(132)})
	_, metrics, state, online := a.renderSnapshot()
	if !online || state != gameInGame || metrics["speed"] != float64(132) {
		t.Fatalf("active telemetry: %s %v %v", state, online, metrics)
	}
	a.mu.Lock()
	a.gameFrameAt = time.Now().Add(-6 * time.Second)
	a.mu.Unlock()
	if got := a.gameStatus(); got != gameMainMenu {
		t.Fatalf("silent stream must mean menu: %s", got)
	}
	_, _, _, online = a.renderSnapshot()
	if online {
		t.Fatal("stale metrics may not be shown in menu")
	}
	a.recordGameFrame(map[string]interface{}{"speed": float64(55)})
	if got := a.gameStatus(); got != gameInGame {
		t.Fatalf("game did not resume: %s", got)
	}
	a.setGameConnected(false)
	if got := a.gameStatus(); got != gameOffline {
		t.Fatalf("disconnect: %s", got)
	}
	_, metrics, _, _ = a.renderSnapshot()
	if len(metrics) != 0 {
		t.Fatalf("stale metrics after disconnect: %v", metrics)
	}
	a.setGameConnected(true)
	if got := a.gameStatus(); got != gameMainMenu {
		t.Fatalf("reconnect: %s", got)
	}
}

func TestGrpcQuietMenuAndLaterTelemetry(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	serverErr := make(chan error, 1)
	go func() {
		defer server.Close()
		preface := make([]byte, 24)
		if _, err := io.ReadFull(server, preface); err != nil {
			serverErr <- err
			return
		}
		if string(preface) != "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n" {
			serverErr <- io.ErrUnexpectedEOF
			return
		}
		for n := 0; n < 3; n++ {
			if _, _, _, _, err := readHTTP2Frame(server); err != nil {
				serverErr <- err
				return
			}
		}
		var hdr bytes.Buffer
		encoder := hpack.NewEncoder(&hdr)
		for _, kv := range [][2]string{{":status", "200"}, {"content-type", "application/grpc"}} {
			if err := encoder.WriteField(hpack.HeaderField{Name: kv[0], Value: kv[1]}); err != nil {
				serverErr <- err
				return
			}
		}
		if err := writeFrame(server, 1, 4, 1, hdr.Bytes()); err != nil {
			serverErr <- err
			return
		}
		// The service is alive but produces no Protobuf events, as at the menu.
		time.Sleep(140 * time.Millisecond)
		payload := []byte{0x00, 0x00, 0x00, 0x00, 0x01, 0x01}
		if err := writeFrame(server, 0, 0, 1, payload); err != nil {
			serverErr <- err
			return
		}
		// Read WINDOW_UPDATE frames to unblock the client using net.Pipe.
		for n := 0; n < 2; n++ {
			if _, _, _, _, err := readHTTP2Frame(server); err != nil {
				serverErr <- err
				return
			}
		}
		serverErr <- nil
	}()
	connected := make(chan struct{}, 1)
	frames := make(chan []byte, 1)
	done := make(chan error, 1)
	go func() {
		done <- consumeTelemetry(client, func() { connected <- struct{}{} }, func(raw []byte) { frames <- append([]byte(nil), raw...) })
	}()
	select {
	case <-connected:
	case <-time.After(time.Second):
		t.Fatal("service did not connect")
	}
	select {
	case e := <-done:
		t.Fatalf("silent service should not disconnect: %v", e)
	case <-time.After(70 * time.Millisecond):
	}
	select {
	case frame := <-frames:
		if len(frame) != 1 || frame[0] != 1 {
			t.Fatalf("bad frame: %v", frame)
		}
	case <-time.After(time.Second):
		t.Fatal("did not resume telemetry after idle")
	}
	if err := <-serverErr; err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("did not notice actual connection close")
	}
}

func TestGrpcRejectedResponse(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	go func() {
		defer server.Close()
		preface := make([]byte, 24)
		if _, err := io.ReadFull(server, preface); err != nil {
			return
		}
		for n := 0; n < 3; n++ {
			if _, _, _, _, err := readHTTP2Frame(server); err != nil {
				return
			}
		}
		var h bytes.Buffer
		enc := hpack.NewEncoder(&h)
		enc.WriteField(hpack.HeaderField{Name: ":status", Value: "404"})
		enc.WriteField(hpack.HeaderField{Name: "content-type", Value: "text/plain"})
		_ = writeFrame(server, 1, 4, 1, h.Bytes())
	}()
	err := consumeTelemetry(client, func() {}, func([]byte) {})
	if err == nil || !strings.Contains(err.Error(), "status=\"404\"") {
		t.Fatalf("missing HTTP response diagnostics: %v", err)
	}
}

func TestGrpcNonzeroStatusIsNotMainMenu(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	go func() {
		defer server.Close()
		preface := make([]byte, 24)
		if _, err := io.ReadFull(server, preface); err != nil {
			return
		}
		for n := 0; n < 3; n++ {
			if _, _, _, _, err := readHTTP2Frame(server); err != nil {
				return
			}
		}
		var h bytes.Buffer
		enc := hpack.NewEncoder(&h)
		for _, kv := range [][2]string{{":status", "200"}, {"content-type", "application/grpc"}, {"grpc-status", "7"}, {"grpc-message", "access denied"}} {
			if err := enc.WriteField(hpack.HeaderField{Name: kv[0], Value: kv[1]}); err != nil {
				return
			}
		}
		_ = writeFrame(server, 1, 5, 1, h.Bytes())
	}()
	err := consumeTelemetry(client, func() {}, func([]byte) { t.Fatal("no valid gRPC response frames expected") })
	if err == nil || !strings.Contains(err.Error(), "gRPC status=7") {
		t.Fatalf("missing gRPC trailer failure: %v", err)
	}
}
