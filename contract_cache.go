package main

import "encoding/binary"

// The game sends a tracked contract's details in full once per revision and
// afterwards only the revision number (Telemetry API 5.0.0: clients cache the
// details until the revision changes). contractCache keeps the last details
// and puts them back into frames that carry the same revision, so metrics,
// the overlay, uploads, P2P and the site's Telemetry tab keep showing the
// contract for as long as the game keeps tracking it.
//
// Wire path: TelemetryStreamResponse.actor(6) > ActorFrame.state(2) >
// ActorState.tracked_contract(7) > ActorContract{revision(1), details(2)}.
type contractCache struct {
	valid    bool
	revision uint64
	details  []byte
}

const maxContractDetails = 16 * 1024

// apply returns the frame unchanged, or a copy with cached details restored.
// Any frame it cannot read exactly is passed through untouched.
func (c *contractCache) apply(frame []byte) []byte {
	actor, ok := singleMessageField(frame, 6)
	if !ok {
		return frame // no actor section in this frame: nothing to learn
	}
	state, ok := singleMessageField(actor, 2)
	if !ok {
		return frame
	}
	contract, present := singleMessageField(state, 7)
	if !present {
		// Seen state without a tracked contract: the player tracks none.
		c.clear()
		return frame
	}
	revision, details, ok := readContract(contract)
	if !ok {
		c.clear()
		return frame
	}
	if details != nil {
		if len(details) <= maxContractDetails {
			c.valid, c.revision, c.details = true, revision, append([]byte(nil), details...)
		} else {
			c.clear()
		}
		return frame
	}
	if !c.valid || c.revision != revision {
		// A new revision without its details: never show the old contract.
		c.clear()
		return frame
	}
	contract = appendLengthField(append([]byte(nil), contract...), 2, c.details)
	state, ok = replaceMessageField(state, 7, contract)
	if !ok {
		return frame
	}
	actor, ok = replaceMessageField(actor, 2, state)
	if !ok {
		return frame
	}
	out, ok := replaceMessageField(frame, 6, actor)
	if !ok {
		return frame
	}
	return out
}

func (c *contractCache) clear() {
	c.valid, c.revision, c.details = false, 0, nil
}

// readContract reads ActorContract: revision is proto3 (absent means 0).
func readContract(data []byte) (revision uint64, details []byte, ok bool) {
	seenDetails := false
	for len(data) != 0 {
		number, wire, raw, rest, err := nextProtobufField(data)
		if err != nil {
			return 0, nil, false
		}
		switch {
		case number == 1 && wire == 0:
			revision, _ = binary.Uvarint(raw)
		case number == 2 && wire == 2:
			if seenDetails {
				return 0, nil, false
			}
			seenDetails, details = true, raw
			if details == nil {
				details = []byte{}
			}
		case number == 1 || number == 2:
			return 0, nil, false
		}
		data = rest
	}
	return revision, details, true
}

// singleMessageField returns the payload of a length-delimited field that
// occurs exactly once. Several occurrences (protobuf merge) are not rebuilt.
func singleMessageField(data []byte, want int) ([]byte, bool) {
	var found []byte
	count := 0
	for len(data) != 0 {
		number, wire, raw, rest, err := nextProtobufField(data)
		if err != nil {
			return nil, false
		}
		if number == want {
			if wire != 2 {
				return nil, false
			}
			found, count = raw, count+1
		}
		data = rest
	}
	return found, count == 1
}

// replaceMessageField rewrites the single occurrence of a length-delimited
// field, copying every other field byte for byte in its original order.
func replaceMessageField(data []byte, want int, value []byte) ([]byte, bool) {
	out := make([]byte, 0, len(data)+len(value))
	replaced := false
	for len(data) != 0 {
		number, wire, _, rest, err := nextProtobufField(data)
		if err != nil {
			return nil, false
		}
		if number == want {
			if wire != 2 || replaced {
				return nil, false
			}
			out = appendLengthField(out, want, value)
			replaced = true
		} else {
			out = append(out, data[:len(data)-len(rest)]...)
		}
		data = rest
	}
	return out, replaced
}

func appendLengthField(out []byte, number int, value []byte) []byte {
	out = binary.AppendUvarint(out, uint64(number)<<3|2)
	out = binary.AppendUvarint(out, uint64(len(value)))
	return append(out, value...)
}
