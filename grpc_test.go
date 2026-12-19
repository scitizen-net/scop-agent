package main

import (
	"bytes"
	"encoding/binary"
	"github.com/scitizen-net/scop-agent/hpack"
	"io"
	"net"
	"testing"
	"time"
)

func TestGRPCStreamOverH2C(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	serverDone := make(chan error, 1)
	go func() {
		conn, e := listener.Accept()
		if e != nil {
			serverDone <- e
			return
		}
		defer conn.Close()
		preface := make([]byte, 24)
		if _, e = io.ReadFull(conn, preface); e != nil {
			serverDone <- e
			return
		}
		if string(preface) != "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n" {
			serverDone <- io.ErrUnexpectedEOF
			return
		}
		for i := 0; i < 3; i++ {
			_, _, _, _, e = readHTTP2Frame(conn)
			if e != nil {
				serverDone <- e
				return
			}
		}
		if e = writeFrame(conn, 4, 0, 0, nil); e != nil {
			serverDone <- e
			return
		}
		var buf bytes.Buffer
		enc := hpack.NewEncoder(&buf)
		for _, kv := range [][2]string{{":status", "200"}, {"content-type", "application/grpc"}} {
			enc.WriteField(hpack.HeaderField{Name: kv[0], Value: kv[1]})
		}
		if e = writeFrame(conn, 1, 4, 1, buf.Bytes()); e != nil {
			serverDone <- e
			return
		}
		proto := msgField(3, msgField(2, msgField(8, msgField(3, floatField(1, 123)))))
		message := make([]byte, 5+len(proto))
		binary.BigEndian.PutUint32(message[1:5], uint32(len(proto)))
		copy(message[5:], proto)
		if e = writeFrame(conn, 0, 0, 1, message); e != nil {
			serverDone <- e
			return
		}
		time.Sleep(200 * time.Millisecond)
		serverDone <- nil
	}()
	got := make(chan map[string]interface{}, 1)
	client, err := net.DialTimeout("tcp", listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	_ = consumeTelemetry(client, func() {}, func(raw []byte) { got <- decodeGameFrame(raw) })
	select {
	case frame := <-got:
		if frame["speed"].(float64) != 123 {
			t.Fatalf("bad speed %v", frame)
		}
	default:
		t.Fatal("stream delivered no protobuf frames")
	}
	if e := <-serverDone; e != nil {
		t.Fatal(e)
	}
}

func consumeTelemetry(c net.Conn, onConnected func(), onFrame func([]byte)) error {
	return consumeStream(c, "", onConnected, onFrame)
}
