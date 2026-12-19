package main

import (
	"math"
	"time"
)

// Visual change notifications are local, transient overlay state. They are never
// persisted or sent to the site and are based only on consecutive fresh values.
const (
	walletAnimationTime = 3 * time.Second
	damageAnimationTime = 2200 * time.Millisecond
	criticalRepeatTime  = 20 * time.Second
)

type overlayEffects struct {
	healthDamage healthDamageEffect
	walletChange walletChangeEffect
	nextWarning  time.Time
}

type healthDamageEffect struct {
	at                 time.Time
	amount             float64
	fromRatio, toRatio float64
}

type walletChangeEffect struct {
	at     time.Time
	amount int64
}

func hpRatio(value interface{}) (Measure, float64, bool) {
	gauge, ok := value.(Measure)
	if !ok || math.IsNaN(gauge.Current) || math.IsInf(gauge.Current, 0) || math.IsNaN(gauge.Max) || math.IsInf(gauge.Max, 0) || gauge.Max <= 0 || gauge.Current < 0 || gauge.Current > gauge.Max {
		return Measure{}, 0, false
	}
	return gauge, gauge.Current / gauge.Max, true
}

func safeBalanceDifference(old, current int64) (int64, bool) {
	// An overflow would fabricate a huge deposit/withdrawal notification.
	if (old < 0 && current > math.MaxInt64+old) || (old > 0 && current < math.MinInt64+old) {
		return 0, false
	}
	return current - old, true
}

// Called with Application.mu held, immediately before a frame's named metrics
// replace the previous frame. Partial Protobuf frames do not reset baselines.
func (a *Application) observeOverlayEffectsLocked(incoming map[string]interface{}, now time.Time) bool {
	beep := false
	if value, ok := incoming["health"]; ok {
		gauge, ratio, valid := hpRatio(value)
		if valid {
			previous, oldRatio, prevValid := hpRatio(a.metrics["health"])
			fresh := !a.metricAt["health"].IsZero() && now.Sub(a.metricAt["health"]) <= gameFrameFreshness && now.Sub(a.metricAt["health"]) >= 0
			if fresh && prevValid && math.Abs(previous.Max-gauge.Max) <= 0.00001*math.Max(1, gauge.Max) && previous.Current-gauge.Current > 5 {
				a.overlayFX.healthDamage = healthDamageEffect{at: now, amount: previous.Current - gauge.Current, fromRatio: oldRatio, toRatio: ratio}
			}
			// A paired soft double chime on entry to critical health, then at most
			// once every 20s while the game continues reporting <10% HP.
			if ratio < 0.10 {
				if a.overlayFX.nextWarning.IsZero() || !now.Before(a.overlayFX.nextWarning) {
					beep = true
					a.overlayFX.nextWarning = now.Add(criticalRepeatTime)
				}
			} else {
				a.overlayFX.nextWarning = time.Time{}
			}
		} else {
			a.overlayFX.nextWarning = time.Time{}
		}
	}
	if value, ok := incoming["uec_balance"].(int64); ok {
		if old, valid := a.metrics["uec_balance"].(int64); valid {
			fresh := !a.metricAt["uec_balance"].IsZero() && now.Sub(a.metricAt["uec_balance"]) <= gameFrameFreshness && now.Sub(a.metricAt["uec_balance"]) >= 0
			if delta, safe := safeBalanceDifference(old, value); fresh && safe && delta != 0 {
				a.overlayFX.walletChange = walletChangeEffect{at: now, amount: delta}
			}
		}
	}
	return beep
}

func (a *Application) overlayEffectsSnapshot() overlayEffects {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.overlayFX
}

func animationProgress(at, now time.Time, duration time.Duration) float64 {
	if at.IsZero() || now.Before(at) || now.Sub(at) >= duration {
		return 1
	}
	return float64(now.Sub(at)) / float64(duration)
}

func (fx overlayEffects) active(now time.Time) bool {
	return animationProgress(fx.healthDamage.at, now, damageAnimationTime) < 1 || animationProgress(fx.walletChange.at, now, walletAnimationTime) < 1
}

func lowHealthFlash(value interface{}, now time.Time) (low bool, bright bool) {
	_, ratio, valid := hpRatio(value)
	if !valid || ratio >= 0.20 {
		return false, false
	}
	return true, (now.UnixMilli()/350)%2 == 0
}

func healthDamageSegment(effect healthDamageEffect, now time.Time) (from, to, visibility float64, active bool) {
	progress := animationProgress(effect.at, now, damageAnimationTime)
	if progress >= 1 {
		return 0, 0, 0, false
	}
	// Hold the lost section briefly, then erase it progressively toward the
	// new HP boundary. Its width represents real HP lost / gauge maximum.
	shrink := math.Max(0, math.Min(1, (progress-0.15)/0.56))
	from = effect.toRatio
	to = effect.fromRatio - (effect.fromRatio-effect.toRatio)*shrink
	return from, to, 1 - progress, true
}

func mutedAnimationColor(base, background [3]byte, visibility float64) [3]byte {
	visibility = math.Max(0, math.Min(1, visibility))
	return [3]byte{
		byte(float64(background[0])*(1-visibility) + float64(base[0])*visibility),
		byte(float64(background[1])*(1-visibility) + float64(base[1])*visibility),
		byte(float64(background[2])*(1-visibility) + float64(base[2])*visibility),
	}
}
