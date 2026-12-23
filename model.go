package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type Measure struct {
	Current float64 `json:"current"`
	Max     float64 `json:"max"`
}

// MetricSpec is supplied by the website. Protobuf paths, display rules and
// overlay order can be updated server-side without rebuilding the native client.
type MetricSpec struct {
	Key      string  `json:"key"`
	Label    string  `json:"label"`
	Short    string  `json:"short"`
	Group    string  `json:"group"`
	Path     []int   `json:"path"`
	Index    int     `json:"index,omitempty"`
	Kind     string  `json:"kind"`
	Display  string  `json:"display"`
	Bar      bool    `json:"bar"`
	Max      float64 `json:"max"`
	Explicit bool    `json:"explicit,omitempty"`
}

func defaultCatalog() []MetricSpec {
	return []MetricSpec{
		{Key: "uec_balance", Label: "Wallet", Short: "Wallet", Group: "wallet", Path: []int{6, 2, 4}, Kind: "int64", Display: "auec"},
		{Key: "health", Label: "HP", Short: "HP", Group: "character", Path: []int{6, 1, 1}, Kind: "gauge", Display: "percent", Bar: true},
		{Key: "hunger", Label: "Hunger", Short: "Hunger", Group: "character", Path: []int{6, 1, 3}, Kind: "gauge", Display: "percent", Bar: true},
		{Key: "thirst", Label: "Thirst", Short: "Thirst", Group: "character", Path: []int{6, 1, 4}, Kind: "gauge", Display: "percent", Bar: true},
		{Key: "body_temperature", Label: "Body temp", Short: "Temp", Group: "character", Path: []int{6, 1, 5}, Kind: "gauge", Display: "celsius"},
		{Key: "external_temperature", Label: "Ext temp", Short: "Ext temp", Group: "character", Path: []int{6, 3, 1}, Kind: "float"},
		{Key: "breathable_atmosphere", Label: "Atmo", Short: "Atmo", Group: "character", Path: []int{6, 3, 3}, Kind: "bool"},
		{Key: "locomotion", Label: "Move", Short: "Move", Group: "character", Path: []int{6, 2, 1}, Kind: "enum"},
		{Key: "crew_role", Label: "Role", Short: "Role", Group: "character", Path: []int{6, 2, 2}, Kind: "enum"},
		{Key: "ship_name", Label: "Name", Short: "Name", Group: "ship", Path: []int{3, 2, 1}, Kind: "string"},
		{Key: "ship_class", Label: "Class", Short: "Class", Group: "ship", Path: []int{3, 2, 2}, Kind: "string"},
		{Key: "ship_manufacturer", Label: "Manufacturer", Short: "Maker", Group: "ship", Path: []int{3, 2, 3}, Kind: "string"},
		{Key: "speed", Label: "Speed", Short: "SPD", Group: "ship", Path: []int{3, 2, 8, 3, 1}, Kind: "float", Display: "speed_mps"},
		{Key: "altitude", Label: "Altitude", Short: "ALT", Group: "ship", Path: []int{3, 2, 8, 3, 6}, Kind: "float", Display: "meters"},
		{Key: "radar_altitude", Label: "Radar altitude", Short: "RALT", Group: "ship", Path: []int{3, 2, 8, 3, 7}, Kind: "float", Display: "meters"},
		{Key: "vertical_speed", Label: "Vertical speed", Short: "V/S", Group: "ship", Path: []int{3, 2, 8, 3, 8}, Kind: "float", Display: "speed_mps"},
		{Key: "hydrogen_fuel", Label: "Hydrogen fuel", Short: "H2", Group: "ship", Path: []int{3, 2, 8, 3, 2}, Kind: "float", Display: "percent", Max: 1, Bar: true},
		{Key: "quantum_fuel", Label: "Quantum fuel", Short: "QT", Group: "ship", Path: []int{3, 2, 8, 3, 3}, Kind: "float", Display: "percent", Max: 1, Bar: true},
		{Key: "boost", Label: "Boost reserves", Short: "BST", Group: "ship", Path: []int{3, 2, 8, 3, 5, 3}, Kind: "float", Display: "percent", Max: 1, Bar: true},
		{Key: "landing_gear", Label: "Landing gear", Short: "Gear", Group: "ship", Path: []int{3, 2, 8, 1, 2}, Kind: "enum", Display: "gear"},
		{Key: "vtol", Label: "VTOL", Short: "VTOL", Group: "ship", Path: []int{3, 2, 8, 1, 3}, Kind: "enum", Display: "vtol"},
		{Key: "shields", Label: "Shield", Short: "Shield", Group: "ship", Path: []int{3, 2, 10, 1}, Kind: "float", Display: "percent", Max: 1, Bar: true},
		{Key: "hull", Label: "Hull", Short: "Hull", Group: "ship", Path: []int{3, 2, 11}, Kind: "float", Display: "percent", Max: 1, Bar: true},
		// No numerical cooler load/temperature is defined in the verified PTU schema.
		// Remains unavailable rather than misrepresenting an annunciator enum as percent.
		{Key: "cooling", Label: "Cooling", Short: "Cooling", Group: "ship", Kind: "unavailable", Display: "percent", Max: 1, Bar: true},
	}
}

