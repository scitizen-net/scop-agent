package main

import (
	"testing"
	"time"
)

func resetFire() {
	fireState.mu.Lock()
	fireState.sum, fireState.lastFrame, fireState.lastFire = 0, time.Time{}, time.Time{}
	fireState.mu.Unlock()
}

func TestCombatFireSumsGunfireWithGaps(t *testing.T) {
	resetFire()
	now := time.Unix(1000, 0)
	frame := func(gun float64) {
		observeGunfire(map[string]interface{}{"gunfire_feedback": gun}, now)
		now = now.Add(100 * time.Millisecond)
	}
	// 6 s of fire, a 20 s pause, then 5 s more: 11 s in total.
	for i := 0; i < 60; i++ {
		frame(0.8)
	}
	for i := 0; i < 200; i++ {
		frame(0)
	}
	if combatFire(now) {
		t.Fatal("combat after only 6 s of fire")
	}
	for i := 0; i < 50; i++ {
		frame(0.5)
	}
	if !combatFire(now) {
		t.Fatal("no combat after 11 s of fire with a gap")
	}
	// 61 s without fire clears it, and the sum starts again.
	if combatFire(now.Add(61 * time.Second)) {
		t.Fatal("combat kept after 60 s without fire")
	}
	now = now.Add(61 * time.Second)
	frame(1)
	if combatFire(now) {
		t.Fatal("sum not reset after a 60 s pause")
	}
}

func TestOrdersKeepNewestAndExpire(t *testing.T) {
	orderState.mu.Lock()
	orderState.after, orderState.current = 0, nil
	orderState.mu.Unlock()
	now := time.Unix(2000, 0)
	if !acceptOrders([]gameOrder{{ID: 4, Kind: "hold", Title: "Hold position", ExpiresIn: 60}, {ID: 5, Kind: "custom", Title: "Message", Text: "Regroup\nat Lorville", ExpiresIn: 30}}, now) {
		t.Fatal("orders not accepted")
	}
	o, ok := currentOrder(now.Add(10 * time.Second))
	if !ok || o.ID != 5 || o.Text != "Regroup at Lorville" {
		t.Fatalf("unexpected order %+v %v", o, ok)
	}
	if _, ok := currentOrder(now.Add(31 * time.Second)); ok {
		t.Fatal("order shown past its expiry")
	}
	if acceptOrders([]gameOrder{{ID: 5, Title: "again"}}, now) {
		t.Fatal("an order already seen was shown again")
	}
}
