package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"
)

// These repeated protobuf messages have a fixed, verified schema. Unlike the
// scalar overlay catalog, their entries cannot be addressed by one field path.
// No generated SDK or string/name heuristics are needed to retain every entry.
type WeaponTelemetry struct {
	Name              string `json:"name"`
	IsPowered         bool   `json:"is_powered"`
	ReadyToFire       bool   `json:"ready_to_fire"`
	ContainedInPreset bool   `json:"contained_in_preset"`
}

type CountermeasureTelemetry struct {
	Type   int64  `json:"type"`
	Amount uint32 `json:"amount"`
}

type GameEventTelemetry struct {
	Type int64 `json:"type"`
	At   int64 `json:"at"` // capture time, Unix milliseconds; not game-provided
}

type FrameCollections struct {
	ShieldFaces        []float64
	HasShieldFaces     bool
	Errors             []string
	Weapons            []WeaponTelemetry
	Countermeasures    []CountermeasureTelemetry
	Events             []GameEventTelemetry
	HasWeapons         bool
	HasCountermeasures bool
	HasEvents          bool
}

// scanRepeated is a single strict wire walker for every known repeated type.
// It traverses all occurrences, accepts unrelated known protobuf wire types,
// never confuses an absent child with a malformed parent, and limits the total
// number of accepted elements through the collection-specific callback.
func scanRepeated(raw []byte, fieldTag int, consume func(kind uint64, value []byte) error) error {
	for len(raw) > 0 {
		tag, n := binary.Uvarint(raw)
		if n <= 0 || tag>>3 == 0 {
			return fmt.Errorf("invalid field tag")
		}
		raw = raw[n:]
		kind := tag & 7
		var value []byte
		switch kind {
		case 0:
			_, n = binary.Uvarint(raw)
			if n <= 0 {
				return fmt.Errorf("invalid varint")
			}
			value = raw[:n]
			raw = raw[n:]
		case 1:
			if len(raw) < 8 {
				return fmt.Errorf("short fixed64")
			}
			value = raw[:8]
			raw = raw[8:]
		case 2:
			length, used := binary.Uvarint(raw)
			if used <= 0 || length > uint64(len(raw)-used) || length > 1024*1024 {
				return fmt.Errorf("invalid field length")
			}
			value = raw[used : used+int(length)]
			raw = raw[used+int(length):]
		case 5:
			if len(raw) < 4 {
				return fmt.Errorf("short fixed32")
			}
			value = raw[:4]
			raw = raw[4:]
		default:
			return fmt.Errorf("invalid wire type")
		}
		if int(tag>>3) == fieldTag {
			if err := consume(kind, value); err != nil {
				return err
			}
		}
	}
	return nil
}

func repeatedMessages(raw []byte, fieldTag, limit int) ([][]byte, bool) {
	out := make([][]byte, 0)
	err := scanRepeated(raw, fieldTag, func(kind uint64, value []byte) error {
		if kind != 2 {
			return fmt.Errorf("repeated message must be length-delimited")
		}
		if len(out) >= limit {
			return fmt.Errorf("more than %d messages", limit)
		}
		out = append(out, value)
		return nil
	})
	if err != nil {
		return nil, false
	}
	return out, true
}