// catalogValidationError reports the exact contract mismatch without logging
// remote labels or the authenticated settings payload.
func catalogValidationError(in []MetricSpec) error {
	if len(in) < 1 || len(in) > 224 {
		return fmt.Errorf("catalog item count %d outside 1..224", len(in))
	}
	seen := map[string]bool{}
	for i, item := range in {
		bad := func(why string) error {
			return fmt.Errorf("metric %d key %q: %s", i, item.Key, why)
		}
		if len(item.Key) < 1 || len(item.Key) > 48 || !utf8.ValidString(item.Key) {
			return bad("invalid key")
		}
		if seen[item.Key] {
			return bad("duplicate key")
		}
		seen[item.Key] = true
		// WordPress serves localized labels. Validate lengths in Unicode
		// characters, not UTF-8 bytes (e.g. Cyrillic may use 2 bytes/rune).
		if !utf8.ValidString(item.Label) || utf8.RuneCountInString(item.Label) > 50 || len(item.Label) > 256 {
			return bad("invalid localized label")
		}
		if !utf8.ValidString(item.Short) || utf8.RuneCountInString(item.Short) > 24 || len(item.Short) > 128 {
			return bad("invalid short label")
		}
		if item.Group != "wallet" && item.Group != "character" && item.Group != "ship" && item.Group != "actions" {
			return bad("unsupported group")
		}
		switch item.Kind {
		case "float", "repeated_float", "gauge", "int64", "string", "bool", "enum", "count":
			if len(item.Path) < 1 || len(item.Path) > 9 {
				return bad("path length outside 1..9")
			}
		case "unavailable":
			if len(item.Path) != 0 {
				return bad("unavailable metric unexpectedly has a path")
			}
		default:
			return bad("unsupported kind")
		}
		for _, tag := range item.Path {
			if tag <= 0 || tag > 4095 {
				return bad("invalid protobuf tag")
			}
		}
		if item.Index < 0 || item.Index > 32 {
			return bad("repeated index outside 0..32")
		}
		switch item.Display {
		case "", "percent", "auec", "meters", "speed_mps", "celsius", "gear", "vtol", "deployment", "door_open", "door_lock", "master_mode", "annunciator", "unix_ms", "operator_mode", "quantum_state", "game_state":
		default:
			return bad("unsupported display mode")
		}
		if math.IsNaN(item.Max) || math.IsInf(item.Max, 0) || item.Max < 0 || item.Max > 1e9 {
			return bad("invalid display maximum")
		}
	}
	return nil
}

func validCatalog(in []MetricSpec) bool {
	return catalogValidationError(in) == nil
}

// filterUploadMetrics enforces the website's published type/range contract
// before submitting a whole telemetry packet. Some game versions can emit a
// sentinel or otherwise out-of-range value for one field; that field must not
// make every other valid metric disappear from the browser MFD.
// The site remains the authoritative validation and authorization boundary.
func filterUploadMetrics(metrics map[string]interface{}, catalog []MetricSpec) (map[string]interface{}, map[string]string) {
	specs := make(map[string]MetricSpec, len(catalog))
	for _, spec := range catalog {
		specs[spec.Key] = spec
	}
	accepted := make(map[string]interface{}, len(metrics))
	rejected := make(map[string]string)
	validNumber := func(v float64) bool {
		return !math.IsNaN(v) && !math.IsInf(v, 0) && math.Abs(v) <= 1e12
	}
	for key, value := range metrics {
		spec, ok := specs[key]
		if !ok {
			rejected[key] = "not in current website catalog"
			continue
		}
		reason := ""
		switch spec.Kind {
		case "float", "count", "repeated_float":
			v, isFloat := value.(float64)
			if !isFloat {
				reason = "unexpected numeric type"
			} else if !validNumber(v) {
				reason = "numeric value outside website limits"
			}
		case "int64", "enum":
			if _, isInt := value.(int64); !isInt {
				reason = "unexpected integer type"
			}
		case "bool":
			if _, isBool := value.(bool); !isBool {
				reason = "unexpected boolean type"
			}
		case "string":
			v, isString := value.(string)
			if !isString {
				reason = "unexpected string type"
			} else if len(v) > 256 || !utf8.ValidString(v) || strings.IndexFunc(v, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
				reason = "string violates website limits"
			}
		case "gauge":
			v, isGauge := value.(Measure)
			if !isGauge {
				reason = "unexpected gauge type"
			} else if !validNumber(v.Current) || !validNumber(v.Max) || v.Max < 0 {
				reason = "gauge value outside website limits"
			}
		default:
			reason = "metric type not uploadable"
		}
		if reason != "" {
			rejected[key] = reason
			continue
		}
		accepted[key] = value
	}
	return accepted, rejected
}

