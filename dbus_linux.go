//go:build linux

package main

// Small, bounded implementation of the D-Bus session-bus wire protocol needed
// for the freedesktop StatusNotifierItem. Uses the user's session bus only; no
// cgo, GTK, libappindicator, or out-of-process helper is required.

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const dbusMaxMessage = 2 << 20

type dbusEncoder struct{ data []byte }

func (b *dbusEncoder) align(n int) {
	for len(b.data)%n != 0 {
		b.data = append(b.data, 0)
	}
}
func (b *dbusEncoder) byte(v byte)  { b.data = append(b.data, v) }
func (b *dbusEncoder) u32(v uint32) { b.align(4); b.data = binary.LittleEndian.AppendUint32(b.data, v) }
func (b *dbusEncoder) i32(v int32)  { b.u32(uint32(v)) }
func (b *dbusEncoder) bool(v bool) {
	if v {
		b.u32(1)
	} else {
		b.u32(0)
	}
}
func (b *dbusEncoder) str(v string) { b.u32(uint32(len(v))); b.data = append(b.data, v...); b.byte(0) }
func (b *dbusEncoder) sig(v string) { b.byte(byte(len(v))); b.data = append(b.data, v...); b.byte(0) }
func (b *dbusEncoder) variant(sig string, write func(*dbusEncoder)) {
	b.sig(sig)
	b.align(dbusAlignment(sig))
	write(b)
}
func (b *dbusEncoder) array(elementAlignment int, write func(*dbusEncoder)) {
	b.align(4)
	at := len(b.data)
	b.data = append(b.data, 0, 0, 0, 0)
	b.align(elementAlignment)
	start := len(b.data)
	write(b)
	binary.LittleEndian.PutUint32(b.data[at:], uint32(len(b.data)-start))
}
func dbusAlignment(sig string) int {
	if sig == "" {
		return 1
	}
	switch sig[0] {
	case 'y', 'g', 'v':
		return 1
	case 'n', 'q':
		return 2
	case 's', 'o', 'a', 'b', 'i', 'u', 'h':
		return 4
	case '(', '{', 'x', 't', 'd':
		return 8
	}
	return 1
}

type dbusReader struct {
	data   []byte
	offset int
}

func (r *dbusReader) align(n int) error {
	r.offset = (r.offset + n - 1) &^ (n - 1)
	if r.offset > len(r.data) {
		return io.ErrUnexpectedEOF
	}
	return nil
}
func (r *dbusReader) byte() (byte, error) {
	if r.offset >= len(r.data) {
		return 0, io.ErrUnexpectedEOF
	}
	v := r.data[r.offset]
	r.offset++
	return v, nil
}
func (r *dbusReader) u32() (uint32, error) {
	if err := r.align(4); err != nil {
		return 0, err
	}
	if len(r.data)-r.offset < 4 {
		return 0, io.ErrUnexpectedEOF
	}
	v := binary.LittleEndian.Uint32(r.data[r.offset:])
	r.offset += 4
	return v, nil
}
func (r *dbusReader) i32() (int32, error) { v, e := r.u32(); return int32(v), e }
func (r *dbusReader) str() (string, error) {
	n, e := r.u32()
	if e != nil {
		return "", e
	}
	if n > dbusMaxMessage || int(n)+1 > len(r.data)-r.offset {
		return "", io.ErrUnexpectedEOF
	}
	if r.data[r.offset+int(n)] != 0 {
		return "", errors.New("unterminated D-Bus string")
	}
	v := string(r.data[r.offset : r.offset+int(n)])
	r.offset += int(n) + 1
	return v, nil
}
func (r *dbusReader) sig() (string, error) {
	n, e := r.byte()
	if e != nil {
		return "", e
	}
	if int(n)+1 > len(r.data)-r.offset {
		return "", io.ErrUnexpectedEOF
	}
	if r.data[r.offset+int(n)] != 0 {
		return "", errors.New("unterminated D-Bus signature")
	}
	v := string(r.data[r.offset : r.offset+int(n)])
	r.offset += int(n) + 1
	return v, nil
}
func (r *dbusReader) variant() (string, *dbusReader, error) {
	s, e := r.sig()
	if e != nil {
		return "", nil, e
	}
	if e = r.align(dbusAlignment(s)); e != nil {
		return "", nil, e
	}
	return s, r, nil
}

type dbusMessage struct {
	kind                                                           byte
	serial, reply                                                  uint32
	path, iface, member, sender, destination, signature, errorName string
	body                                                           []byte
}

