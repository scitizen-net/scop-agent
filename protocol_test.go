package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"github.com/scitizen-net/scop-agent/hpack"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestManifestBoundariesAndPromotion(t *testing.T) {
	for b, want := range map[string]gameProtocol{"": 0, "-1": 0, " 13461600": 0, "13461600.0": 0, "+13461600": 0, "013461600": 0, "18446744073709551616": 0, "13220821": 0, "13461599": 0, "13461600": 1, "13461601": 1, "99999999999": 1} {
		for _, ch := range []string{"LIVE", "PTU", "EPTU", "OTHER"} {
			root := filepath.Join(t.TempDir(), ch)
			if err := os.MkdirAll(root, 0700); err != nil {
				t.Fatal(err)
			}
			data, _ := json.Marshal(map[string]any{"Data": map[string]string{"RequestedP4ChangeNum": b, "Version": "7.8.90"}})
			if err := os.WriteFile(filepath.Join(root, "build_manifest.id"), data, 0600); err != nil {
				t.Fatal(err)
			}
			g, err := inspectRunningInstallation(filepath.Join(root, "Bin64", "StarCitizen.exe"))
			if err != nil || g.Channel != ch || protocolFor(g.Build) != want {
				t.Fatal(b, ch, g, err)
			}
		}
	}
}
func TestPermissionRequiresGameFlags(t *testing.T) {
	const on = "<Attr name=\"GameTelemetryEnabled\" value=\"1\"/>"
	const act = "<Attr name=\"GameTelemetryTriggerActions\" value=\"1\"/>"
	for xml, want := range map[string]bool{on + act: true, on: false, act: false, "": false, on + act + act: false, on + "<": false, on + strings.Replace(act, "1", "0", 1): false} {
		if actionFlags(strings.NewReader("<Attributes>"+xml+"</Attributes>")) != want {
			t.Fatal(xml)
		}
	}
	if gameAllowsActions(gameInstallation{Build: "13220821", Root: t.TempDir()}) {
		t.Fatal("read-only game enabled")
	}
}
func TestActionEvidenceAndHold(t *testing.T) {
	raw, err := os.ReadFile("testdata/actions.pb")
	if err != nil {
		t.Fatal(err)
	}
	actions, err := parseGameActionCatalog(raw)
	if err != nil || len(actions) != len(allowedGameActions) {
		t.Fatal(err, len(actions))
	}
	now := time.Now()
	for _, a := range actions {
		hold, ok := allowedGameActions[a.Name]
		if !ok || hold != a.Holdable {
			t.Fatal(a)
		}
		cmd := PendingGameCommand{ID: strings.Repeat("a", 32), ActionName: a.Name, HoldMS: 400, IssuedAt: now.Unix()}
		if (validateGameCommand(cmd, now) == nil) != hold {
			t.Fatal(a.Name)
		}
	}
	for _, id := range []string{"push_to_talk", "v_pitch", "v_attack1", "v_unconfirmed"} {
		if _, ok := allowedGameActions[id]; ok {
			t.Fatal(id)
		}
	}
}
func TestTwoSchemasAndPresence(t *testing.T) {
	seq := protoMessage(1, protoVarint(1, math.MaxUint64))
	loc := append(protoMessage(1, protoMessage(2, []byte("Stanton"))), protoMessage(1, protoMessage(2, []byte("Orison")))...)
	actor := protoMessage(6, protoMessage(2, append(protoMessage(6, loc), protoVarint(5, 10)...)))
	distance := binary.LittleEndian.AppendUint64([]byte{49}, math.Float64bits(123456789.125))
	qt := protoMessage(3, protoMessage(2, protoMessage(13, append(protoVarint(1, 4), distance...))))
	game := protoMessage(9, append(protoVarint(1, 3), protoMessage(5, wireFloat32(1, 60))...))
	frame := bytes.Join([][]byte{seq, actor, qt, game}, nil)
	catalog := []MetricSpec{
		{Key: "game_fps", Path: []int{9, 5, 1}, Kind: "float"},
		{Key: "game_state", Path: []int{9, 1}, Kind: "enum"},
		{Key: "location_hierarchy", Path: []int{6, 2, 6, 1}, Kind: "string"},
		{Key: "operator_mode", Path: []int{6, 2, 5}, Kind: "enum"},
		{Key: "quantum_distance", Path: []int{3, 2, 13, 6}, Kind: "float"},
	}
	got := telemetryMessages.decodeMetrics(frame, catalog)
	if len(got) != 4 || got["location_hierarchy"] != "Stanton > Orison" || got["quantum_distance"] != 123456789.125 || got["game_fps"] != float64(60) || got["game_state"] != int64(3) {
		t.Fatal(got)
	}
	if m := telemetryMessages.decodeMetrics(protoMessage(9, protoVarint(1, 3)), catalog); len(m) != 1 {
		t.Fatal("debug absence", m)
	}
	snap := telemetryMessages.snapshot(frame)
	if snap.Error != "" || snap.Entries[0].Value != "18446744073709551615" {
		t.Fatal(snap)
	}
	obs, err := telemetryMessages.scan(frame)
	if err != nil || len(obs.Fields) != 0 || len(obs.Enums) != 1 {
		t.Fatal(obs, err)
	}
	current := protoMessage(6, protoMessage(2, protoVarint(4, 678)))
	if v := telemetryMessages.decodeMetrics(current, defaultCatalog()); len(v) != 1 || v["uec_balance"] != int64(678) {
		t.Fatal(v)
	}
}
func TestGameSessionInvalidatesSecretsAndState(t *testing.T) {
	a := &Application{}
	g := gameInstallation{Build: "13461600", Channel: "PTU", PID: 7}
	a.replaceSessionLocked(g, "")
	if a.session != nil {
		t.Fatal("missing secret")
	}
	a.replaceSessionLocked(g, "test-only")
	prev := a.session
	a.gameConnected = true
	a.gameState = 3
	a.gameFrameAt = time.Now()
	a.availableActions = allowedGameActions
	a.setGamePermissionLocked(true)
	a.metrics["speed"] = float64(40)
	a.capabilities.ActionsChecked = true
	if !a.actionsReady() {
		t.Fatal("verified game permission ignored")
	}
	a.setGamePermissionLocked(false)
	if a.actionsReady() {
		t.Fatal("revocation ignored")
	}
	g.Channel = "LIVE"
	g.PID++
	a.replaceSessionLocked(g, "")
	if prev.ctx.Err() == nil || a.session != nil || len(a.metrics) != 0 || a.gameConnected || a.capabilities.ActionsChecked || a.actionsReady() {
		t.Fatal("stale game state")
	}
	g.Build = "13461599"
	a.replaceSessionLocked(g, "test-only")
	if a.session != nil {
		t.Fatal("session opened for a build without the telemetry service")
	}
	if err := a.triggerGameAction(PendingGameCommand{}); !errors.Is(err, errNoSession) {
		t.Fatal("inactive session dispatched")
	}
}
func TestAuthIsLocalSensitiveHeader(t *testing.T) {
	for _, s := range []string{"", " a", "a ", "a\nb", "é", strings.Repeat("x", 129)} {
		if validPassphrase(s) {
			t.Fatal("invalid format")
		}
	}
	var b bytes.Buffer
	if err := writeAuth(hpack.NewEncoder(&b), "test-only"); err != nil {
		t.Fatal(err)
	}
	matched := false
	d := hpack.NewDecoder(4096, func(f hpack.HeaderField) {
		matched = f.Sensitive && f.Name == "authorization" && f.Value == "Bearer test-only"
	})
	if _, err := d.Write(b.Bytes()); err != nil || !matched {
		t.Fatal("invalid bearer header")
	}
	if _, err := unaryResult(nil, "16"); !errors.Is(err, errPassphrase) {
		t.Fatal("wrong auth handling")
	}
}
func TestOutboxKeepsSourceInstallation(t *testing.T) {
	dir := t.TempDir()
	q, err := newEventQueue(dir, "https://example.test", 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, channel := range []string{"LIVE", "PTU", ""} {
		if err := q.enqueue([]GameEventTelemetry{{Type: 2, At: 100}}, gameInstallation{Channel: channel, Build: "13461600"}); err != nil {
			t.Fatal(err)
		}
	}
	q, err = newEventQueue(dir, "https://example.test", 1)
	if err != nil {
		t.Fatal(err)
	}
	_, e := q.batch()
	if len(e) != 3 || e[0].Channel != "LIVE" || e[1].Channel != "PTU" || e[2].Channel != "" || e[1].Build != "13461600" {
		t.Fatal(e)
	}
}
func TestExportedCatalog(t *testing.T) {
	file := os.Getenv("SCOP_CATALOG")
	if file == "" {
		t.Skip("optional SCCNC catalog export")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var specs []MetricSpec
	if err := json.Unmarshal(b, &specs); err != nil {
		t.Fatal(err)
	}
	if err := catalogValidationError(specs); err != nil {
		t.Fatal(err)
	}
	for _, spec := range specs {
		if spec.Kind != "unavailable" && diagnosticMetricPath(spec) == "" {
			t.Error("unknown catalog path", spec.Key)
		}
	}
}

func TestOnlyKnownEventsEnterHistory(t *testing.T) {
	var events []byte
	for _, v := range []uint64{0, 2, 99, 3} {
		events = append(events, protoMessage(1, protoVarint(1, v))...)
	}
	got := decodeCollections(protoMessage(5, events), 100)
	if len(got.Events) != 2 || got.Events[0].Type != 2 || got.Events[1].Type != 3 {
		t.Fatal(got.Events)
	}
}
func TestLocalGameActionsEnabled(t *testing.T) {
	root := os.Getenv("SCOP_TEST_GAME")
	if root == "" {
		t.Skip("optional game profile with telemetry and actions enabled")
	}
	g, err := inspectRunningInstallation(filepath.Join(root, "Bin64", "StarCitizen.exe"))
	if err != nil || !gameAllowsActions(g) {
		t.Fatal("game profile did not confirm actions")
	}
}
