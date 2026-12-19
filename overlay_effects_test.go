package main

import (
	"encoding/binary"
	"math"
	"testing"
	"time"
)

func TestHPDamageAndWalletChangesRequireTwoFreshSamples(t *testing.T) {
	a := &Application{metrics: map[string]interface{}{}, metricAt: map[string]time.Time{}}
	now := time.Unix(100, 0)
	first := map[string]interface{}{"health": Measure{Current: 100, Max: 100}, "uec_balance": int64(1000)}
	if a.observeOverlayEffectsLocked(first, now) {
		t.Fatal("normal baseline beeped")
	}
	if a.overlayFX.active(now) {
		t.Fatal("initial snapshot created a delta")
	}
	a.metrics, a.metricAt = first, map[string]time.Time{"health": now, "uec_balance": now}
	second := map[string]interface{}{"health": Measure{Current: 94, Max: 100}, "uec_balance": int64(1250)}
	if a.observeOverlayEffectsLocked(second, now.Add(time.Second)) {
		t.Fatal("noncritical damage beeped")
	}
	if a.overlayFX.healthDamage.amount != 6 || a.overlayFX.healthDamage.fromRatio != 1 || a.overlayFX.healthDamage.toRatio != .94 {
		t.Fatalf("damage segment: %+v", a.overlayFX.healthDamage)
	}
	if a.overlayFX.walletChange.amount != 250 || walletText(a.overlayFX.walletChange) != "+250" {
		t.Fatalf("deposit: %+v", a.overlayFX.walletChange)
	}
	if start, end, _, ok := healthDamageSegment(a.overlayFX.healthDamage, now.Add(time.Second)); !ok || math.Abs(start-.94) > .00001 || math.Abs(end-1) > .00001 {
		t.Fatalf("segment = %v..%v active=%t", start, end, ok)
	}
	if _, _, _, ok := healthDamageSegment(a.overlayFX.healthDamage, now.Add(4*time.Second)); ok {
		t.Fatal("damage effect never ended")
	}
	if a.overlayFX.active(now.Add(5 * time.Second)) {
		t.Fatal("transient effect persisted")
	}
	// Fading is exactly three seconds from the most recent balance change.
	if _, _, ok := walletAnimation(a.overlayFX.walletChange, now.Add(2*time.Second), [3]byte{}); !ok {
		t.Fatal("wallet label vanished early")
	}
	if _, _, ok := walletAnimation(a.overlayFX.walletChange, now.Add(4*time.Second), [3]byte{}); ok {
		t.Fatal("wallet label did not disappear")
	}
	a.metrics, a.metricAt = second, map[string]time.Time{"health": now.Add(time.Second), "uec_balance": now.Add(time.Second)}
	third := map[string]interface{}{"health": Measure{Current: 89, Max: 100}, "uec_balance": int64(25)}
	a.observeOverlayEffectsLocked(third, now.Add(2*time.Second))
	if a.overlayFX.healthDamage.amount != 6 {
		t.Fatal("exactly five points unexpectedly generated new damage")
	}
	if a.overlayFX.walletChange.amount != -1225 || walletText(a.overlayFX.walletChange) != "-1 225" {
		t.Fatalf("withdrawal: %+v", a.overlayFX.walletChange)
	}
	// A stale prior observation or changing gauge capacity cannot imply damage.
	a.metricAt["health"] = now.Add(-10 * time.Second)
	a.observeOverlayEffectsLocked(map[string]interface{}{"health": Measure{Current: 7, Max: 150}}, now.Add(3*time.Second))
	if a.overlayFX.healthDamage.amount != 6 {
		t.Fatal("stale/mismatched HP caused false damage")
	}
}

func TestCriticalWarningAndFlashingBoundary(t *testing.T) {
	a := &Application{metrics: map[string]interface{}{}, metricAt: map[string]time.Time{}}
	now := time.Unix(120, 0)
	for _, hp := range []float64{20, 19.9, 10, 9.9} {
		low, _ := lowHealthFlash(Measure{Current: hp, Max: 100}, now)
		if low != (hp < 20) {
			t.Fatalf("blinking threshold failed for %v", hp)
		}
	}
	if a.observeOverlayEffectsLocked(map[string]interface{}{"health": Measure{Current: 10, Max: 100}}, now) {
		t.Fatal("10%% beeped")
	}
	if !a.observeOverlayEffectsLocked(map[string]interface{}{"health": Measure{Current: 9, Max: 100}}, now.Add(time.Second)) {
		t.Fatal("critical HP did not beep")
	}
	if a.observeOverlayEffectsLocked(map[string]interface{}{"health": Measure{Current: 8, Max: 100}}, now.Add(2*time.Second)) {
		t.Fatal("warning spam")
	}
	if !a.observeOverlayEffectsLocked(map[string]interface{}{"health": Measure{Current: 8, Max: 100}}, now.Add(22*time.Second)) {
		t.Fatal("critical repeated warning absent")
	}
	if a.observeOverlayEffectsLocked(map[string]interface{}{"health": Measure{Current: 15, Max: 100}}, now.Add(23*time.Second)) {
		t.Fatal("recovery beeped")
	}
	if !a.observeOverlayEffectsLocked(map[string]interface{}{"health": Measure{Current: 8, Max: 100}}, now.Add(24*time.Second)) {
		t.Fatal("new critical episode did not warn")
	}
}

func TestInvalidMissingAndOverflowTelemetryDoNotCreateChanges(t *testing.T) {
	a := &Application{metrics: map[string]interface{}{"health": Measure{Current: 100, Max: 100}, "uec_balance": int64(math.MaxInt64)}, metricAt: map[string]time.Time{}}
	now := time.Unix(100, 0)
	a.metricAt["health"], a.metricAt["uec_balance"] = now, now
	a.observeOverlayEffectsLocked(map[string]interface{}{"health": Measure{Current: 2, Max: 0}, "uec_balance": int64(math.MinInt64)}, now.Add(time.Second))
	if a.overlayFX.healthDamage.amount != 0 || a.overlayFX.walletChange.amount != 0 {
		t.Fatal("invalid gauge or overflow created an effect")
	}
	a.observeOverlayEffectsLocked(map[string]interface{}{}, now.Add(time.Second))
	if a.overlayFX.active(now.Add(time.Second)) {
		t.Fatal("empty partial frame created an effect")
	}
	if _, _, ok := hpRatio(Measure{Current: 120, Max: 100}); ok {
		t.Fatal("invalid gauge accepted")
	}
}

func TestGeneratedChimeIsShortValidPCM(t *testing.T) {
	wav := criticalHealthChime()
	if len(wav) != 44+17640 || string(wav[:4]) != "RIFF" || string(wav[8:12]) != "WAVE" || binary.LittleEndian.Uint32(wav[40:]) != 17640 {
		t.Fatalf("invalid chime WAV %d bytes", len(wav))
	}
	var peak int
	for i := 44; i+1 < len(wav); i += 2 {
		v := int(int16(binary.LittleEndian.Uint16(wav[i:])))
		if v < 0 {
			v = -v
		}
		if v > peak {
			peak = v
		}
	}
	if peak < 1000 || peak > 10000 {
		t.Fatalf("bad notification loudness peak %d", peak)
	}
}