// Proto3 repeated float can use packed (wire 2), unpacked (wire 5), or
// interleaved representations. Keep full order and reject NaN/Inf/overflow.
func repeatedFloats(raw []byte, tag, limit int) ([]float64, error) {
	out := make([]float64, 0)
	err := scanRepeated(raw, tag, func(kind uint64, value []byte) error {
		if kind != 2 && kind != 5 {
			return fmt.Errorf("unexpected float wire type")
		}
		if len(value)%4 != 0 {
			return fmt.Errorf("invalid packed float length")
		}
		if len(out)+len(value)/4 > limit {
			return fmt.Errorf("more than %d shield faces", limit)
		}
		for i := 0; i < len(value); i += 4 {
			v := float64(math.Float32frombits(binary.LittleEndian.Uint32(value[i : i+4])))
			if math.IsNaN(v) || math.IsInf(v, 0) || math.Abs(v) > 1e12 {
				return fmt.Errorf("invalid float")
			}
			out = append(out, v)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func protoBoolField(m map[int]wireField, tag int) (bool, bool) {
	f, ok := m[tag]
	if !ok {
		return false, true
	} // proto3 implicit false inside present message
	return f.u != 0, f.typ == 0 && f.u <= 1
}

func decodeCollections(frame []byte, at int64) FrameCollections {
	out := FrameCollections{}
	if shields, present := path(frame, 3, 2, 10); present && shields.typ == 2 {
		if faces, err := repeatedFloats(shields.raw, 2, 128); err == nil {
			out.HasShieldFaces, out.ShieldFaces = true, faces
		} else {
			out.Errors = append(out.Errors, "shield_faces: "+err.Error())
		}
	}
	if source, present := path(frame, 4); present && source.typ == 2 {
		// A WeaponsFrame with no entries has an authoritative empty list.
		if entries, ok := repeatedMessages(source.raw, 4, 64); ok {
			weapons := make([]WeaponTelemetry, 0, len(entries))
			valid := true
			for _, item := range entries {
				m, err := fields(item)
				if err != nil {
					valid = false
					break
				}
				name := ""
				if f, found := m[1]; found {
					if f.typ != 2 || len(f.raw) > 256 || !utf8.Valid(f.raw) || strings.IndexFunc(string(f.raw), func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
						valid = false
						break
					}
					name = string(f.raw)
				}
				powered, a := protoBoolField(m, 2)
				ready, b := protoBoolField(m, 3)
				preset, c := protoBoolField(m, 4)
				if !a || !b || !c {
					valid = false
					break
				}
				weapons = append(weapons, WeaponTelemetry{name, powered, ready, preset})
			}
			if valid {
				out.HasWeapons, out.Weapons = true, weapons
			} else {
				out.Errors = append(out.Errors, "weapons: invalid entry")
			}
		} else {
			out.Errors = append(out.Errors, "weapons: invalid or over limit")
		}

		if entries, ok := repeatedMessages(source.raw, 5, 8); ok {
			countermeasures := make([]CountermeasureTelemetry, 0, len(entries))
			valid := true
			for _, item := range entries {
				m, err := fields(item)
				if err != nil {
					valid = false
					break
				}
				var kind, amount uint64
				if f, found := m[1]; found {
					if f.typ != 0 || f.u > 255 {
						valid = false
						break
					}
					kind = f.u
				}
				if f, found := m[2]; found {
					if f.typ != 0 || f.u > 4294967295 {
						valid = false
						break
					}
					amount = f.u
				}
				countermeasures = append(countermeasures, CountermeasureTelemetry{int64(kind), uint32(amount)})
			}
			if valid {
				out.HasCountermeasures, out.Countermeasures = true, countermeasures
			} else {
				out.Errors = append(out.Errors, "countermeasures: invalid entry")
			}
		} else {
			out.Errors = append(out.Errors, "countermeasures: invalid or over limit")
		}

	}
	if source, present := path(frame, 5); present && source.typ == 2 {
		if entries, ok := repeatedMessages(source.raw, 1, 256); ok {
			events := make([]GameEventTelemetry, 0, len(entries))
			valid := true
			for _, item := range entries {
				m, err := fields(item)
				if err != nil {
					valid = false
					break
				}
				f, present := m[1]
				if !present || f.typ != 0 {
					valid = false
					break
				}
				if f.u == 0 || diagnosticEnums["GameEvent.GameEventType"][f.u] == "" {
					continue
				}
				events = append(events, GameEventTelemetry{int64(f.u), at})
			}
			if valid {
				out.HasEvents, out.Events = true, events
			} else {
				out.Errors = append(out.Errors, "events: invalid entry")
			}
		} else {
			out.Errors = append(out.Errors, "events: invalid or over limit")
		}

	}
	return out
}

// Called while Application.mu is held. Maintain a short, bounded rolling event
// window so transient per-frame events survive the 2-second website interval.
func (a *Application) recordCollections(frame []byte, now time.Time) {
	values := decodeCollections(frame, now.UnixMilli())
	for _, issue := range values.Errors {
		// The actual wire is never logged, just the affected collection.
		if a.collectionIssue != issue {
			logLine("telemetry collection rejected: " + issue)
			a.collectionIssue = issue
		}
	}
	if len(values.Errors) == 0 {
		a.collectionIssue = ""
	}
	if values.HasShieldFaces && (a.session == nil || a.session.protocol == protocolTelemetry) {
		a.shieldFaces, a.shieldFacesAt = values.ShieldFaces, now
	}
	if values.HasEvents && len(values.Events) > 0 && a.eventQueue != nil && a.config.Settings.TelemetrySync {
		if err := a.eventQueue.enqueue(values.Events, a.gameInstall); err != nil && !errors.Is(err, errEventQueueFull) {
			logLine("telemetry event persistence: " + err.Error())
		}
	}
	if values.HasWeapons {
		a.weapons, a.weaponsAt = values.Weapons, now
	}
	if values.HasCountermeasures {
		a.countermeasures, a.countermeasuresAt = values.Countermeasures, now
	}
	if values.HasEvents && len(values.Events) != 0 {
		a.events = append(a.events, values.Events...)
	}
	a.pruneEvents(now)
}

func (a *Application) pruneEvents(now time.Time) {
	cutoff := now.Add(-8 * time.Second).UnixMilli()
	start := 0
	for start < len(a.events) && a.events[start].At < cutoff {
		start++
	}
	if start != 0 {
		a.events = append([]GameEventTelemetry(nil), a.events[start:]...)
	}
	if len(a.events) > 32 {
		a.events = append([]GameEventTelemetry(nil), a.events[len(a.events)-32:]...)
	}
}

// Called under Application.mu.RLock: never expose stale list data after the
// game stopped sending its owning section. Empty lists are authoritative.
func (a *Application) uploadCollections(now time.Time) map[string]interface{} {
	result := make(map[string]interface{}, 4)
	if !a.shieldFacesAt.IsZero() && now.Sub(a.shieldFacesAt) < 5*time.Second {
		result["shield_faces"] = a.shieldFaces
	}
	if !a.weaponsAt.IsZero() && now.Sub(a.weaponsAt) < 5*time.Second {
		result["weapons"] = a.weapons
	}
	if !a.countermeasuresAt.IsZero() && now.Sub(a.countermeasuresAt) < 5*time.Second {
		result["countermeasures"] = a.countermeasures
	}
	if len(a.events) != 0 {
		recent := make([]GameEventTelemetry, 0, len(a.events))
		cutoff := now.Add(-8 * time.Second).UnixMilli()
		for _, event := range a.events {
			if event.At >= cutoff {
				recent = append(recent, event)
			}
		}
		if len(recent) > 0 {
			result["events"] = recent
		}
	}
	return result
}
