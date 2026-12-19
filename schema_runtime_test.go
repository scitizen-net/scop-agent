package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func loadSiteSchema(t *testing.T) remoteTelemetrySchema {
	t.Helper()
	raw, err := os.ReadFile("testdata/telemetry-schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var remote remoteTelemetrySchema
	if err := json.Unmarshal(raw, &remote); err != nil {
		t.Fatal(err)
	}
	return remote
}

// The site's schema, built from the official proto, must match the built-in.
func TestSiteSchemaMatchesBuiltIn(t *testing.T) {
	merged, err := mergeRemoteSchema(loadSiteSchema(t))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(merged.messages, telemetryMessages) {
		t.Fatal("site schema changes the built-in messages")
	}
	if !reflect.DeepEqual(merged.enums, diagnosticEnums) {
		t.Fatal("site schema changes the built-in enums")
	}
}

func TestSiteSchemaNamesNewFieldsAndCannotOverride(t *testing.T) {
	remote := loadSiteSchema(t)
	remote.Version = "0123456789abcdef0123"
	remote.Messages["ActorState"]["20"] = [2]string{"reputation", "uint32"}
	remote.Messages["ActorState"]["21"] = [2]string{"standing", "optional ActorStanding"}
	remote.Messages["ActorState"]["1"] = [2]string{"hijacked", "string"}         // built-in wins
	remote.Messages["ActorState"]["22"] = [2]string{"packed", "repeated uint32"} // not decodable: skipped
	remote.Messages["ActorStanding"] = map[string][2]string{"1": {"tier", "StandingTier"}}
	remote.Enums["StandingTier"] = map[string]string{"0": "STANDING_TIER_UNSPECIFIED", "1": "STANDING_TIER_TRUSTED"}
	raw, _ := json.Marshal(remote)

	dir := t.TempDir()
	a := &Application{configPath: filepath.Join(dir, "config.json")}
	defer activeSchema.Store(&telemetrySchema{messages: telemetryMessages, enums: diagnosticEnums, version: "builtin"})
	if err := a.applyRemoteSchema(raw, true); err != nil {
		t.Fatal(err)
	}
	state := pbVarint(1, 3)
	state = append(state, pbVarint(20, 42)...)
	state = append(state, pbBytes(21, pbVarint(1, 1))...)
	snap := currentMessages().snapshot(pbBytes(6, pbBytes(2, state)))
	got := map[string]DiagnosticEntry{}
	for _, e := range snap.Entries {
		got[e.Path] = e
	}
	if e := got["actor.state.reputation"]; e.Kind != "uint32" || e.Value != uint64(42) {
		t.Fatalf("new field not named: %#v", snap)
	}
	if e := got["actor.state.standing.tier"]; e.Enum != "STANDING_TIER_TRUSTED" {
		t.Fatalf("new message/enum not decoded: %#v", snap)
	}
	if e := got["actor.state.locomotion"]; e.Enum != "ACTOR_LOCOMOTION_STATE_SEATED" {
		t.Fatalf("built-in field overridden: %#v", snap)
	}
	if _, ok := currentMessages()["ActorState"][22]; ok {
		t.Fatal("packed repeated scalar must stay value-inferred")
	}

	// Site unreachable on the next start: the saved copy is used.
	activeSchema.Store(&telemetrySchema{messages: telemetryMessages, enums: diagnosticEnums, version: "builtin"})
	b := &Application{configPath: a.configPath}
	b.loadCachedSchema()
	if _, ok := currentMessages()["ActorState"][20]; !ok || currentSchema().version != remote.Version {
		t.Fatal("cached schema not loaded")
	}

	// A broken download keeps the active schema.
	if err := a.applyRemoteSchema([]byte(`{"version":"zz","messages":{}}`), true); err == nil {
		t.Fatal("invalid schema accepted")
	}
	if currentSchema().version != remote.Version {
		t.Fatal("invalid schema replaced the active one")
	}
}