func dbusDecode(c net.Conn) (dbusMessage, error) {
	var m dbusMessage
	hdr := make([]byte, 16)
	if _, e := io.ReadFull(c, hdr); e != nil {
		return m, e
	}
	if hdr[0] != 'l' || hdr[3] != 1 {
		return m, errors.New("D-Bus protocol must be little endian version 1")
	}
	bodyLen, fieldsLen := binary.LittleEndian.Uint32(hdr[4:]), binary.LittleEndian.Uint32(hdr[12:])
	if bodyLen > dbusMaxMessage || fieldsLen > 64*1024 {
		return m, errors.New("D-Bus message size limit exceeded")
	}
	m.kind, m.serial = hdr[1], binary.LittleEndian.Uint32(hdr[8:])
	pad := (8 - int((16+fieldsLen)%8)) % 8
	rest := make([]byte, int(fieldsLen)+pad+int(bodyLen))
	if _, e := io.ReadFull(c, rest); e != nil {
		return m, e
	}
	r := dbusReader{data: rest[:fieldsLen]}
	for r.offset < len(r.data) {
		if e := r.align(8); e != nil {
			return m, e
		}
		if r.offset == len(r.data) {
			break
		}
		id, e := r.byte()
		if e != nil {
			return m, e
		}
		sig, _, e := r.variant()
		if e != nil {
			return m, e
		}
		switch sig {
		case "s", "o":
			v, e := r.str()
			if e != nil {
				return m, e
			}
			switch id {
			case 1:
				m.path = v
			case 2:
				m.iface = v
			case 3:
				m.member = v
			case 4:
				m.errorName = v
			case 6:
				m.destination = v
			case 7:
				m.sender = v
			}
		case "g":
			v, e := r.sig()
			if e != nil {
				return m, e
			}
			if id == 8 {
				m.signature = v
			}
		case "u":
			v, e := r.u32()
			if e != nil {
				return m, e
			}
			if id == 5 {
				m.reply = v
			}
		default:
			return m, fmt.Errorf("unexpected D-Bus header field signature %q", sig)
		}
	}
	m.body = rest[int(fieldsLen)+pad:]
	return m, nil
}
func dbusEncode(m dbusMessage) []byte {
	fields := &dbusEncoder{}
	field := func(id byte, sig string, fn func(*dbusEncoder)) {
		fields.align(8)
		fields.byte(id)
		fields.variant(sig, fn)
	}
	if m.path != "" {
		field(1, "o", func(b *dbusEncoder) { b.str(m.path) })
	}
	if m.iface != "" {
		field(2, "s", func(b *dbusEncoder) { b.str(m.iface) })
	}
	if m.member != "" {
		field(3, "s", func(b *dbusEncoder) { b.str(m.member) })
	}
	if m.errorName != "" {
		field(4, "s", func(b *dbusEncoder) { b.str(m.errorName) })
	}
	if m.reply != 0 {
		field(5, "u", func(b *dbusEncoder) { b.u32(m.reply) })
	}
	if m.destination != "" {
		field(6, "s", func(b *dbusEncoder) { b.str(m.destination) })
	}
	if m.signature != "" {
		field(8, "g", func(b *dbusEncoder) { b.sig(m.signature) })
	}
	out := make([]byte, 16)
	out[0] = 'l'
	out[1] = m.kind
	out[3] = 1
	binary.LittleEndian.PutUint32(out[4:], uint32(len(m.body)))
	binary.LittleEndian.PutUint32(out[8:], m.serial)
	binary.LittleEndian.PutUint32(out[12:], uint32(len(fields.data)))
	out = append(out, fields.data...)
	for len(out)%8 != 0 {
		out = append(out, 0)
	}
	return append(out, m.body...)
}
func dbusAddress() (string, error) {
	address := os.Getenv("DBUS_SESSION_BUS_ADDRESS")
	if address == "" {
		if runtime := os.Getenv("XDG_RUNTIME_DIR"); runtime != "" {
			address = "unix:path=" + runtime + "/bus"
		} else {
			address = "unix:path=/run/user/" + strconv.Itoa(os.Getuid()) + "/bus"
		}
	}
	for _, candidate := range strings.Split(address, ";") {
		if !strings.HasPrefix(candidate, "unix:") {
			continue
		}
		for _, part := range strings.Split(strings.TrimPrefix(candidate, "unix:"), ",") {
			pair := strings.SplitN(part, "=", 2)
			if len(pair) != 2 {
				continue
			}
			v, e := url.PathUnescape(pair[1])
			if e != nil {
				continue
			}
			switch pair[0] {
			case "path":
				return v, nil
			case "abstract":
				return "\x00" + v, nil
			}
		}
	}
	return "", errors.New("no supported local Unix D-Bus session address")
}
func dbusConnect() (net.Conn, error) {
	addr, e := dbusAddress()
	if e != nil {
		return nil, e
	}
	c, e := net.DialTimeout("unix", addr, 3*time.Second)
	if e != nil {
		return nil, e
	}
	_ = c.SetDeadline(time.Now().Add(4 * time.Second))
	auth := hex.EncodeToString([]byte(strconv.Itoa(os.Getuid())))
	if _, e = io.WriteString(c, "\x00AUTH EXTERNAL "+auth+"\r\n"); e != nil {
		c.Close()
		return nil, e
	}
	line, e := bufio.NewReader(c).ReadString('\n')
	if e != nil {
		c.Close()
		return nil, e
	}
	if !strings.HasPrefix(line, "OK ") {
		c.Close()
		return nil, fmt.Errorf("D-Bus EXTERNAL auth failed: %q", strings.TrimSpace(line))
	}
	if _, e = io.WriteString(c, "BEGIN\r\n"); e != nil {
		c.Close()
		return nil, e
	}
	_ = c.SetDeadline(time.Time{})
	return c, nil
}