type TilePoint struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

type Settings struct {
	Position          string               `json:"position"`
	Layout            string               `json:"layout"`
	Theme             string               `json:"theme"`
	AutoFallbackTheme string               `json:"auto_fallback_theme"`
	TileBorders       bool                 `json:"tile_borders"`
	BackgroundOpacity int                  `json:"background_opacity"`
	OverlayHotkey     string               `json:"overlay_hotkey"`
	TilePositions     map[string]TilePoint `json:"tile_positions"`
	Overlay           map[string]bool      `json:"overlay"`
	RemoteMFD         bool                 `json:"remote_mfd"`
	WebRTC            bool                 `json:"webrtc"`
	TelemetrySync     bool                 `json:"telemetry_sync"`

	DiagnosticOverlay map[string]bool `json:"diagnostic_overlay,omitempty"`
	DiagnosticMFD     map[string]bool `json:"diagnostic_mfd,omitempty"`
	Revision          int64           `json:"revision"`
	Catalog           []MetricSpec    `json:"catalog,omitempty"`
}

type AppConfig struct {
	Server   string   `json:"server"`
	Token    string   `json:"token"`
	Settings Settings `json:"settings"`
}

// Raw proto3 decoding of the explicitly documented game schema. No field name inference.
type wireField struct {
	typ int
	raw []byte
	u   uint64
}

func fields(data []byte) (map[int]wireField, error) {
	out := make(map[int]wireField)
	for len(data) > 0 {
		tag, n := binary.Uvarint(data)
		if n <= 0 || tag == 0 {
			return nil, errors.New("invalid protobuf field")
		}
		data = data[n:]
		number, typ := int(tag>>3), int(tag&7)
		var item wireField
		item.typ = typ
		switch typ {
		case 0:
			u, n := binary.Uvarint(data)
			if n <= 0 {
				return nil, errors.New("invalid proto varint")
			}
			item.u = u
			data = data[n:]
		case 1:
			if len(data) < 8 {
				return nil, errors.New("truncated proto fixed64")
			}
			item.raw = data[:8]
			data = data[8:]
		case 2:
			size, n := binary.Uvarint(data)
			if n <= 0 || size > uint64(len(data)-n) || size > 1024*1024 {
				return nil, errors.New("invalid proto length")
			}
			item.raw = data[n : n+int(size)]
			data = data[n+int(size):]
		case 5:
			if len(data) < 4 {
				return nil, errors.New("truncated proto fixed32")
			}
			item.raw = data[:4]
			data = data[4:]
		default:
			return nil, errors.New("unsupported proto wire type")
		}
		out[number] = item
	}
	return out, nil
}
func path(raw []byte, steps ...int) (wireField, bool) {
	var f wireField
	for i, n := range steps {
		record, e := fields(raw)
		if e != nil {
			return f, false
		}
		item, ok := record[n]
		if !ok {
			return f, false
		}
		if i < len(steps)-1 && item.typ != 2 {
			return f, false
		}
		f = item
		raw = item.raw
	}
	return f, true
}
func scalar(raw []byte, steps ...int) (float64, bool) {
	if len(steps) < 1 {
		return 0, false
	}
	// Proto3 omitted float fields are semantically zero when enclosing message exists.
	parent, ok := path(raw, steps[:len(steps)-1]...)
	if !ok || parent.typ != 2 {
		return 0, false
	}
	item, ok := path(parent.raw, steps[len(steps)-1])
	if !ok {
		return 0, true
	}
	if item.typ != 5 {
		return 0, false
	}
	value := float64(math.Float32frombits(binary.LittleEndian.Uint32(item.raw)))
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, false
	}
	return value, true
}

