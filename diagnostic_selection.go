package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Every user-selected dynamic field must have appeared as a recognized,
// explicitly encoded protobuf value on the authenticated game's local stream.
// Selection paths are inert identifiers; never evaluate them as expressions.
var selectedDiagnosticPath = regexp.MustCompile(`^[a-z_][a-z0-9_]*(?:\[[0-9]{1,3}\])?(?:\.[a-z_][a-z0-9_]*(?:\[[0-9]{1,3}\])?)*$`)

type diagnosticValue struct {
	Value interface{}
	At    time.Time
}

func validDiagnosticSelections(selections map[string]bool) bool {
	if len(selections) > 64 {
		return false
	}
	for path, enabled := range selections {
		if !enabled || len(path) > 180 || !selectedDiagnosticPath.MatchString(path) {
			return false
		}
	}
	return true
}

func diagnosticOverlayKey(path string) string {
	sum := sha256.Sum256([]byte(path))
	return "diag_" + hex.EncodeToString(sum[:8])
}

func diagnosticOverlaySpec(path string) MetricSpec {
	segments := strings.Split(path, ".")
	group := "actions"
	switch segments[0] {
	case "actor":
		group = "character"
	case "vehicle":
		group = "ship"
	}
	short := segments[len(segments)-1]
	if len(segments) > 1 {
		short = segments[len(segments)-2] + "." + short
	}
	if len(short) > 24 {
		short = short[len(short)-24:]
	}
	return MetricSpec{Key: diagnosticOverlayKey(path), Short: short, Label: path, Group: group, Kind: "string"}
}

func convertDiagnosticOverlayValue(e DiagnosticEntry) interface{} {
	if e.Enum != "" {
		return e.Enum
	}
	switch e.Kind {
	case "double", "uint64", "float", "bool", "string", "int64":
		return e.Value
	case "int32", "uint32", "enum":
		return fmt.Sprint(e.Value)
	}
	return nil
}