type dbusConnection struct {
	c       net.Conn
	writeMu sync.Mutex
	mu      sync.Mutex
	serial  uint32
	pending map[uint32]chan dbusMessage
	closed  chan struct{}
	onCall  func(dbusMessage)
}

func newDBusConnection(handler func(dbusMessage)) (*dbusConnection, error) {
	c, e := dbusConnect()
	if e != nil {
		return nil, e
	}
	d := &dbusConnection{c: c, pending: make(map[uint32]chan dbusMessage), closed: make(chan struct{}), onCall: handler}
	go d.readLoop()
	hello, e := d.call("org.freedesktop.DBus", "/org/freedesktop/DBus", "org.freedesktop.DBus", "Hello", "", nil)
	if e != nil {
		d.close()
		return nil, e
	}
	r := dbusReader{data: hello.body}
	if _, e = r.str(); e != nil {
		d.close()
		return nil, e
	}
	return d, nil
}
func (d *dbusConnection) close() {
	d.mu.Lock()
	select {
	case <-d.closed:
	default:
		close(d.closed)
	}
	d.mu.Unlock()
	_ = d.c.Close()
}
func (d *dbusConnection) readLoop() {
	defer d.close()
	for {
		m, e := dbusDecode(d.c)
		if e != nil {
			return
		}
		if m.kind == 2 || m.kind == 3 {
			d.mu.Lock()
			waiter := d.pending[m.reply]
			delete(d.pending, m.reply)
			d.mu.Unlock()
			if waiter != nil {
				select {
				case waiter <- m:
				default:
					{
					}
				}
			}
			continue
		}
		if m.kind == 1 && d.onCall != nil {
			go d.onCall(m)
		}
	}
}
func (d *dbusConnection) send(m dbusMessage) (uint32, error) {
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	d.mu.Lock()
	select {
	case <-d.closed:
		d.mu.Unlock()
		return 0, net.ErrClosed
	default:
	}
	d.serial++
	m.serial = d.serial
	d.mu.Unlock()
	b := dbusEncode(m)
	if len(b) > dbusMaxMessage {
		return 0, errors.New("outgoing D-Bus message too large")
	}
	_, e := d.c.Write(b)
	return m.serial, e
}
func (d *dbusConnection) call(dest, path, iface, method, signature string, body []byte) (dbusMessage, error) {
	// The write lock keeps the serial reservation and wire send atomic, while the
	// pending map is registered before a reply can arrive.
	m := dbusMessage{kind: 1, destination: dest, path: path, iface: iface, member: method, signature: signature, body: body}
	wait := make(chan dbusMessage, 1)
	d.writeMu.Lock()
	d.mu.Lock()
	select {
	case <-d.closed:
		d.mu.Unlock()
		d.writeMu.Unlock()
		return dbusMessage{}, net.ErrClosed
	default:
	}
	d.serial++
	m.serial = d.serial
	d.pending[m.serial] = wait
	d.mu.Unlock()
	_, e := d.c.Write(dbusEncode(m))
	d.writeMu.Unlock()
	if e != nil {
		d.mu.Lock()
		delete(d.pending, m.serial)
		d.mu.Unlock()
		return dbusMessage{}, e
	}
	defer func() { d.mu.Lock(); delete(d.pending, m.serial); d.mu.Unlock() }()
	select {
	case result := <-wait:
		if result.kind == 3 {
			return result, fmt.Errorf("D-Bus method %s: %s", method, result.errorName)
		}
		return result, nil
	case <-d.closed:
		return dbusMessage{}, net.ErrClosed
	case <-time.After(3 * time.Second):
		return dbusMessage{}, fmt.Errorf("D-Bus method %s timed out", method)
	}
}
func (d *dbusConnection) reply(call dbusMessage, signature string, body []byte) error {
	_, e := d.send(dbusMessage{kind: 2, destination: call.sender, reply: call.serial, signature: signature, body: body})
	return e
}
func (d *dbusConnection) errorReply(call dbusMessage, name, detail string) error {
	b := &dbusEncoder{}
	b.str(detail)
	_, e := d.send(dbusMessage{kind: 3, destination: call.sender, reply: call.serial, errorName: name, signature: "s", body: b.data})
	return e
}
func (d *dbusConnection) signal(path, iface, member, signature string, body []byte) error {
	_, e := d.send(dbusMessage{kind: 4, path: path, iface: iface, member: member, signature: signature, body: body})
	return e
}