// Read an exact int64 varint (actor.state.uec_balance); 0 is valid in proto3.
func integer(raw []byte, steps ...int) (int64, bool) {
	if len(steps) < 1 {
		return 0, false
	}
	parent, ok := path(raw, steps[:len(steps)-1]...)
	if !ok || parent.typ != 2 {
		return 0, false
	}
	item, ok := path(parent.raw, steps[len(steps)-1])
	if !ok {
		return 0, true
	}
	if item.typ != 0 {
		return 0, false
	}
	return int64(item.u), true
}

func gauge(raw []byte, steps ...int) (Measure, bool) {
	f, ok := path(raw, steps...)
	if !ok || f.typ != 2 {
		return Measure{}, false
	}
	r, e := fields(f.raw)
	if e != nil {
		return Measure{}, false
	}
	read := func(num int) float64 {
		if p, yes := r[num]; yes && p.typ == 5 {
			return float64(math.Float32frombits(binary.LittleEndian.Uint32(p.raw)))
		}
		return 0
	}
	current, max := read(1), read(2)
	if math.IsNaN(current) || math.IsInf(current, 0) || math.IsNaN(max) || math.IsInf(max, 0) {
		return Measure{}, false
	}
	return Measure{current, max}, true
}
func decodeGameFrame(frame []byte) map[string]interface{} {
	result := make(map[string]interface{})
	var scalars = map[string][]int{
		"speed": {3, 2, 8, 3, 1}, "hydrogen_fuel": {3, 2, 8, 3, 2}, "quantum_fuel": {3, 2, 8, 3, 3},
		"altitude": {3, 2, 8, 3, 6}, "radar_altitude": {3, 2, 8, 3, 7}, "vertical_speed": {3, 2, 8, 3, 8},
		"heading": {3, 2, 8, 3, 10}, "boost": {3, 2, 8, 3, 5, 3}, "shields": {3, 2, 10, 1}, "hull": {3, 2, 11},
		"heart_rate": {6, 1, 7},
	}
	for key, steps := range scalars {
		if v, ok := scalar(frame, steps...); ok {
			result[key] = v
		}
	}
	var gauges = map[string][]int{
		"g_force": {3, 2, 8, 3, 4}, "health": {6, 1, 1}, "oxygen": {6, 1, 2}, "hunger": {6, 1, 3}, "thirst": {6, 1, 4},
	}
	for key, steps := range gauges {
		if v, ok := gauge(frame, steps...); ok {
			result[key] = v
		}
	}
	if n, ok := integer(frame, 6, 2, 4); ok && n >= 0 {
		result["uec_balance"] = n
	}
	return result
}

func formattedMetric(value interface{}) (string, float64, bool) {
	var v float64
	var max float64
	switch v1 := value.(type) {
	case Measure:
		v = v1.Current
		max = v1.Max
	case float64:
		v = v1
	case json.Number:
		v, _ = v1.Float64()
	case int64:
		return strconv.FormatInt(v1, 10), 0, false
	default:
		return "—", 0, false
	}
	var label string
	if math.Abs(v) >= 100 {
		label = strconv.FormatFloat(v, 'f', 0, 64)
	} else {
		label = strconv.FormatFloat(v, 'f', 1, 64)
	}
	if max > 0 {
		return label, math.Max(0, math.Min(1, v/max)), true
	}
	return strings.TrimSpace(label), 0, false
}

func protoString(raw []byte, steps ...int) (string, bool) {
	f, ok := path(raw, steps...)
	if !ok || f.typ != 2 || !utf8.Valid(f.raw) || len(f.raw) > 256 {
		return "", false
	}
	return string(f.raw), true
}
func protoEnum(raw []byte, steps ...int) (int64, bool) {
	if len(steps) == 0 {
		return 0, false
	}
	parent, ok := path(raw, steps[:len(steps)-1]...)
	if !ok || parent.typ != 2 {
		return 0, false
	}
	field, ok := path(parent.raw, steps[len(steps)-1])
	if !ok {
		return 0, true
	}
	if field.typ != 0 {
		return 0, false
	}
	return int64(field.u), true
}

