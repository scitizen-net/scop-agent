package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// DiagnosticEntry is an on-wire observation: no proto3 implicit defaults are
// manufactured. Scalar presence means the game actually encoded the field.
// int64 is a decimal string to preserve precision in browsers/JSON.
type DiagnosticEntry struct {
	Path       string      `json:"path"`
	Kind       string      `json:"kind"`
	Value      interface{} `json:"value"`
	Enum       string      `json:"enum,omitempty"`
	MetricKeys []string    `json:"metric_keys,omitempty"`
}
type DiagnosticSnapshot struct {
	Entries []DiagnosticEntry `json:"entries"`
	Error   string            `json:"error,omitempty"`
}

const maxDiagnosticEntries = 2048
const maxDiagnosticBytes = 64 * 1024

func decodeDiagnosticSnapshot(frame []byte) DiagnosticSnapshot {
	return telemetryMessages.snapshot(frame)
}
func (messages messageSchema) snapshot(frame []byte) DiagnosticSnapshot {
	snapshot := DiagnosticSnapshot{Entries: []DiagnosticEntry{}}
	if len(frame) == 0 {
		return snapshot
	}
	if err := messages.decodeDiagnosticMessage(frame, "TelemetryStreamResponse", "", &snapshot.Entries, 0); err != nil {
		return DiagnosticSnapshot{Entries: []DiagnosticEntry{}, Error: err.Error()}
	}
	b, err := json.Marshal(snapshot)
	if err != nil || len(b) > maxDiagnosticBytes {
		return DiagnosticSnapshot{Entries: []DiagnosticEntry{}, Error: "diagnostic exceeds 64 KiB limit"}
	}
	return snapshot
}
func diagnosticAppend(out *[]DiagnosticEntry, entry DiagnosticEntry) error {
	if len(*out) >= maxDiagnosticEntries {
		return errors.New("diagnostic exceeds 2048 entries")
	}
	*out = append(*out, entry)
	return nil
}
func (messages messageSchema) decodeDiagnosticMessage(data []byte, messageType, prefix string, out *[]DiagnosticEntry, depth int) error {
	if depth > 12 {
		return errors.New("diagnostic nesting exceeds limit")
	}
	schema, exists := messages[messageType]
	if !exists {
		return fmt.Errorf("unrecognized diagnostic type %q", messageType)
	}
	repeats := map[int]int{}
	for len(data) != 0 {
		tag, n := binary.Uvarint(data)
		if n <= 0 || tag>>3 == 0 {
			return errors.New("invalid diagnostic field tag")
		}
		data = data[n:]
		number, wire := int(tag>>3), tag&7
		var raw []byte
		switch wire {
		case 0:
			_, n = binary.Uvarint(data)
			if n <= 0 {
				return errors.New("invalid diagnostic varint")
			}
			raw, data = data[:n], data[n:]
		case 1:
			if len(data) < 8 {
				return errors.New("truncated diagnostic fixed64")
			}
			raw, data = data[:8], data[8:]
		case 2:
			count, size := binary.Uvarint(data)
			if size <= 0 || count > uint64(len(data)-size) || count > 1024*1024 {
				return errors.New("invalid diagnostic length")
			}
			raw, data = data[size:size+int(count)], data[size+int(count):]
		case 5:
			if len(data) < 4 {
				return errors.New("truncated diagnostic fixed32")
			}
			raw, data = data[:4], data[4:]
		default:
			return errors.New("unsupported diagnostic wire type")
		}
		field, ok := schema[number]
		if !ok {
			// A field newer than this agent's schema: show it by number with
			// the value its wire encoding carries, so it can be selected for
			// the overlay without an agent update. Names come with the schema.
			name := fmt.Sprintf("_unknown_%d", number)
			if repeats[number] > 0 && repeats[number] < 1000 {
				name = fmt.Sprintf("%s[%d]", name, repeats[number])
			}
			repeats[number]++
			if prefix != "" {
				name = prefix + "." + name
			}
			if err := appendUnknownField(out, name, wire, raw, depth); err != nil {
				return err
			}
			continue
		}
		kind := field.Kind
		isRepeated := strings.HasPrefix(kind, "repeated ")
		kind = strings.TrimPrefix(strings.TrimPrefix(kind, "optional "), "repeated ")
		current := field.Name
		if prefix != "" {
			current = prefix + "." + field.Name
		}
		if isRepeated && kind == "float" {
			if wire != 5 && wire != 2 {
				return fmt.Errorf("%s: wrong wire type", current)
			}
			if len(raw)%4 != 0 {
				return fmt.Errorf("%s: invalid packed float", current)
			}
			for i := 0; i < len(raw); i += 4 {
				if repeats[number] >= 128 {
					return fmt.Errorf("%s: too many array entries", current)
				}
				value := float64(math.Float32frombits(binary.LittleEndian.Uint32(raw[i : i+4])))
				if math.IsInf(value, 0) || math.IsNaN(value) {
					return fmt.Errorf("%s: invalid float", current)
				}
				key := fmt.Sprintf("%s[%d]", current, repeats[number])
				repeats[number]++
				if err := diagnosticAppend(out, DiagnosticEntry{Path: key, Kind: "float", Value: value}); err != nil {
					return err
				}
			}
			continue
		}
		if isRepeated {
			if repeats[number] >= 128 {
				return fmt.Errorf("%s: too many array entries", current)
			}
			current = fmt.Sprintf("%s[%d]", current, repeats[number])
			repeats[number]++
		}
		if _, nested := messages[kind]; nested {
			if wire != 2 {
				return fmt.Errorf("%s: expected message", current)
			}
			if len(raw) == 0 {
				if err := diagnosticAppend(out, DiagnosticEntry{Path: current, Kind: "object", Value: "{}"}); err != nil {
					return err
				}
			}
			if err := messages.decodeDiagnosticMessage(raw, kind, current, out, depth+1); err != nil {
				return err
			}
			continue
		}
		entry := DiagnosticEntry{Path: current, Kind: kind}
		switch kind {
		case "double":
			if wire != 1 {
				return fmt.Errorf("%s: expected double", current)
			}
			v := math.Float64frombits(binary.LittleEndian.Uint64(raw))
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return fmt.Errorf("%s: invalid double", current)
			}
			entry.Value = v
		case "float":
			if wire != 5 {
				return fmt.Errorf("%s: expected float", current)
			}
			v := float64(math.Float32frombits(binary.LittleEndian.Uint32(raw)))
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return fmt.Errorf("%s: invalid float", current)
			}
			entry.Value = v
		case "string":
			if wire != 2 || len(raw) > 1024 || !utf8.Valid(raw) {
				return fmt.Errorf("%s: invalid string", current)
			}
			entry.Value = string(raw)
		case "bool", "uint32", "int32", "int64", "uint64":
			if wire != 0 {
				return fmt.Errorf("%s: expected varint", current)
			}
			v, _ := binary.Uvarint(raw)
			switch kind {
			case "bool":
				if v > 1 {
					return fmt.Errorf("%s: invalid bool", current)
				}
				entry.Value = v == 1
			case "uint32":
				if v > math.MaxUint32 {
					return fmt.Errorf("%s: uint32 overflow", current)
				}
				entry.Value = v
			case "int32":
				entry.Value = int32(v)
			case "uint64":
				entry.Value = strconv.FormatUint(v, 10)
			case "int64":
				entry.Value = strconv.FormatInt(int64(v), 10)
			}
		default:
			enum, ok := diagnosticEnums[kind]
			if !ok || wire != 0 {
				return fmt.Errorf("%s: unknown field type", current)
			}
			v, _ := binary.Uvarint(raw)
			entry.Kind = "enum"
			entry.Value = v
			entry.Enum = enum[v]
		}
		if err := diagnosticAppend(out, entry); err != nil {
			return err
		}
	}
	return nil
}

