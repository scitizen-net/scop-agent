package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/scitizen-net/scop-agent/hpack"
)

type PendingGameCommand struct {
	ID         string `json:"id"`
	ActionName string `json:"action_name"`
	HoldMS     uint32 `json:"hold_ms"`
	IssuedAt   int64  `json:"issued_at"`
}

func validateGameCommand(cmd PendingGameCommand, now time.Time) error {
	_, known := allowedGameActions[cmd.ActionName]
	if !known {
		return errors.New("command not in local action allowlist")
	}
	if len(cmd.ID) != 32 || !isHex(cmd.ID) {
		return errors.New("invalid game command id")
	}
	if cmd.IssuedAt <= 0 || now.Unix() < cmd.IssuedAt-2 || now.Unix()-cmd.IssuedAt > 12 {
		return errors.New("expired game command")
	}
	if cmd.HoldMS > 10000 || (cmd.HoldMS != 0 && !allowedGameActions[cmd.ActionName]) {
		return errors.New("invalid command hold duration")
	}
	return nil
}

type gameActionStatusError struct{ Code uint64 }

// TriggerGameActionStatus names from the official api.proto.
var gameActionStatusNames = map[uint64]string{
	2: "UNKNOWN_ACTION",
	3: "MAP_INACTIVE",
	4: "RATE_LIMITED",
	5: "FAILED",
	6: "HOLD_NOT_ALLOWED",
	7: "FILTERED",
}

func (e gameActionStatusError) Error() string {
	name := gameActionStatusNames[e.Code]
	if name == "" {
		name = "UNSPECIFIED"
	}
	return fmt.Sprintf("game refused action (status=%d %s)", e.Code, name)
}

// A separate, single-use native gRPC unary call. Never accept a command from
// the server as an executable, URL, path, or protobuf payload: only compiled-in
// action identifiers can reach the game. No arbitrary host is configurable.
func (a *Application) triggerGameAction(cmd PendingGameCommand) error {
	a.mu.RLock()
	session := a.session
	holdable, listed := a.availableActions[cmd.ActionName]
	ready := session != nil && session.protocol == protocolTelemetry && a.gameStatusLocked(time.Now()) == gameInGame && a.config.Token != "" && a.gameActionsAllowed && cmd.IssuedAt > a.gameSince.Unix()
	a.mu.RUnlock()
	if !ready || !listed || (cmd.HoldMS > 0 && !holdable) || !gameAllowsActions(session.install) {
		return errNoSession
	}
	if err := validateGameCommand(cmd, time.Now()); err != nil {
		return err
	}
	request := make([]byte, 0, 72)
	request = append(request, 0x0a)
	request = binary.AppendUvarint(request, uint64(len(cmd.ActionName)))
	request = append(request, cmd.ActionName...)
	if cmd.HoldMS > 0 {
		request = append(request, 0x10)
		request = binary.AppendUvarint(request, uint64(cmd.HoldMS))
	}
	result, err := session.unary("/sc.game.telemetry.v1.GameTelemetryService/TriggerGameAction", request)
	if err != nil {
		return err
	}
	fields, err := fields(result)
	if err != nil {
		return fmt.Errorf("invalid game action reply: %w", err)
	}
	status, ok := fields[1]
	if !ok || status.typ != 0 {
		return errors.New("game returned an invalid action status")
	}
	if status.u != 1 {
		return gameActionStatusError{Code: status.u}
	}
	return nil
}

