package main

import (
	"math"
	"strconv"
	"strings"
	"time"
)

func damageText(effect healthDamageEffect) string {
	value := effect.amount
	if value == math.Trunc(value) {
		return "-" + strconv.FormatFloat(value, 'f', 0, 64)
	}
	return "-" + strconv.FormatFloat(value, 'f', 1, 64)
}

func walletText(effect walletChangeEffect) string {
	value := formatGroupedInt(effect.amount)
	if effect.amount > 0 {
		value = "+" + value
	}
	return value // The existing wallet tile already identifies aUEC.
}

func walletAnimation(effect walletChangeEffect, now time.Time, background [3]byte) (string, [3]byte, bool) {
	progress := animationProgress(effect.at, now, walletAnimationTime)
	if progress >= 1 || effect.amount == 0 {
		return "", [3]byte{}, false
	}
	color := [3]byte{89, 224, 147}
	if effect.amount < 0 {
		color = [3]byte{250, 103, 112}
	}
	// Remain readable on impact, then progressively disappear over 3 seconds.
	visibility := math.Min(1, (1-progress)*1.5)
	return walletText(effect), mutedAnimationColor(color, background, visibility), true
}

func healthAnimation(effect healthDamageEffect, now time.Time, background [3]byte) (string, [3]byte, float64, float64, bool) {
	start, end, opacity, active := healthDamageSegment(effect, now)
	if !active || effect.amount <= 0 {
		return "", [3]byte{}, 0, 0, false
	}
	return damageText(effect), mutedAnimationColor([3]byte{252, 112, 121}, background, math.Min(1, opacity*1.6)), start, end, true
}

// A short label stays self-contained; absurd telemetry values must not create
// a multi-line overlay or unbounded layout width.
func compactEffectText(value string) string {
	return strings.TrimSpace(value)
}
