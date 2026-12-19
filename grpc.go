package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"

	"github.com/scitizen-net/scop-agent/hpack"
)

const telemetryMethod = "/sc.game.telemetry.v1.GameTelemetryService/TelemetryStream"
const grpcPort = "127.0.0.1:2942" // Fixed local telemetry service address.

func writeFrame(w io.Writer, typ, flags uint8, stream uint32, data []byte) error {
	if len(data) > 0xffffff {
		return errors.New("HTTP2 frame too large")
	}
	header := make([]byte, 9)
	header[0] = byte(len(data) >> 16)
	header[1] = byte(len(data) >> 8)
	header[2] = byte(len(data))
	header[3] = typ
	header[4] = flags
	binary.BigEndian.PutUint32(header[5:], stream&0x7fffffff)
	if _, e := w.Write(header); e != nil {
		return e
	}
	if len(data) > 0 {
		_, e := w.Write(data)
		return e
	}
	return nil
}
func writeAuth(enc *hpack.Encoder, pass string) error {
	if pass == "" {
		return nil
	}
	if !validPassphrase(pass) {
		return errPassphrase
	}
	return enc.WriteField(hpack.HeaderField{Name: "authorization", Value: "Bearer " + pass, Sensitive: true})
}
func openTelemetry(conn net.Conn, pass string) error {
	if _, e := conn.Write([]byte("PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n")); e != nil {
		return e
	}
	settings := []byte{0, 4, 0, 0, 0xff, 0xff} // Larger receive window, <= 65535 at start.
	if e := writeFrame(conn, 4, 0, 0, settings); e != nil {
		return e
	}
	var header bytes.Buffer
	enc := hpack.NewEncoder(&header)
	for _, kv := range [][2]string{{":method", "POST"}, {":scheme", "http"}, {":path", telemetryMethod}, {":authority", grpcPort}, {"content-type", "application/grpc"}, {"te", "trailers"}, {"user-agent", "SCOPAgent/" + appVersion}} {
		if e := enc.WriteField(hpack.HeaderField{Name: kv[0], Value: kv[1]}); e != nil {
			return e
		}
	}
	if e := writeAuth(enc, pass); e != nil {
		return e
	}
	if e := writeFrame(conn, 1, 4, 1, header.Bytes()); e != nil {
		return e
	} // END_HEADERS.
	return writeFrame(conn, 0, 1, 1, []byte{0, 0, 0, 0, 0}) // Protobuf empty request, END_STREAM.
}
func readHTTP2Frame(r io.Reader) (uint8, uint8, uint32, []byte, error) {
	var hdr [9]byte
	if _, e := io.ReadFull(r, hdr[:]); e != nil {
		return 0, 0, 0, nil, e
	}
	length := int(hdr[0])<<16 | int(hdr[1])<<8 | int(hdr[2])
	if length > 1024*1024 {
		return 0, 0, 0, nil, errors.New("HTTP2 frame too large")
	}
	data := make([]byte, length)
	_, e := io.ReadFull(r, data)
	return hdr[3], hdr[4], binary.BigEndian.Uint32(hdr[5:]) & 0x7fffffff, data, e
}

