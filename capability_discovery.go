package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The game currently documents no RPC that lists every available telemetry
// field. Actions can be enumerated with ListTriggerableActions; new telemetry
// tags and enum values can only be reported after they occur in real frames.
// Discoveries are evidence, not executable commands or inferred field names.
type NewGameAction struct {
	Name     string `json:"name"`
	Category string `json:"category"`
	Holdable bool   `json:"holdable"`
}
type NewGameField struct {
	Path    string `json:"path"`
	Wire    int    `json:"wire"`
	Changed bool   `json:"changed,omitempty"`
}
type NewGameEnum struct {
	Path  string `json:"path"`
	Value string `json:"value"`
}
type CapabilityReport struct {
	ClientVersion     string          `json:"client_version"`
	ActionsChecked    bool            `json:"actions_checked"`
	TelemetryObserved bool            `json:"telemetry_observed"`
	ActionCount       int             `json:"action_count"`
	NewActions        []NewGameAction `json:"new_actions"`
	NewFields         []NewGameField  `json:"new_fields"`
	NewEnums          []NewGameEnum   `json:"new_enums"`
	Truncated         bool            `json:"truncated"`
}

const maxDiscoveryItems = 64

// Scan only protobuf framing and known local descriptors. Never guess unknown
// wire type 2 as an embedded message: it may be a string or opaque bytes.
func nextProtobufField(data []byte) (number, wire int, raw []byte, remain []byte, err error) {
	tag, n := binary.Uvarint(data)
	if n <= 0 || tag>>3 < 1 || tag>>3 > 536870911 {
		return 0, 0, nil, nil, errors.New("invalid protobuf tag")
	}
	data = data[n:]
	number, wire = int(tag>>3), int(tag&7)
	switch wire {
	case 0:
		_, n = binary.Uvarint(data)
		if n <= 0 {
			return 0, 0, nil, nil, errors.New("invalid protobuf varint")
		}
		return number, wire, data[:n], data[n:], nil
	case 1:
		if len(data) < 8 {
			return 0, 0, nil, nil, errors.New("truncated fixed64")
		}
		return number, wire, data[:8], data[8:], nil
	case 2:
		size, n := binary.Uvarint(data)
		if n <= 0 || size > 1024*1024 || size > uint64(len(data)-n) {
			return 0, 0, nil, nil, errors.New("invalid protobuf length")
		}
		end := n + int(size)
		return number, wire, data[n:end], data[end:], nil
	case 5:
		if len(data) < 4 {
			return 0, 0, nil, nil, errors.New("truncated fixed32")
		}
		return number, wire, data[:4], data[4:], nil
	default:
		return 0, 0, nil, nil, errors.New("unsupported protobuf wire type")
	}
}

func parseGameActionCatalog(data []byte) ([]NewGameAction, error) {
	if len(data) == 0 || len(data) > 65536 {
		return nil, errors.New("missing or oversized action list")
	}
	result := make([]NewGameAction, 0, 128)
	seen := map[string]bool{}
	for len(data) != 0 {
		number, wire, raw, remain, err := nextProtobufField(data)
		if err != nil {
			return nil, err
		}
		data = remain
		if number != 1 {
			continue
		}
		if wire != 2 || len(result) >= 512 {
			return nil, errors.New("invalid action entry")
		}
		entry := NewGameAction{}
		var hasName bool
		for len(raw) != 0 {
			num, typ, value, left, err := nextProtobufField(raw)
			if err != nil {
				return nil, err
			}
			raw = left
			switch num {
			case 1:
				if typ != 2 || hasName || len(value) == 0 || len(value) > 64 {
					return nil, errors.New("invalid action name")
				}
				entry.Name, hasName = string(value), true
			case 2:
				if typ != 2 || len(value) > 64 {
					return nil, errors.New("invalid action category")
				}
				entry.Category = string(value)
			case 3:
				if typ != 0 {
					return nil, errors.New("invalid holdable flag")
				}
				flag, _ := binary.Uvarint(value)
				if flag > 1 {
					return nil, errors.New("invalid holdable value")
				}
				entry.Holdable = flag == 1
			}
		}
		if !hasName || !validGameIdentifier(entry.Name) || !validGameCategory(entry.Category) || seen[entry.Name] {
			return nil, errors.New("invalid or duplicate game action")
		}
		seen[entry.Name] = true
		result = append(result, entry)
	}
	if len(result) == 0 {
		return nil, errors.New("game returned no triggerable actions")
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result, nil
}
func validGameIdentifier(name string) bool {
	if len(name) < 1 || len(name) > 64 || !((name[0] >= 'a' && name[0] <= 'z') || (name[0] >= 'A' && name[0] <= 'Z')) {
		return false
	}
	for i := 1; i < len(name); i++ {
		c := name[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' && c != '.' && c != ':' && c != '-' {
			return false
		}
	}
	return true
}
func validGameCategory(name string) bool {
	if len(name) > 64 {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' && c != '.' && c != ':' && c != '-' {
			return false
		}
	}
	return true
}