// Count repeated fields, retaining legitimate empty-list zero values.
func protoCount(raw []byte, steps ...int) (float64, bool) {
	if len(steps) == 0 {
		return 0, false
	}
	var b []byte
	if len(steps) == 1 {
		b = raw
	} else {
		parent, ok := path(raw, steps[:len(steps)-1]...)
		if !ok || parent.typ != 2 {
			return 0, false
		}
		b = parent.raw
	}
	count := 0
	for len(b) > 0 {
		tag, n := binary.Uvarint(b)
		if n <= 0 || tag == 0 {
			return 0, false
		}
		b = b[n:]
		if int(tag>>3) == steps[len(steps)-1] {
			count++
		}
		switch tag & 7 {
		case 0:
			_, n = binary.Uvarint(b)
			if n <= 0 {
				return 0, false
			}
			b = b[n:]
		case 1:
			if len(b) < 8 {
				return 0, false
			}
			b = b[8:]
		case 2:
			k, n := binary.Uvarint(b)
			if n <= 0 || k > uint64(len(b)-n) {
				return 0, false
			}
			b = b[n+int(k):]
		case 5:
			if len(b) < 4 {
				return 0, false
			}
			b = b[4:]
		default:
			return 0, false
		}
	}
	return float64(count), true
}

// Each nested protobuf message is indexed at most once per frame, even with
// dozens of site-defined metrics that share the same vehicle/actor parents.
type protoNode struct {
	raw     []byte
	loaded  bool
	members map[int]wireField
	nodes   map[int]*protoNode
}

func (p *protoNode) member(tag int) (wireField, bool) {
	if !p.loaded {
		p.loaded = true
		p.members, _ = fields(p.raw)
	}
	f, ok := p.members[tag]
	return f, ok
}
func (p *protoNode) child(tag int) (*protoNode, bool) {
	f, ok := p.member(tag)
	if !ok || f.typ != 2 {
		return nil, false
	}
	if p.nodes == nil {
		p.nodes = make(map[int]*protoNode)
	}
	node, ok := p.nodes[tag]
	if !ok {
		node = &protoNode{raw: f.raw}
		p.nodes[tag] = node
	}
	return node, true
}
func (p *protoNode) parent(path []int) (*protoNode, bool) {
	r := p
	for _, tag := range path {
		next, ok := r.child(tag)
		if !ok {
			return nil, false
		}
		r = next
	}
	return r, true
}
func (p *protoNode) at(path []int) (wireField, bool) {
	if len(path) == 0 {
		return wireField{}, false
	}
	parent, ok := p.parent(path[:len(path)-1])
	if !ok {
		return wireField{}, false
	}
	return parent.member(path[len(path)-1])
}
func decodeWithCatalog(frame []byte, catalog []MetricSpec) map[string]interface{} {
	out := make(map[string]interface{}, len(catalog))
	root := &protoNode{raw: frame}
	for _, item := range catalog {
		if item.Kind == "unavailable" || len(item.Path) == 0 {
			continue
		}
		if item.Key == "location_hierarchy" {
			if loc, ok := root.at([]int{6, 2, 6}); ok && loc.typ == 2 {
				if list, valid := repeatedMessages(loc.raw, 1, 32); valid {
					var parts []string
					for _, p := range list {
						if n, ok := path(p, 2); ok && n.typ == 2 && len(n.raw) > 0 && len(n.raw) <= 256 && utf8.Valid(n.raw) {
							parts = append(parts, string(n.raw))
						}
					}
					if text := strings.Join(parts, " > "); text != "" && len(text) <= 256 {
						out[item.Key] = text
					}
				}
			}
			continue
		}
		value, ok := root.at(item.Path)
		parentOK := true
		if !ok && item.Explicit {
			continue // absent fields in the new catalog are not synthetic zero values
		}
		if !ok && (item.Kind == "float" || item.Kind == "enum" || item.Kind == "int64" || item.Kind == "bool" || item.Kind == "count") {
			_, parentOK = root.parent(item.Path[:len(item.Path)-1])
			if !parentOK {
				continue
			}
		}
		switch item.Kind {
		case "float":
			if ok && item.Key == "quantum_distance" && value.typ == 1 {
				v := math.Float64frombits(binary.LittleEndian.Uint64(value.raw))
				if !math.IsNaN(v) && math.Abs(v) <= 1e12 {
					out[item.Key] = v
				}
				continue
			}
			if !ok {
				// These measurements have been observed absent despite their parent
				// message existing. Absence must never become 0 HP / 0% fuel.
				if item.Key != "hull" && item.Key != "quantum_fuel" && item.Key != "shields" && item.Key != "altitude" && item.Key != "radar_altitude" && item.Key != "hydrogen_fuel" && item.Key != "boost" {
					out[item.Key] = float64(0) // proto3 implicit scalar zero
				}
				break
			}
			if value.typ != 5 {
				break
			}
			bits := binary.LittleEndian.Uint32(value.raw)
			if (item.Key == "altitude" || item.Key == "radar_altitude") && bits == 0x7f7fffff {
				out[item.Key] = nil // explicit unavailable reading, clear stale altitude
				break
			}
			v := float64(math.Float32frombits(bits))
			if !math.IsNaN(v) && !math.IsInf(v, 0) && math.Abs(v) <= 1e12 {
				out[item.Key] = v
			}
		case "repeated_float":
			if node, yes := root.parent(item.Path[:len(item.Path)-1]); yes {
				if v, yes := repeatedFloatAt(node.raw, item.Path[len(item.Path)-1], item.Index); yes {
					out[item.Key] = v
				}
			}
		case "gauge":
			if !ok || value.typ != 2 {
				break
			}
			nested, e := fields(value.raw)
			if e != nil {
				break
			}
			read := func(tag int) (float64, bool) {
				f, exists := nested[tag]
				if !exists {
					return 0, true
				}
				if f.typ != 5 {
					return 0, false
				}
				v := float64(math.Float32frombits(binary.LittleEndian.Uint32(f.raw)))
				return v, !math.IsNaN(v) && !math.IsInf(v, 0)
			}
			current, good1 := read(1)
			max, good2 := read(2)
			if good1 && good2 {
				out[item.Key] = Measure{Current: current, Max: max}
			}
		case "int64", "enum":
			if !ok {
				if item.Kind == "int64" || (item.Key != "landing_gear" && item.Key != "vtol") {
					out[item.Key] = int64(0)
				}
				break
			}
			if value.typ == 0 {
				out[item.Key] = int64(value.u)
			}
		case "bool":
			if !ok {
				out[item.Key] = false
				break
			}
			if value.typ == 0 {
				out[item.Key] = value.u != 0
			}
		case "string":
			if ok && value.typ == 2 && len(value.raw) <= 256 && utf8.Valid(value.raw) && len(value.raw) > 0 {
				out[item.Key] = string(value.raw)
			}
		case "count":
			// Repeated fields use the same parent but the generic index retains
			// only the last occurrence. Scan the parent wire message for count.
			if node, yes := root.parent(item.Path[:len(item.Path)-1]); yes {
				if n, yes := protoCount(node.raw, item.Path[len(item.Path)-1]); yes {
					out[item.Key] = n
				}
			}
		}
	}
	return out
}