func consumeStream(c net.Conn, pass string, onConnected func(), onFrame func([]byte)) error {
	if err := openTelemetry(c, pass); err != nil {
		return err
	}
	// The local TCP service accepted our connection and request; this is
	// reported as main_menu until fresh telemetry frames actually arrive.
	logLine("game connected: local gRPC service available; waiting for response headers")
	var payload []byte
	var block []byte
	var httpStatus, contentType, grpcStatus string
	headersReceived := false
	expectingContinuation := false
	headerEndStream := false
	decoder := hpack.NewDecoder(8192, func(f hpack.HeaderField) {
		switch f.Name {
		case ":status":
			httpStatus = f.Value
		case "content-type":
			contentType = f.Value
		case "grpc-status":
			grpcStatus = f.Value

		}
	})
	decoder.SetMaxStringLength(8192)
	for {
		// Never disconnect merely because the main menu is quiet. TCP
		// keepalive and HTTP/2 close/reset detect an actual dead transport.
		typ, flags, stream, data, err := readHTTP2Frame(c)
		if err != nil {
			return err
		}
		if expectingContinuation && (typ != 9 || stream != 1) {
			return errors.New("invalid HTTP/2 header continuation")
		}
		switch typ {
		case 4: // SETTINGS
			if stream != 0 {
				return errors.New("invalid HTTP/2 settings stream")
			}
			if flags&1 == 0 {
				if err = writeFrame(c, 4, 1, 0, nil); err != nil {
					return err
				}
			}
		case 6: // PING
			if stream != 0 || len(data) != 8 {
				return errors.New("invalid HTTP/2 ping")
			}
			if flags&1 == 0 {
				if err = writeFrame(c, 6, 1, 0, data); err != nil {
					return err
				}
			}
		case 1, 9: // HEADERS/CONTINUATION
			if stream != 1 {
				return fmt.Errorf("unexpected HTTP/2 headers on stream %d", stream)
			}
			if typ == 9 && !expectingContinuation {
				return errors.New("unexpected HTTP/2 continuation")
			}
			if typ == 1 {
				headerEndStream = flags&1 != 0
			}
			if typ == 1 && flags&0x20 != 0 {
				if len(data) < 5 {
					return errors.New("short priority")
				}
				data = data[5:]
			}
			if typ == 1 && flags&0x8 != 0 {
				if len(data) == 0 {
					return errors.New("short padding")
				}
				p := int(data[0])
				if p >= len(data) {
					return errors.New("bad padding")
				}
				data = data[1 : len(data)-p]
			}
			block = append(block, data...)
			if len(block) > 32768 {
				return errors.New("gRPC response headers exceed limit")
			}
			expectingContinuation = flags&4 == 0
			if !expectingContinuation {
				if _, err = decoder.Write(block); err != nil {
					return fmt.Errorf("gRPC header decode: %w", err)
				}
				if err = decoder.Close(); err != nil {
					return fmt.Errorf("gRPC header decode: %w", err)
				}
				block = nil
				if !headersReceived {
					if httpStatus != "200" {
						return fmt.Errorf("gRPC HTTP response status=%q", httpStatus)
					}
					if !strings.HasPrefix(contentType, "application/grpc") {
						return fmt.Errorf("gRPC unexpected content-type=%q", contentType)
					}
					if grpcStatus == "16" {
						return errPassphrase
					}
					if grpcStatus == "" && !headerEndStream {
						onConnected()
					}
					headersReceived = true
					logLine("game: gRPC subscription accepted (HTTP 200, application/grpc)")
				}
				if grpcStatus != "" && grpcStatus != "0" {
					if grpcStatus == "16" {
						return errPassphrase
					}
					switch grpcStatus {
					case "7":
						return errors.New("gRPC status=7")
					case "8":
						return errors.New("game paused telemetry after wrong passphrases; retrying")
					case "14":
						return errors.New("game has no telemetry passphrase yet")
					}
					return errors.New("game refused telemetry stream")
				}
				if headerEndStream {
					return errors.New("game ended telemetry stream")
				}
			}
		case 0: // DATA
			if stream != 1 {
				continue
			}
			if !headersReceived {
				return errors.New("gRPC DATA arrived before accepted response headers")
			}
			if flags&0x8 != 0 {
				if len(data) == 0 {
					return errors.New("invalid padded data")
				}
				p := int(data[0])
				if p >= len(data) {
					return errors.New("invalid padding")
				}
				data = data[1 : len(data)-p]
			}
			payload = append(payload, data...)
			if len(payload) > 2*1024*1024 {
				return errors.New("gRPC stream data exceeds limit")
			}
			// Acknowledge flow control when consumed.
			if len(data) > 0 {
				for _, streamID := range []uint32{0, 1} {
					var win [4]byte
					binary.BigEndian.PutUint32(win[:], uint32(len(data)))
					if err = writeFrame(c, 8, 0, streamID, win[:]); err != nil {
						return err
					}
				}
			}
			for len(payload) >= 5 {
				size := int(binary.BigEndian.Uint32(payload[1:5]))
				if size > 1024*1024 {
					return errors.New("gRPC message exceeds limit")
				}
				if payload[0] != 0 {
					return errors.New("compressed gRPC messages are unsupported")
				}
				if len(payload) < 5+size {
					break
				}
				onFrame(payload[5 : 5+size])
				payload = payload[5+size:]
			}
			if flags&1 != 0 {
				return errors.New("gRPC data stream ended")
			}
		case 3:
			return errors.New("game reset gRPC stream")
		case 7:
			return errors.New("game closed gRPC connection")
		}
	}
}
