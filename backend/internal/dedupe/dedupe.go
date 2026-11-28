// Package dedupe makes ingestion idempotent. Devices resend a batch until it
// is acknowledged, so the cloud may see the same (device, seq) more than once.
// The Tracker remembers, per device, a contiguous watermark (every seq at or
// below it has been stored) plus any out-of-order seqs above it.
package dedupe

import "sync"

// Store is the persistence contract. The in-memory Tracker implements it for
// tests and single-node dev; production uses a Postgres-backed implementation
// with the same semantics.
type Store interface {
	// MarkIfNew records seq for device and reports whether it was new.
	MarkIfNew(device string, seq uint64) bool
	// Seen reports whether seq was already stored for device.
	Seen(device string, seq uint64) bool
	// Watermark returns the highest seq such that all seqs 1..n are stored.
	Watermark(device string) uint64
}

type deviceState struct {
	watermark uint64
	above     map[uint64]struct{}
}

// Tracker is a concurrency-safe in-memory Store.
type Tracker struct {
	mu      sync.Mutex
	devices map[string]*deviceState
}

func NewTracker() *Tracker { return &Tracker{devices: map[string]*deviceState{}} }

func (t *Tracker) MarkIfNew(device string, seq uint64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	st, ok := t.devices[device]
	if !ok {
		st = &deviceState{above: map[uint64]struct{}{}}
		t.devices[device] = st
	}
	if seq <= st.watermark {
		return false
	}
	if _, dup := st.above[seq]; dup {
		return false
	}
	st.above[seq] = struct{}{}
	for {
		next := st.watermark + 1
		if _, ok := st.above[next]; !ok {
			break
		}
		delete(st.above, next)
		st.watermark = next
	}
	return true
}

func (t *Tracker) Seen(device string, seq uint64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	st, ok := t.devices[device]
	if !ok {
		return false
	}
	if seq <= st.watermark {
		return true
	}
	_, ok = st.above[seq]
	return ok
}

func (t *Tracker) Watermark(device string) uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	if st, ok := t.devices[device]; ok {
		return st.watermark
	}
	return 0
}