// Space-separated thousands are easier to scan in the narrow in-game overlay.
// Formatting operates on decimal text to support the entire signed int64 range.
func formatGroupedInt(value int64) string {
	s := strconv.FormatInt(value, 10)
	prefix := ""
	if strings.HasPrefix(s, "-") {
		prefix, s = "-", s[1:]
	}
	if len(s) <= 3 {
		return prefix + s
	}
	var out strings.Builder
	out.WriteString(prefix)
	first := len(s) % 3
	if first == 0 {
		first = 3
	}
	out.WriteString(s[:first])
	for i := first; i < len(s); i += 3 {
		out.WriteByte(' ')
		out.WriteString(s[i : i+3])
	}
	return out.String()
}

// Presentation is schema-driven. A new field/label/scale can be changed on the
// WordPress site without distributing new binaries.
func displayMetric(item MetricSpec, value interface{}) (string, float64, bool, bool) {
	return displayMetricWithShip(item, value, "")
}

func displayMetricWithShip(item MetricSpec, value interface{}, shipClass string) (string, float64, bool, bool) {
	if value == nil {
		return "—", 0, false, false
	}
	var current, max float64
	switch v := value.(type) {
	case string:
		return v, 0, false, false
	case bool:
		if item.Key == "breathable_atmosphere" {
			if v {
				return "Safe", 0, false, false
			}
			return "Dangerous", 0, false, false
		}
		if v {
			return "ON", 0, false, false
		}
		return "OFF", 0, false, false
	case int64:
		if item.Display == "unix_ms" {
			return time.UnixMilli(v).UTC().Format("2006-01-02 15:04:05"), 0, false, false
		}
		if item.Display == "auec" {
			return formatGroupedInt(v) + " aUEC", 0, false, false
		}
		if item.Display == "gear" {
			switch v {
			case 1:
				return "Retracted", 0, false, false
			case 2, 3:
				return "Deployed", 0, false, false // 2 is Deploying in proto; player-observed deployed
			default:
				return "—", 0, false, false
			}
		}
		if item.Display == "vtol" {
			if v == 3 && shipClass == "RSI_Galaxy" {
				return "Not supported", 0, false, false
			}
			switch v {
			case 1:
				return "Retracted", 0, false, false
			case 2:
				return "Deploying", 0, false, false
			case 3:
				return "Deployed", 0, false, false
			default:
				return "—", 0, false, false
			}
		}
		if label := enumMetricDisplay(item.Display, v); label != "" {
			return label, 0, false, false
		}
		current = float64(v)
	case float64:
		current = v
	case Measure:
		current, max = v.Current, v.Max
	default:
		return "—", 0, false, false
	}
	if math.IsNaN(current) || math.IsInf(current, 0) || math.Abs(current) > 1e12 {
		return "—", 0, false, false
	}
	switch item.Display {
	case "speed_mps":
		// Speed is signed; zero is a real measurement and negative descent is retained.
		return strconv.FormatFloat(math.Round(current), 'f', 0, 64) + " m/s", 0, false, false
	case "meters":
		return strconv.FormatFloat(math.Round(current*10)/10, 'f', 1, 64) + " m", 0, false, false
	case "celsius":
		return strconv.FormatFloat(math.Round(current*10)/10, 'f', 1, 64) + " °C", 0, false, false
	}
	if max <= 0 {
		max = item.Max
	}
	var rate float64
	if item.Display == "percent" {
		if max <= 0 {
			return "—", 0, false, false
		}
		rate = current / max
		return strconv.FormatFloat(math.Round(rate*100), 'f', 0, 64) + "%", math.Max(0, math.Min(rate, 1)), item.Bar, rate > 1
	}
	label := strconv.FormatFloat(current, 'f', 1, 64)
	if math.Abs(current) >= 100 || current == math.Trunc(current) {
		label = strconv.FormatFloat(current, 'f', 0, 64)
	}
	if max > 0 {
		rate = current / max
	}
	return label, math.Max(0, math.Min(1, rate)), item.Bar && max > 0, rate > 1
}

