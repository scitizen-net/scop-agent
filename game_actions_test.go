package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/scitizen-net/scop-agent/hpack"
)

func TestGameActionAllowlistAndGamePermission(t *testing.T) {
	if len(allowedGameActions) != 191 {
		t.Fatalf("missing game actions: %d", len(allowedGameActions))
	}
	for _, action := range []string{"v_eject", "v_self_destruct", "v_power_set_off", "v_toggle_qdrive_engagement"} {
		if _, ok := allowedGameActions[action]; !ok {
			t.Fatalf("known game action %s rejected", action)
		}
	}
	cmd := PendingGameCommand{ID: strings.Repeat("a", 32), ActionName: "v_lights_on", IssuedAt: time.Now().Unix()}
	if err := validateGameCommand(cmd, time.Now()); err != nil {
		t.Fatal(err)
	}
	cmd.ActionName = "../../bin/sh"
	if err := validateGameCommand(cmd, time.Now()); err == nil {
		t.Fatal("arbitrary command allowed")
	}
	cmd.ActionName = "v_self_destruct"
	if err := validateGameCommand(cmd, time.Now()); err != nil {
		t.Fatal("known game action rejected: " + err.Error())
	}
	cmd.IssuedAt = time.Now().Add(-time.Minute).Unix()
	if err := validateGameCommand(cmd, time.Now()); err == nil {
		t.Fatal("stale command accepted")
	}
	if (&Application{}).actionsReady() {
		t.Fatal("no game permission")
	}
}
func TestGameUnaryGRPCResponseAndRejection(t *testing.T) {
	for _, status := range []byte{1, 7} {
		client, server := net.Pipe()
		done := make(chan error, 1)
		go func() {
			defer server.Close()
			preface := make([]byte, 24)
			if _, err := io.ReadFull(server, preface); err != nil {
				done <- err
				return
			}
			if string(preface) != "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n" {
				done <- errors.New("bad preface")
				return
			}
			for i := 0; i < 3; i++ {
				typ, _, stream, _, err := readHTTP2Frame(server)
				if err != nil {
					done <- err
					return
				}
				if i == 2 && (typ != 0 || stream != 1) {
					done <- errors.New("request not unary DATA stream 1")
					return
				}
			}
			var hb bytes.Buffer
			enc := hpack.NewEncoder(&hb)
			for _, p := range [][2]string{{":status", "200"}, {"content-type", "application/grpc"}} {
				if err := enc.WriteField(hpack.HeaderField{Name: p[0], Value: p[1]}); err != nil {
					done <- err
					return
				}
			}
			if err := writeFrame(server, 1, 4, 1, hb.Bytes()); err != nil {
				done <- err
				return
			}
			msg := []byte{0x08, status}
			data := make([]byte, 5+len(msg))
			binary.BigEndian.PutUint32(data[1:5], uint32(len(msg)))
			copy(data[5:], msg)
			if err := writeFrame(server, 0, 0, 1, data); err != nil {
				done <- err
				return
			}
			hb.Reset()
			if err := enc.WriteField(hpack.HeaderField{Name: "grpc-status", Value: "0"}); err != nil {
				done <- err
				return
			}
			done <- writeFrame(server, 1, 5, 1, hb.Bytes())
		}()
		_ = client.SetDeadline(time.Now().Add(2 * time.Second))
		result, err := consumeUnaryRPC(client, "/sc.game.telemetry.v1.GameTelemetryService/TriggerGameAction", []byte{0x0a, 1, 'a'})
		client.Close()
		if err != nil {
			t.Fatalf("status %d: %s", status, err)
		}
		if len(result) != 2 || result[1] != status {
			t.Fatalf("reply status %d: %v", status, result)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

func TestGameActionStatusErrorNamesTheReason(t *testing.T) {
	for code, want := range map[uint64]string{
		0:  "game refused action (status=0 UNSPECIFIED)",
		3:  "game refused action (status=3 MAP_INACTIVE)",
		4:  "game refused action (status=4 RATE_LIMITED)",
		7:  "game refused action (status=7 FILTERED)",
		99: "game refused action (status=99 UNSPECIFIED)",
	} {
		if got := (gameActionStatusError{Code: code}).Error(); got != want {
			t.Errorf("status %d: got %q, want %q", code, got, want)
		}
	}
}
