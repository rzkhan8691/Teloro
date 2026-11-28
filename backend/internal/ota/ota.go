// Package ota plans and tracks firmware rollout campaigns across a fleet.
//
// A campaign targets a set of devices (e.g. 500), rolls out to a canary wave
// first, then to the rest in waves, and pauses itself automatically if the
// failure rate in any wave crosses a threshold. Devices that are offline keep
// their Pending status and are updated when they reconnect.
package ota

import (
	"errors"
	"fmt"
	"sort"
	"sync"
)

// Status of one device in a campaign.
type Status string

const (
	Pending     Status = "pending"
	Notified    Status = "notified"
	Downloading Status = "downloading"
	Installed   Status = "installed"
	Failed      Status = "failed"
	RolledBack  Status = "rolled_back"
)

func (s Status) terminal() bool { return s == Installed || s == Failed || s == RolledBack }

// State of the campaign as a whole.
type State string

const (
	Running   State = "running"
	Paused    State = "paused"
	Aborted   State = "aborted"
	Completed State = "completed"
)

// Plan configures a rollout.
type Plan struct {
	FirmwareVersion string
	CanaryPercent   int     // e.g. 5; 0 means no canary wave
	WaveSize        int     // devices per later wave; 0 means all remaining at once
	MaxFailureRate  float64 // e.g. 0.1; a wave above this pauses the campaign
}

// Campaign is safe for concurrent use.
type Campaign struct {
	mu     sync.Mutex
	plan   Plan
	waves  [][]string
	wave   int
	state  State
	status map[string]Status
}

// New splits devices into waves. Device order is sorted so plans are reproducible.
func New(p Plan, devices []string) (*Campaign, error) {
	if p.FirmwareVersion == "" {
		return nil, errors.New("ota: firmware version required")
	}
	if len(devices) == 0 {
		return nil, errors.New("ota: no target devices")
	}
	if p.CanaryPercent < 0 || p.CanaryPercent > 100 {
		return nil, fmt.Errorf("ota: canary percent %d out of range", p.CanaryPercent)
	}
	ds := append([]string(nil), devices...)
	sort.Strings(ds)
	c := &Campaign{plan: p, state: Running, status: map[string]Status{}}
	for _, d := range ds {
		if _, dup := c.status[d]; dup {
			return nil, fmt.Errorf("ota: duplicate device %s", d)
		}
		c.status[d] = Pending
	}
	rest := ds
	if p.CanaryPercent > 0 {
		n := (len(ds)*p.CanaryPercent + 99) / 100
		c.waves = append(c.waves, ds[:n])
		rest = ds[n:]
	}
	for len(rest) > 0 {
		n := p.WaveSize
		if n <= 0 || n > len(rest) {
			n = len(rest)
		}
		c.waves = append(c.waves, rest[:n])
		rest = rest[n:]
	}
	return c, nil
}

// Waves returns the number of waves.
func (c *Campaign) Waves() int { return len(c.waves) }

// State returns the campaign state.
func (c *Campaign) State() State {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

// NextWave returns the devices to notify now. It returns nil if the current
// wave has not finished, the campaign is not running, or all waves are done.
func (c *Campaign) NextWave() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state != Running || c.wave >= len(c.waves) {
		return nil
	}
	if c.wave > 0 && !c.waveDone(c.wave-1) {
		return nil
	}
	if c.wave > 0 && c.failureRate(c.wave-1) > c.plan.MaxFailureRate {
		c.state = Paused
		return nil
	}
	w := c.waves[c.wave]
	for _, d := range w {
		c.status[d] = Notified
	}
	c.wave++
	return append([]string(nil), w...)
}

// Report records a device status update from the device.
func (c *Campaign) Report(device string, s Status) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	cur, ok := c.status[device]
	if !ok {
		return fmt.Errorf("ota: device %s not in campaign", device)
	}
	if cur.terminal() {
		return nil // late or duplicate report
	}
	c.status[device] = s
	if c.wave == len(c.waves) && c.waveDone(c.wave-1) && c.state == Running {
		if c.failureRate(c.wave-1) > c.plan.MaxFailureRate {
			c.state = Paused
		} else {
			c.state = Completed
		}
	}
	return nil
}

// Pause, Resume and Abort are operator controls from the console.
func (c *Campaign) Pause()  { c.set(Running, Paused) }
func (c *Campaign) Resume() { c.set(Paused, Running) }
func (c *Campaign) Abort() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state != Completed {
		c.state = Aborted
	}
}

func (c *Campaign) set(from, to State) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state == from {
		c.state = to
	}
}

// DeviceStatus returns one device's status and whether it is in the campaign.
func (c *Campaign) DeviceStatus(device string) (Status, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, ok := c.status[device]
	return s, ok
}

// Progress counts devices per status.
func (c *Campaign) Progress() map[Status]int {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[Status]int{}
	for _, s := range c.status {
		out[s]++
	}
	return out
}

func (c *Campaign) waveDone(i int) bool {
	for _, d := range c.waves[i] {
		if !c.status[d].terminal() {
			return false
		}
	}
	return true
}

func (c *Campaign) failureRate(i int) float64 {
	bad := 0
	for _, d := range c.waves[i] {
		if s := c.status[d]; s == Failed || s == RolledBack {
			bad++
		}
	}
	return float64(bad) / float64(len(c.waves[i]))
}

// Restore rebuilds a campaign after a server restart from the persisted
// plan, targets, per-device statuses and operator state. Waves are
// recomputed exactly as New does; a wave counts as released when any of its
// devices has moved past Pending, and its still-pending devices are notified
// again so they pick the update up on their next check.
func Restore(p Plan, devices []string, status map[string]Status, state State) (*Campaign, error) {
	c, err := New(p, devices)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for d, s := range status {
		if _, ok := c.status[d]; ok {
			c.status[d] = s
		}
	}
	released := 0
	for i, w := range c.waves {
		for _, d := range w {
			if c.status[d] != Pending {
				released = i + 1
				break
			}
		}
	}
	for i := 0; i < released; i++ {
		for _, d := range c.waves[i] {
			if c.status[d] == Pending {
				c.status[d] = Notified
			}
		}
	}
	c.wave = released
	switch state {
	case Paused, Aborted:
		c.state = state
	}
	if c.state == Running && c.wave == len(c.waves) && c.waveDone(c.wave-1) {
		if c.failureRate(c.wave-1) > c.plan.MaxFailureRate {
			c.state = Paused
		} else {
			c.state = Completed
		}
	}
	return c, nil
}

// Plan returns the campaign's plan.
func (c *Campaign) Plan() Plan { return c.plan }