// Match fields to website-approved overlay/MFD metric identifiers. Arbitrary
// diagnostic paths cannot become remote controls or executable expressions.
func diagnosticMetricPath(spec MetricSpec) string {
	if len(spec.Path) == 0 {
		return ""
	}
	parts := []string{}
	message := "TelemetryStreamResponse"
	for i, tag := range spec.Path {
		field, ok := telemetryMessages[message][tag]
		if !ok {
			return ""
		}
		name := field.Name
		typ := strings.TrimPrefix(strings.TrimPrefix(field.Kind, "optional "), "repeated ")
		if strings.HasPrefix(field.Kind, "repeated ") && (spec.Kind == "repeated_float" || spec.Index > 0) {
			name = fmt.Sprintf("%s[%d]", name, spec.Index)
		}
		parts = append(parts, name)
		if i < len(spec.Path)-1 {
			if _, ok := telemetryMessages[typ]; !ok {
				return ""
			}
			message = typ
		}
	}
	return strings.Join(parts, ".")
}
func attachDiagnosticMetricKeys(snapshot *DiagnosticSnapshot, catalog []MetricSpec) {
	if snapshot == nil || snapshot.Error != "" {
		return
	}
	keys := map[string][]string{}
	for _, spec := range catalog {
		if spec.Kind == "unavailable" || spec.Kind == "count" {
			continue
		}
		label := diagnosticMetricPath(spec)
		if label == "" {
			continue
		}
		if spec.Kind == "gauge" {
			keys[label+".current"] = append(keys[label+".current"], spec.Key)
			keys[label+".max"] = append(keys[label+".max"], spec.Key)
		} else {
			keys[label] = append(keys[label], spec.Key)
		}
	}
	for i := range snapshot.Entries {
		snapshot.Entries[i].MetricKeys = keys[snapshot.Entries[i].Path]
	}
	b, err := json.Marshal(snapshot)
	if err != nil || len(b) > maxDiagnosticBytes {
		snapshot.Entries = []DiagnosticEntry{}
		snapshot.Error = "diagnostic exceeds 64 KiB limit"
	}
}

