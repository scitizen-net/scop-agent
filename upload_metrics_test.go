package main

import (
	"math"
	"strings"
	"testing"
)

func TestFilterUploadMetricsPreservesGoodValues(t *testing.T) {
	catalog := []MetricSpec{
		{Key: "ship_class", Kind: "string"},
		{Key: "shields", Kind: "float"},
		{Key: "health", Kind: "gauge"},
		{Key: "powerplants", Kind: "bool"},
	}
	metrics := map[string]interface{}{
		"ship_class": "ANVL_Carrack", "shields": float64(.85),
		"health": Measure{Current: 76, Max: 100}, "powerplants": true,
	}
	clean, rejected := filterUploadMetrics(metrics, catalog)
	if len(clean) != 4 || len(rejected) != 0 {
		t.Fatalf("unexpected filtering: %v %v", clean, rejected)
	}
}
func TestFilterUploadMetricsSkipsBadValueWithoutLosingFrame(t *testing.T) {
	catalog := []MetricSpec{
		{Key: "ship_class", Kind: "string"},
		{Key: "pressure", Kind: "float"},
		{Key: "health", Kind: "gauge"},
		{Key: "hull", Kind: "float"},
		{Key: "intoxication", Kind: "enum"},
	}
	metrics := map[string]interface{}{
		"ship_class": "ANVL_Carrack", "pressure": float64(3.4e38),
		"health": Measure{Current: 70, Max: -1}, "hull": float64(.75),
		"intoxication": int64(0), "unknown": false,
	}
	clean, rejected := filterUploadMetrics(metrics, catalog)
	if len(clean) != 3 || len(rejected) != 3 {
		t.Fatalf("got %v %v", clean, rejected)
	}
	if clean["ship_class"] != "ANVL_Carrack" || clean["hull"] != float64(.75) {
		t.Fatal("good values lost")
	}
	if _, ok := clean["pressure"]; ok {
		t.Fatal("invalid value included")
	}
}
func TestFilterUploadMetricsRejectsMalformedStringsAndNaN(t *testing.T) {
	catalog := []MetricSpec{{Key: "ship_name", Kind: "string"}, {Key: "shields", Kind: "float"}}
	for _, name := range []string{"a\x00b", "line\nfeed", strings.Repeat("x", 257)} {
		clean, bad := filterUploadMetrics(map[string]interface{}{"ship_name": name}, catalog)
		if len(clean) != 0 || len(bad) != 1 {
			t.Fatalf("accepted invalid string %q", name)
		}
	}
	clean, bad := filterUploadMetrics(map[string]interface{}{"shields": math.NaN()}, catalog)
	if len(clean) != 0 || len(bad) != 1 {
		t.Fatal("accepted nan")
	}
}