// This is deliberately a strict comparison against actions verified
// with PTU 5.0. A newly discovered action is never automatically executable.
func newActionsFromList(actions []NewGameAction) ([]NewGameAction, bool) {
	unknown, truncated := make([]NewGameAction, 0), false
	for _, action := range actions {
		if _, known := allowedGameActions[action.Name]; known {
			continue
		}
		if len(unknown) >= maxDiscoveryItems {
			truncated = true
			continue
		}
		unknown = append(unknown, action)
	}
	return unknown, truncated
}

type frameDiscoveries struct {
	Fields    []NewGameField
	Enums     []NewGameEnum
	Truncated bool
}

func scanFrameCapabilities(data []byte) (frameDiscoveries, error) {
	return telemetryMessages.scan(data)
}
func (messages messageSchema) scan(data []byte) (frameDiscoveries, error) {
	out := frameDiscoveries{}
	if len(data) > 1024*1024 {
		return out, errors.New("telemetry frame too large")
	}
	fieldSeen, enumSeen := map[string]bool{}, map[string]bool{}
	budget := 10000
	err := messages.scanMessageCapabilities(data, "TelemetryStreamResponse", "", &out, fieldSeen, enumSeen, 0, &budget)
	return out, err
}
func (messages messageSchema) scanMessageCapabilities(data []byte, name, prefix string, out *frameDiscoveries, fieldsSeen, enumsSeen map[string]bool, depth int, budget *int) error {
	if depth > 12 {
		return errors.New("telemetry exceeds nesting limit")
	}
	schema, ok := messages[name]
	if !ok {
		return errors.New("missing local telemetry descriptor")
	}
	for len(data) > 0 {
		*budget--
		if *budget < 0 {
			return errors.New("telemetry has too many fields")
		}
		number, wire, raw, remain, err := nextProtobufField(data)
		if err != nil {
			return err
		}
		data = remain
		field, known := schema[number]
		if !known {
			path := prefix + "_unknown_" + strconv.Itoa(number)
			if prefix != "" {
				path = prefix + "._unknown_" + strconv.Itoa(number)
			}
			key := fmt.Sprintf("%s:%d", path, wire)
			if !fieldsSeen[key] {
				fieldsSeen[key] = true
				if len(out.Fields) == maxDiscoveryItems {
					out.Truncated = true
				} else {
					out.Fields = append(out.Fields, NewGameField{Path: path, Wire: wire})
				}
			}
			continue
		}
		current := field.Name
		if prefix != "" {
			current = prefix + "." + field.Name
		}
		kind := strings.TrimPrefix(strings.TrimPrefix(field.Kind, "optional "), "repeated ")
		repeated := strings.HasPrefix(field.Kind, "repeated ")
		_, message := messages[kind]
		want := 0
		switch {
		case message || kind == "string":
			want = 2
		case kind == "double":
			want = 1
		case kind == "float":
			want = 5
		default:
			want = 0
		}
		compatible := wire == want || (repeated && kind == "float" && wire == 2)
		if !compatible {
			key := fmt.Sprintf("%s:%d", current, wire)
			if !fieldsSeen[key] {
				fieldsSeen[key] = true
				if len(out.Fields) == maxDiscoveryItems {
					out.Truncated = true
				} else {
					out.Fields = append(out.Fields, NewGameField{Path: current, Wire: wire, Changed: true})
				}
			}
			continue
		}
		if message {
			if err := messages.scanMessageCapabilities(raw, kind, current, out, fieldsSeen, enumsSeen, depth+1, budget); err != nil {
				return err
			}
			continue
		}
		if enum := diagnosticEnums[kind]; enum != nil {
			val, _ := binary.Uvarint(raw)
			if _, known := enum[val]; !known {
				signed := strconv.FormatInt(int64(val), 10)
				key := current + ":" + signed
				if !enumsSeen[key] {
					enumsSeen[key] = true
					if len(out.Enums) == maxDiscoveryItems {
						out.Truncated = true
					} else {
						out.Enums = append(out.Enums, NewGameEnum{Path: current, Value: signed})
					}
				}
			}
		}
	}
	return nil
}

