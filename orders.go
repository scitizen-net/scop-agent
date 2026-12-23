package main

import (
	"encoding/json"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Ops Board orders (site 9.0.0+): the website queues short orders for the
// players of an operation; the agent shows the newest one in game as a plate
// over the game for 10 seconds, then folds it into a narrow "Comm" strip
// (source: text, a slow ticker when the text is longer than the strip) until
// the order expires, about a minute after it arrived. Polling is separate from game commands,
// so orders also reach players who never enabled Game Telemetry Actions.
//
// "Opened fire": the agent sees every game frame, the website only a snapshot
// every 2 s, so the agent adds up the time with gunfire feedback above zero
// (gaps allowed). Over 10 s it reports combat_fire; after 60 s without any
// fire the sum starts again from zero.

const (
	orderPollInterval  = 3 * time.Second
	orderPollOldSite   = 60 * time.Second
	orderShowFor       = 60 * time.Second
	orderPlateFor      = 10 * time.Second
	orderTickerSpeed   = 40.0 // pixels per second
	orderTickerPause   = 2 * time.Second
	orderTickerGap     = 80
	orderCommLabel     = "COMM"
	fireCombatAfter    = 10 * time.Second
	fireResetAfter     = 60 * time.Second
	fireLongestFrame   = time.Second
	orderTextMaxRunes  = 160
	orderTitleMaxRunes = 48
)

type gameOrder struct {
	ID        int64  `json:"id"`
	Kind      string `json:"kind"`
	Title     string `json:"title"`
	Text      string `json:"text"`
	From      string `json:"from"`
	Role      string `json:"role"`
	Operation string `json:"operation"`
	ExpiresIn int    `json:"expires_in"`
}

type shownOrder struct {
	order gameOrder
	since time.Time
	until time.Time
}

var orderState struct {
	mu      sync.Mutex
	after   int64
	current *shownOrder
}

// currentOrder is the order plate to draw now, if any.
func currentOrder(now time.Time) (gameOrder, bool) {
	orderState.mu.Lock()
	defer orderState.mu.Unlock()
	if orderState.current == nil || !now.Before(orderState.current.until) {
		orderState.current = nil
		return gameOrder{}, false
	}
	return orderState.current.order, true
}

// currentOrderAge is the order to draw now and how long it has been shown.
func currentOrderAge(now time.Time) (gameOrder, time.Duration, bool) {
	orderState.mu.Lock()
	defer orderState.mu.Unlock()
	if orderState.current == nil || !now.Before(orderState.current.until) {
		orderState.current = nil
		return gameOrder{}, 0, false
	}
	return orderState.current.order, now.Sub(orderState.current.since), true
}

// orderFolded: after 10 s the plate becomes the Comm strip.
func orderFolded(age time.Duration) bool { return age >= orderPlateFor }

// orderSource: who the order is from (author, else the operation).
func orderSource(o gameOrder) string {
	if o.From != "" {
		return o.From
	}
	return o.Operation
}

// orderCommText: the order in one line for the Comm strip. Custom messages
// show their text only; preset orders show their name and any detail.
func orderCommText(o gameOrder) string {
	switch {
	case o.Text == "":
		return o.Title
	case o.Kind == "custom" || o.Title == "":
		return o.Text
	default:
		return o.Title + " · " + o.Text
	}
}

// orderTickerOffset: how far the Comm text has scrolled left, in pixels.
// Text that fits does not move; longer text waits 2 s, then runs slowly and
// starts again after a gap.
func orderTickerOffset(textWidth, boxWidth int, folded time.Duration) int {
	if textWidth <= boxWidth || folded <= orderTickerPause {
		return 0
	}
	cycle := textWidth + orderTickerGap
	return int((folded-orderTickerPause).Seconds()*orderTickerSpeed) % cycle
}

// orderTickerRuns reports whether the strip needs frequent repaints.
func orderTickerRuns(textWidth, boxWidth int) bool { return textWidth > boxWidth }

func cleanOrderText(s string, limit int) string {
	s = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return ' '
		}
		return r
	}, strings.TrimSpace(s))
	if utf8.RuneCountInString(s) > limit {
		s = string([]rune(s)[:limit-1]) + "…"
	}
	return s
}