// Enums are the documented numeric wire values, not inferred statuses.
func enumMetricDisplay(display string, value int64) string {
	var names []string
	switch display {
	case "game_state":
		names = []string{"—", "Front end", "Loading", "In game"}
	case "quantum_state":
		names = []string{"—", "Off", "Idle", "Aligning", "Traveling", "Cooldown"}
	case "operator_mode":
		names = []string{"—", "Inactive", "Flight", "Combat", "Turret", "Missile", "Scanning", "Mining", "Quantum navigation", "Refueling", "—", "Salvage"}
	case "deployment":
		names = []string{"—", "Retracted", "Deploying", "Deployed", "Retracting"}
	case "door_open":
		names = []string{"—", "Opened", "Closed"}
	case "door_lock":
		names = []string{"—", "Unlocked", "Locked"}
	case "master_mode":
		names = []string{"—", "NAV", "SCM", "Stealth"}
	case "annunciator":
		names = []string{"—", "Nominal", "OFF", "Minor flashing", "Minor alert", "Major flashing", "Major alert"}
	default:
		return ""
	}
	if value < 0 || value >= int64(len(names)) {
		return "—"
	}
	return names[value]
}

// Temperature UX boundaries; not game-confirmed medical thresholds.
// 0 normal, 1 blue (<34°C), 2 yellow (>37°C), 3 red (>39°C).
func bodyTemperatureLevel(item MetricSpec, value interface{}) int {
	if item.Display != "celsius" || value == nil {
		return 0
	}
	var temp float64
	switch v := value.(type) {
	case Measure:
		temp = v.Current
	case float64:
		temp = v
	default:
		return 0
	}
	if math.IsNaN(temp) || math.IsInf(temp, 0) {
		return 0
	}
	if temp < 34 {
		return 1
	}
	if temp > 39 {
		return 3
	}
	if temp > 37 {
		return 2
	}
	return 0
}