func (a *Application) observeCapabilities(frame []byte, session ...*gameSession) {
	messages := telemetryMessages
	if len(session) > 0 {
		messages = session[0].messages
	}
	obs, err := messages.scan(frame)
	if err != nil {
		logLine("game capability scan: " + err.Error())
		return
	}
	a.mu.Lock()
	if len(session) > 0 && a.session != session[0] {
		a.mu.Unlock()
		return
	}
	report := &a.capabilities
	if !report.TelemetryObserved {
		report.TelemetryObserved = true
		a.capabilityRevision++
	}
	if a.discoveryFields == nil {
		a.discoveryFields = make(map[string]bool)
	}
	if a.discoveryEnums == nil {
		a.discoveryEnums = make(map[string]bool)
	}
	updated := false
	for _, entry := range obs.Fields {
		key := fmt.Sprintf("%s:%d:%t", entry.Path, entry.Wire, entry.Changed)
		if a.discoveryFields[key] {
			continue
		}
		if len(report.NewFields) < maxDiscoveryItems {
			a.discoveryFields[key] = true
			report.NewFields = append(report.NewFields, entry)
			updated = true
		} else if !report.Truncated {
			report.Truncated = true
			updated = true
		}
	}
	for _, entry := range obs.Enums {
		key := entry.Path + ":" + entry.Value
		if a.discoveryEnums[key] {
			continue
		}
		if len(report.NewEnums) < maxDiscoveryItems {
			a.discoveryEnums[key] = true
			report.NewEnums = append(report.NewEnums, entry)
			updated = true
		} else if !report.Truncated {
			report.Truncated = true
			updated = true
		}
	}
	if obs.Truncated && !report.Truncated {
		report.Truncated = true
		updated = true
	}
	if updated {
		a.capabilityRevision++
	}
	a.mu.Unlock()
	if updated {
		a.update()
	}
}

func (a *Application) probeCapabilities() error {
	a.mu.RLock()
	session := a.session
	a.mu.RUnlock()
	if session == nil || session.protocol != protocolTelemetry {
		return errNoSession
	}
	payload, err := session.unary("/sc.game.telemetry.v1.GameTelemetryService/ListTriggerableActions", nil)
	if err != nil {
		return err
	}
	actions, err := parseGameActionCatalog(payload)
	if err != nil {
		return err
	}
	newActions, truncated := newActionsFromList(actions)
	a.mu.Lock()
	if a.session != session || !a.gameConnected {
		a.mu.Unlock()
		return errNoSession
	}
	a.availableActions = make(map[string]bool)
	for _, act := range actions {
		if hold, allowed := allowedGameActions[act.Name]; allowed && !strings.EqualFold(act.Category, "axis") {
			a.availableActions[act.Name] = hold && act.Holdable
		}
	}
	a.capabilities.ActionsChecked = true
	a.capabilities.ActionCount = len(actions)
	a.capabilities.NewActions = newActions
	a.capabilities.Truncated = a.capabilities.Truncated || truncated
	a.capabilityRevision++
	a.discoveryActionsProbed = true
	a.mu.Unlock()
	a.update()
	return nil
}

func (a *Application) runCapabilityProbe() {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		a.mu.RLock()
		ready, scanned := a.gameConnected, a.discoveryActionsProbed
		a.mu.RUnlock()
		// The action catalog RPC is a 5.0 feature. In LIVE 4.10 it
		// returns UNIMPLEMENTED (gRPC status 12) by design.
		if ready && !scanned && a.gameSupportsActionCatalog() {
			if err := a.probeCapabilities(); err != nil {
				logLine("game capability catalog: " + err.Error())
			} else {
				logLine("game capability catalog: ListTriggerableActions verified")
			}
		}
		<-ticker.C
	}
}

func (a *Application) capabilityAlertCounts() (int, int, int, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	r := a.capabilities
	return len(r.NewActions), len(r.NewFields), len(r.NewEnums), !a.capabilityNotified && (len(r.NewActions)+len(r.NewFields)+len(r.NewEnums) > 0 || r.Truncated)
}
func (a *Application) markCapabilityNotified() {
	a.mu.Lock()
	a.capabilityNotified = true
	a.mu.Unlock()
}
func (a *Application) capabilityReport() (CapabilityReport, uint64) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := a.capabilities
	out.ClientVersion = appVersion
	out.NewActions = append([]NewGameAction{}, out.NewActions...)
	out.NewFields = append([]NewGameField{}, out.NewFields...)
	out.NewEnums = append([]NewGameEnum{}, out.NewEnums...)
	return out, a.capabilityRevision
}
func (a *Application) syncCapabilityReport() int {
	cfg := a.getConfig()
	if cfg.Token == "" {
		return 0
	}
	report, revision := a.capabilityReport()
	if !report.ActionsChecked && !report.TelemetryObserved {
		return 0
	}
	a.mu.Lock()
	if a.capabilityUploadedRevision == revision && a.capabilityUploadedToken == cfg.Token || time.Since(a.capabilityLastAttempt) < 15*time.Second || time.Now().Before(a.capabilityRetryAfter) {
		a.mu.Unlock()
		return 0
	}
	a.capabilityLastAttempt = time.Now()
	a.mu.Unlock()
	_, code, err := a.request("POST", "/wp-json/sccnc/v1/copilot/capabilities", report, true)
	if err != nil {
		if code == 404 || code == 405 {
			// Old sites do not have this optional route. Back off without
			// interrupting their existing telemetry and control APIs.
			a.mu.Lock()
			a.capabilityRetryAfter = time.Now().Add(2 * time.Minute)
			a.mu.Unlock()
		}
		logLine("capability report: " + err.Error())
		return code
	}
	a.mu.Lock()
	a.capabilityUploadedRevision = revision
	a.capabilityUploadedToken = cfg.Token
	a.mu.Unlock()
	return code
}