// appendUnknownField infers a value from the wire type alone: varint as a
// signed integer, fixed32/fixed64 as floating point, printable bytes as text,
// and bytes that parse completely as protobuf as a nested group. Anything
// else stays an opaque "unknown" entry.
func appendUnknownField(out *[]DiagnosticEntry, path string, wire uint64, raw []byte, depth int) error {
	entry := DiagnosticEntry{Path: path, Kind: "unknown", Value: fmt.Sprintf("wire %d, %d bytes", wire, len(raw))}
	switch wire {
	case 0:
		v, _ := binary.Uvarint(raw)
		entry.Kind, entry.Value = "int64", strconv.FormatInt(int64(v), 10)
	case 5:
		if v := float64(math.Float32frombits(binary.LittleEndian.Uint32(raw))); !math.IsNaN(v) && !math.IsInf(v, 0) {
			entry.Kind, entry.Value = "float", v
		}
	case 1:
		if v := math.Float64frombits(binary.LittleEndian.Uint64(raw)); !math.IsNaN(v) && !math.IsInf(v, 0) {
			entry.Kind, entry.Value = "double", v
		}
	case 2:
		if printableText(raw) {
			entry.Kind, entry.Value = "string", string(raw)
			break
		}
		if len(raw) != 0 && depth < 12 {
			var nested []DiagnosticEntry
			if decodeUnknownMessage(raw, path, &nested, depth+1) == nil && len(nested) != 0 {
				for _, item := range nested {
					if err := diagnosticAppend(out, item); err != nil {
						return err
					}
				}
				return nil
			}
		}
	}
	return diagnosticAppend(out, entry)
}

func printableText(raw []byte) bool {
	if len(raw) == 0 || len(raw) > 1024 || !utf8.Valid(raw) {
		return false
	}
	for _, r := range string(raw) {
		if r < 32 || r == 127 {
			return false
		}
	}
	return true
}

// decodeUnknownMessage succeeds only if every byte is a well-formed field.
func decodeUnknownMessage(data []byte, prefix string, out *[]DiagnosticEntry, depth int) error {
	repeats := map[int]int{}
	for len(data) != 0 {
		number, wire, raw, rest, err := nextProtobufField(data)
		if err != nil {
			return err
		}
		name := fmt.Sprintf("%s._unknown_%d", prefix, number)
		if repeats[number] > 0 && repeats[number] < 1000 {
			name = fmt.Sprintf("%s[%d]", name, repeats[number])
		}
		repeats[number]++
		if len(*out) >= maxDiagnosticEntries {
			return errors.New("diagnostic exceeds 2048 entries")
		}
		if err := appendUnknownField(out, name, uint64(wire), raw, depth); err != nil {
			return err
		}
		data = rest
	}
	return nil
}
