package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
)

// The website builds field names and types from the official CIG telemetry
// proto and serves them with the settings. New fields then get their names
// without an agent update. The schema served by the site may only ADD
// messages, fields and enum values: every built-in definition wins, so a bad
// or partial download can never break decoding. Without the site the agent
// uses the last downloaded schema (telemetry-schema.json), else the built-in.
type telemetrySchema struct {
	messages messageSchema
	enums    map[string]map[uint64]string
	version  string
}

type remoteTelemetrySchema struct {
	Version  string                          `json:"version"`
	Messages map[string]map[string][2]string `json:"messages"`
	Enums    map[string]map[string]string    `json:"enums"`
}

var activeSchema atomic.Pointer[telemetrySchema]

func init() {
	activeSchema.Store(&telemetrySchema{messages: telemetryMessages, enums: diagnosticEnums, version: "builtin"})
}

func currentSchema() *telemetrySchema            { return activeSchema.Load() }
func currentMessages() messageSchema             { return activeSchema.Load().messages }
func currentEnums() map[string]map[uint64]string { return activeSchema.Load().enums }

var (
	schemaVersionPattern = regexp.MustCompile(`^[a-f0-9]{16,64}$`)
	schemaTypePattern    = regexp.MustCompile(`^[A-Z][A-Za-z0-9_]{0,63}(\.[A-Z][A-Za-z0-9_]{0,63}){0,3}$`)
	schemaFieldPattern   = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,63}$`)
	schemaEnumPattern    = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,99}$`)
)

// Only scalar kinds the decoders understand. Other scalars (bytes, sint32,
// fixed32, ...) are left out and still shown by value inference.
var schemaScalars = map[string]bool{"double": true, "float": true, "string": true, "bool": true, "uint32": true, "int32": true, "int64": true, "uint64": true}

// mergeRemoteSchema validates the site's schema and returns built-in ∪ remote.
func mergeRemoteSchema(remote remoteTelemetrySchema) (*telemetrySchema, error) {
	if !schemaVersionPattern.MatchString(remote.Version) {
		return nil, errors.New("invalid schema version")
	}
	if len(remote.Messages) == 0 || len(remote.Messages) > 512 || len(remote.Enums) > 256 {
		return nil, errors.New("schema size outside limits")
	}
	if _, ok := remote.Messages["TelemetryStreamResponse"]; !ok {
		return nil, errors.New("schema has no TelemetryStreamResponse")
	}
	enums := make(map[string]map[uint64]string, len(diagnosticEnums)+len(remote.Enums))
	for name, values := range diagnosticEnums {
		enums[name] = values
	}
	for name, values := range remote.Enums {
		if !schemaTypePattern.MatchString(name) || len(values) == 0 || len(values) > 512 {
			return nil, fmt.Errorf("invalid enum %q", name)
		}
		merged := make(map[uint64]string, len(values)+len(enums[name]))
		for number, label := range values {
			n, err := strconv.ParseUint(number, 10, 32)
			if err != nil || !schemaEnumPattern.MatchString(label) {
				return nil, fmt.Errorf("invalid value in enum %q", name)
			}
			merged[n] = label
		}
		for n, label := range enums[name] {
			merged[n] = label // built-in values win
		}
		enums[name] = merged
	}
	messages := make(messageSchema, len(telemetryMessages)+len(remote.Messages))
	for name, fields := range telemetryMessages {
		messages[name] = fields
	}
	for name := range remote.Messages {
		if !schemaTypePattern.MatchString(name) {
			return nil, fmt.Errorf("invalid message %q", name)
		}
		if _, exists := messages[name]; !exists {
			messages[name] = map[int]diagnosticField{}
		}
	}
	for name, fields := range remote.Messages {
		if len(fields) > 256 {
			return nil, fmt.Errorf("message %q has too many fields", name)
		}
		builtin := telemetryMessages[name]
		merged := make(map[int]diagnosticField, len(fields)+len(builtin))
		usedNames := map[string]bool{}
		for number, field := range builtin {
			merged[number] = field
			usedNames[field.Name] = true
		}
		for key, def := range fields {
			number, err := strconv.Atoi(key)
			if err != nil || number < 1 || number > 536870911 || !schemaFieldPattern.MatchString(def[0]) {
				return nil, fmt.Errorf("invalid field %q in %q", key, name)
			}
			if _, known := builtin[number]; known || usedNames[def[0]] {
				continue
			}
			if kind, ok := supportedSchemaKind(def[1], messages, enums); ok {
				merged[number] = diagnosticField{Name: def[0], Kind: kind}
				usedNames[def[0]] = true
			}
		}
		messages[name] = merged
	}
	return &telemetrySchema{messages: messages, enums: enums, version: remote.Version}, nil
}

func supportedSchemaKind(kind string, messages messageSchema, enums map[string]map[uint64]string) (string, bool) {
	label := ""
	base := kind
	for _, prefix := range []string{"optional ", "repeated "} {
		if strings.HasPrefix(base, prefix) {
			label, base = prefix, strings.TrimPrefix(base, prefix)
			break
		}
	}
	_, isMessage := messages[base]
	_, isEnum := enums[base]
	switch {
	case label == "repeated ":
		// Repeated messages and packed floats are decoded; other packed
		// scalars would be misread, so they stay value-inferred.
		if isMessage || base == "float" {
			return kind, true
		}
	case schemaScalars[base] || isMessage || isEnum:
		return kind, true
	}
	return "", false
}

func telemetrySchemaFile(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), "telemetry-schema.json")
}

// applyRemoteSchema installs a schema from the site and keeps a local copy.
func (a *Application) applyRemoteSchema(raw []byte, persist bool) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if len(raw) > 512*1024 {
		return errors.New("telemetry schema exceeds 512 KiB")
	}
	var remote remoteTelemetrySchema
	if err := json.Unmarshal(raw, &remote); err != nil {
		return err
	}
	if currentSchema().version == remote.Version {
		return nil
	}
	schema, err := mergeRemoteSchema(remote)
	if err != nil {
		return err
	}
	activeSchema.Store(schema)
	logLine("telemetry schema: using version " + remote.Version[:12])
	if persist && a.configPath != "" {
		path := telemetrySchemaFile(a.configPath)
		if err := os.WriteFile(path+".tmp", raw, 0600); err == nil {
			_ = os.Rename(path+".tmp", path)
		}
	}
	return nil
}

// loadCachedSchema runs at startup: the last site schema, else built-in.
func (a *Application) loadCachedSchema() {
	raw, err := os.ReadFile(telemetrySchemaFile(a.configPath))
	if err != nil {
		return
	}
	if err := a.applyRemoteSchema(raw, false); err != nil {
		logLine("telemetry schema: cached copy ignored: " + err.Error())
	}
}