// acceptOrders keeps the newest order and remembers the last id seen.
func acceptOrders(list []gameOrder, now time.Time) bool {
	orderState.mu.Lock()
	defer orderState.mu.Unlock()
	shown := false
	for _, o := range list {
		if o.ID <= orderState.after {
			continue
		}
		orderState.after = o.ID
		o.Title = cleanOrderText(o.Title, orderTitleMaxRunes)
		o.Text = cleanOrderText(o.Text, orderTextMaxRunes)
		o.From = cleanOrderText(o.From, 40)
		o.Role = cleanOrderText(o.Role, 40)
		o.Operation = cleanOrderText(o.Operation, 60)
		if o.Title == "" && o.Text == "" {
			continue
		}
		show := orderShowFor
		if o.ExpiresIn > 0 && time.Duration(o.ExpiresIn)*time.Second < show {
			show = time.Duration(o.ExpiresIn) * time.Second
		}
		orderState.current = &shownOrder{order: o, since: now, until: now.Add(show)}
		shown = true
	}
	return shown
}

func (a *Application) runOrders() {
	wait := orderPollInterval
	for {
		time.Sleep(wait)
		wait = orderPollInterval
		if !a.dataSharingEnabled() || a.getConfig().Token == "" {
			continue
		}
		a.mu.RLock()
		status := a.gameStatusLocked(time.Now())
		a.mu.RUnlock()
		if status != gameInGame {
			continue
		}
		orderState.mu.Lock()
		after := orderState.after
		orderState.mu.Unlock()
		result, code, err := a.request("POST", "/wp-json/sccnc/v1/copilot/orders", map[string]interface{}{"after": after}, true)
		if code == 401 {
			a.revoke()
			continue
		}
		if code == 404 {
			wait = orderPollOldSite // website without Ops Board
			continue
		}
		if err != nil {
			continue
		}
		var list []gameOrder
		if raw, ok := result["orders"]; ok && json.Unmarshal(raw, &list) == nil && acceptOrders(list, time.Now()) {
			logLine("orders: new order shown in game")
			a.update()
		}
	}
}

var fireState struct {
	mu        sync.Mutex
	sum       time.Duration
	lastFrame time.Time
	lastFire  time.Time
}

// observeGunfire adds the time of this frame to the firing sum when the
// guns report feedback. Called for every decoded game frame.
func observeGunfire(metrics map[string]interface{}, now time.Time) {
	value, ok := metrics["gunfire_feedback"].(float64)
	fireState.mu.Lock()
	defer fireState.mu.Unlock()
	if !fireState.lastFire.IsZero() && now.Sub(fireState.lastFire) > fireResetAfter {
		fireState.sum = 0
		fireState.lastFire = time.Time{}
	}
	if ok && value > 0 {
		step := now.Sub(fireState.lastFrame)
		if fireState.lastFrame.IsZero() || step < 0 || step > fireLongestFrame {
			step = 100 * time.Millisecond
		}
		fireState.sum += step
		fireState.lastFire = now
	}
	fireState.lastFrame = now
}

// combatFire reports more than 10 s of fire without a 60 s pause.
func combatFire(now time.Time) bool {
	fireState.mu.Lock()
	defer fireState.mu.Unlock()
	if fireState.lastFire.IsZero() || now.Sub(fireState.lastFire) > fireResetAfter {
		return false
	}
	return fireState.sum > fireCombatAfter
}

// orderAccent: plate colour by order kind (Ops Board colours).
func orderAccent(kind string) [3]byte {
	switch kind {
	case "attack":
		return [3]byte{229, 61, 56}
	case "retreat":
		return [3]byte{240, 190, 90}
	case "hold":
		return [3]byte{79, 163, 224}
	case hintKindTurnOn:
		return [3]byte{240, 190, 90}
	case hintKindConnected:
		return [3]byte{92, 200, 130}
	default:
		return [3]byte{212, 175, 90}
	}
}

// orderPlateLines: the order plate shows the sender's role and nick on top,
// then the message (at most two lines).
func orderPlateLines(o gameOrder) (role, nick, message string) {
	return strings.ToUpper(o.Role), orderSource(o), orderCommText(o)
}
