package main

import "testing"

func TestP2PDiagnosticsCandidatePrivacy(t *testing.T) {
	sdp := "v=0\r\na=ice-pwd:secret\r\na=candidate:1 1 UDP 100 10.1.2.3 4000 typ host\r\na=candidate:2 1 udp 100 abc.local 4001 typ host\r\na=candidate:3 1 udp 100 192.0.2.1 4002 typ srflx\r\n"
	got, n := p2pSDPSummary(sdp)
	if got != "host=2 srflx=1 prflx=0 relay=0 mdns=1 udp=3 tcp=0" || n != 3 {
		t.Fatal(got, n)
	}
}
func TestP2PDiagnosticPingIsNotACommand(t *testing.T) {
	id := "0123456789abcdef0123456789abcdef"
	if got := p2pPingID([]byte(`{"type":"ping","id":"` + id + `"}`)); got != id {
		t.Fatal(got)
	}
	for _, bad := range []string{`{"type":"command","id":"` + id + `"}`, `{"type":"ping","id":"` + id + `","action_name":"v_eject"}`, `{"type":"ping","id":"not-hex"}`, `null`} {
		if p2pPingID([]byte(bad)) != "" {
			t.Fatal("accepted malformed ping")
		}
	}
}