// Carry every top-level protobuf message (including tags unknown to this
// client) intact. Used to compose a complete recent state across incremental
// gRPC messages; the website can decode future fields from original wire data.
func splitTopLevel(frame []byte) (map[int][]byte, bool) {
	out := make(map[int][]byte)
	for len(frame) > 0 {
		start := frame
		tag, n := binary.Uvarint(frame)
		if n <= 0 || tag == 0 {
			return nil, false
		}
		frame = frame[n:]
		switch tag & 7 {
		case 0:
			_, n = binary.Uvarint(frame)
			if n <= 0 {
				return nil, false
			}
			frame = frame[n:]
		case 1:
			if len(frame) < 8 {
				return nil, false
			}
			frame = frame[8:]
		case 2:
			size, n := binary.Uvarint(frame)
			if n <= 0 || size > uint64(len(frame)-n) || size > 1024*1024 {
				return nil, false
			}
			frame = frame[n+int(size):]
		case 5:
			if len(frame) < 4 {
				return nil, false
			}
			frame = frame[4:]
		default:
			return nil, false
		}
		out[int(tag>>3)] = start[:len(start)-len(frame)]
	}
	return out, true
}

// Repeated scalar float fields are addressable by website-defined index.
// This covers shield faces and future arrays without updating the executable.
func repeatedFloatAt(raw []byte, wantedTag, index int) (float64, bool) {
	seen := 0
	for len(raw) > 0 {
		tag, n := binary.Uvarint(raw)
		if n <= 0 || tag == 0 {
			return 0, false
		}
		raw = raw[n:]
		var field []byte
		switch tag & 7 {
		case 0:
			_, n = binary.Uvarint(raw)
			if n <= 0 {
				return 0, false
			}
			raw = raw[n:]
		case 1:
			if len(raw) < 8 {
				return 0, false
			}
			field = raw[:8]
			raw = raw[8:]
		case 2:
			size, n := binary.Uvarint(raw)
			if n <= 0 || size > uint64(len(raw)-n) {
				return 0, false
			}
			field = raw[n : n+int(size)]
			raw = raw[n+int(size):]
		case 5:
			if len(raw) < 4 {
				return 0, false
			}
			field = raw[:4]
			raw = raw[4:]
		default:
			return 0, false
		}
		if int(tag>>3) == wantedTag {
			// proto3 repeated float is packed by default (wire type 2).
			// Older encoders may instead emit individual fixed32 values.
			if tag&7 == 5 {
				if seen == index {
					v := float64(math.Float32frombits(binary.LittleEndian.Uint32(field)))
					return v, !math.IsNaN(v) && !math.IsInf(v, 0)
				}
				seen++
			} else if tag&7 == 2 && len(field)%4 == 0 {
				for off := 0; off < len(field); off += 4 {
					if seen == index {
						v := float64(math.Float32frombits(binary.LittleEndian.Uint32(field[off : off+4])))
						return v, !math.IsNaN(v) && !math.IsInf(v, 0)
					}
					seen++
				}
			}
		}
	}
	return 0, false
}

// Use the same catalog for both channels, but only decode paths defined by
// this installation's descriptor. A future tag is diagnostic evidence only.
func (messages messageSchema) decodeMetrics(frame []byte, catalog []MetricSpec) map[string]interface{} {
	specs := make([]MetricSpec, 0, len(catalog))
	for _, item := range catalog {
		kind := "TelemetryStreamResponse"
		for _, tag := range item.Path {
			f, ok := messages[kind][tag]
			if !ok {
				kind = ""
				break
			}
			kind = strings.TrimPrefix(strings.TrimPrefix(f.Kind, "optional "), "repeated ")
		}
		if kind == "" || len(item.Path) == 0 {
			continue
		}
		if enum := currentEnums()[kind]; enum != nil {
			f, ok := path(frame, item.Path...)
			if !ok || f.typ != 0 || enum[f.u] == "" {
				continue
			}
		}
		if item.Kind == "gauge" {
			gauge, ok := path(frame, item.Path...)
			if !ok || gauge.typ != 2 {
				continue
			}
			fields, err := fields(gauge.raw)
			if err != nil || fields[1].typ != 5 || fields[2].typ != 5 {
				continue
			}
		}
		// Respect presence for all scalar measurements. Power-state switches
		// explicitly use proto3 defaults in the published v1 contract.
		if item.Kind != "bool" || !strings.HasSuffix(kind, "bool") || len(item.Path) != 4 || item.Path[0] != 3 || item.Path[1] != 2 || item.Path[2] != 9 {
			item.Explicit = true
		}
		specs = append(specs, item)
	}
	return decodeWithCatalog(frame, specs)
}