func (s *gameSession) unary(method string, message []byte) ([]byte, error) {
	if s.protocol != protocolTelemetry {
		return nil, errNoSession
	}
	conn, closeConn, err := s.dial()
	if err != nil {
		return nil, err
	}
	defer closeConn()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	return consumeUnaryRPC(conn, method, message, s.passphrase)
}
func consumeUnaryRPC(conn net.Conn, method string, message []byte, auth ...string) ([]byte, error) {
	if !strings.HasPrefix(method, "/sc.game.telemetry.v1.GameTelemetryService/") {
		return nil, errors.New("invalid gRPC service")
	}
	if len(message) > 4096 {
		return nil, errors.New("game request exceeds limit")
	}
	if _, err := conn.Write([]byte("PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n")); err != nil {
		return nil, err
	}
	if err := writeFrame(conn, 4, 0, 0, nil); err != nil {
		return nil, err
	}
	var headers bytes.Buffer
	enc := hpack.NewEncoder(&headers)
	for _, kv := range [][2]string{{":method", "POST"}, {":scheme", "http"}, {":path", method}, {":authority", grpcPort}, {"content-type", "application/grpc"}, {"te", "trailers"}, {"user-agent", "SCOPAgent/" + appVersion}} {
		if err := enc.WriteField(hpack.HeaderField{Name: kv[0], Value: kv[1]}); err != nil {
			return nil, err
		}
	}
	if len(auth) > 0 {
		if err := writeAuth(enc, auth[0]); err != nil {
			return nil, err
		}
	}
	if err := writeFrame(conn, 1, 4, 1, headers.Bytes()); err != nil {
		return nil, err
	}
	packet := make([]byte, 5+len(message))
	binary.BigEndian.PutUint32(packet[1:5], uint32(len(message)))
	copy(packet[5:], message)
	if err := writeFrame(conn, 0, 1, 1, packet); err != nil {
		return nil, err
	}
	var httpCode, ctype, grpcStatus string
	headerSeen, continuation := false, false
	var headerBlock, body []byte
	decoder := hpack.NewDecoder(8192, func(f hpack.HeaderField) {
		switch f.Name {
		case ":status":
			httpCode = f.Value
		case "content-type":
			ctype = f.Value
		case "grpc-status":
			grpcStatus = f.Value
		}
	})
	decoder.SetMaxStringLength(8192)
	for {
		typ, flags, stream, data, err := readHTTP2Frame(conn)
		if err != nil {
			return nil, err
		}
		if continuation && (typ != 9 || stream != 1) {
			return nil, errors.New("invalid gRPC header continuation")
		}
		switch typ {
		case 4:
			if stream != 0 {
				return nil, errors.New("invalid settings")
			}
			if flags&1 == 0 {
				if err := writeFrame(conn, 4, 1, 0, nil); err != nil {
					return nil, err
				}
			}
		case 6:
			if stream != 0 || len(data) != 8 {
				return nil, errors.New("invalid gRPC ping")
			}
			if flags&1 == 0 {
				if err := writeFrame(conn, 6, 1, 0, data); err != nil {
					return nil, err
				}
			}
		case 1, 9:
			if stream != 1 || (typ == 9 && !continuation) {
				return nil, errors.New("unexpected gRPC response headers")
			}
			if typ == 1 && flags&0x20 != 0 {
				if len(data) < 5 {
					return nil, errors.New("short priority")
				}
				data = data[5:]
			}
			if typ == 1 && flags&0x8 != 0 {
				if len(data) < 1 || int(data[0]) >= len(data) {
					return nil, errors.New("short padding")
				}
				data = data[1 : len(data)-int(data[0])]
			}
			headerBlock = append(headerBlock, data...)
			if len(headerBlock) > 32768 {
				return nil, errors.New("excessive headers")
			}
			continuation = flags&4 == 0
			if !continuation {
				if _, err := decoder.Write(headerBlock); err != nil {
					return nil, err
				}
				if err := decoder.Close(); err != nil {
					return nil, err
				}
				headerBlock = nil
				if !headerSeen {
					if httpCode != "200" || !strings.HasPrefix(ctype, "application/grpc") {
						return nil, fmt.Errorf("gRPC refused request: %s", httpCode)
					}
					headerSeen = true
				}
				if flags&1 != 0 {
					return unaryResult(body, grpcStatus)
				}
			}
		case 0:
			if stream != 1 {
				continue
			}
			if !headerSeen {
				return nil, errors.New("gRPC response before headers")
			}
			if flags&8 != 0 {
				if len(data) == 0 || int(data[0]) >= len(data) {
					return nil, errors.New("invalid padding")
				}
				data = data[1 : len(data)-int(data[0])]
			}
			body = append(body, data...)
			if len(body) > 65536 {
				return nil, errors.New("gRPC unary reply too large")
			}
			if flags&1 != 0 {
				return unaryResult(body, grpcStatus)
			}
		case 3, 7:
			return nil, errors.New("game closed gRPC command stream")
		}
	}
}
func unaryResult(body []byte, status string) ([]byte, error) {
	if status != "0" {
		if status == "16" {
			return nil, errPassphrase
		}
		return nil, errors.New("game refused command RPC")
	}
	if len(body) < 5 || body[0] != 0 {
		return nil, errors.New("invalid gRPC reply")
	}
	length := int(binary.BigEndian.Uint32(body[1:5]))
	if length != len(body)-5 {
		return nil, errors.New("invalid gRPC reply size")
	}
	return body[5:], nil
}

func (a *Application) actionsReady() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.gameActionsAllowed && a.gameConnected && a.session != nil && a.session.protocol == protocolTelemetry && len(a.availableActions) > 0
}
func (a *Application) runNextGameCommand() int {
	cfg := a.getConfig()
	if cfg.Token == "" || !a.actionsReady() || a.gameStatus() != gameInGame {
		return 0
	}
	result, code, err := a.request("POST", "/wp-json/sccnc/v1/copilot/command-next", nil, true)
	if err != nil {
		logLine("command poll: " + err.Error())
		return code
	}
	if len(result["command"]) == 0 || string(result["command"]) == "null" {
		return code
	}
	var cmd PendingGameCommand
	if err := json.Unmarshal(result["command"], &cmd); err != nil {
		logLine("command: invalid queued data")
		return code
	}
	status := "rejected"
	var gameStatus uint64
	if err := validateGameCommand(cmd, time.Now()); err != nil {
		logLine("command: " + err.Error())
	} else if a.gameStatus() != gameInGame || !a.actionsReady() {
		logLine("command: game or user permission no longer active")
	} else {
		status = "failed"
		// HTTPS queue semantics: never reject an already
		// accepted command because a different MFD just sent another one.
		// Serialize only the game API call shared with the new P2P transport.
		a.gameCommandMu.Lock()
		actionErr := a.triggerGameAction(cmd)
		a.lastGameCommandAt = time.Now()
		a.gameCommandMu.Unlock()
		if err := actionErr; err != nil {
			var refused gameActionStatusError
			if errors.As(err, &refused) {
				gameStatus = refused.Code
			} else {
				status = "unavailable"
			}
			logLine("command: game did not accept " + cmd.ActionName + ": " + err.Error())
		} else {
			status = "ok"
			gameStatus = 1
			logLine("command: game accepted " + cmd.ActionName)
		}
	}
	// Acknowledgement failure is *not* a reason to run the action again.
	_, ackCode, ackErr := a.request("POST", "/wp-json/sccnc/v1/copilot/command-ack", map[string]interface{}{"id": cmd.ID, "status": status, "game_status": gameStatus}, true)
	if ackErr != nil {
		logLine("command acknowledgement: " + ackErr.Error())
	}
	if ackCode == 401 {
		return 401
	}
	return code
}

func (a *Application) runCommandPoller() {
	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()
	for range ticker.C {
		if !a.dataSharingEnabled() {
			continue
		}
		if code := a.runNextGameCommand(); code == 401 {
			a.revoke()
		}
	}
}
