// Package live feeds the console's fleet view from real device traffic:
// it loads the registry and latest values from PostgreSQL at start, then
// applies every newly stored batch, connect and disconnect as it happens.
package live

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/rzkhan8691/teloro/backend/internal/fleet"
	"github.com/rzkhan8691/teloro/backend/internal/integrations"
	"github.com/rzkhan8691/teloro/backend/internal/pgstore"
	"github.com/rzkhan8691/teloro/backend/internal/rules"
	"github.com/rzkhan8691/teloro/backend/internal/telemetry"
)

// OfflineAfter marks a device offline when it has not been heard from.
const OfflineAfter = 3 * time.Minute

type Bridge struct {
	Fleet *fleet.Store
	DB    *pgstore.Store
	// Sink, if set, stores events durably and fans them out to webhooks
	// (integrations.Service.Emit). Otherwise events go to the events table.
	Sink func(ctx context.Context, e integrations.Event) (integrations.Event, error)

	mu        sync.Mutex
	connected map[string]bool
	removed   map[string]bool // removed from the console; late traffic must not re-add them
}

func New(f *fleet.Store, db *pgstore.Store) *Bridge {
	return &Bridge{Fleet: f, DB: db, connected: map[string]bool{}, removed: map[string]bool{}}
}

// Hydrate loads devices and their latest values.
func (b *Bridge) Hydrate(ctx context.Context) error {
	devs, err := b.DB.Devices(ctx)
	if err != nil {
		return err
	}
	now := time.Now()
	for _, d := range devs {
		fd := fleet.Device{ID: d.ID, Name: d.Name, Customer: d.Customer, Group: d.Group, Site: d.Site,
			Board: d.Board, Firmware: d.Firmware}
		if d.ActivationExpires.Year() > 1970 {
			fd.ActivationExpires = d.ActivationExpires
		}
		if fd.Name == "" {
			fd.Name = d.ID
		}
		if d.LastSeen != nil {
			fd.LastSeen = *d.LastSeen
			fd.Online = now.Sub(*d.LastSeen) < OfflineAfter
		}
		b.Fleet.PutDevice(fd)
	}
	// Recent events, so the live feed and overview survive a restart.
	evs, err := b.DB.RecentEvents(ctx, 1000)
	if err != nil {
		return err
	}
	for i := len(evs) - 1; i >= 0; i-- {
		e := evs[i]
		b.Fleet.Emit(fleet.Event{At: e.At, DeviceID: e.DeviceID, Customer: e.Customer, Name: e.Name, Data: e.Data, Level: e.Lvl})
	}
	lat, err := b.DB.LatestAll(ctx)
	if err != nil {
		return err
	}
	for _, l := range lat {
		b.Fleet.UpdateDevice(l.Device, func(d *fleet.Device) {
			d.Vars[l.Name] = fleet.Value{Num: l.Num, Bool: l.Bool, Text: l.Text, At: l.T}
		})
	}
	return nil
}

// ensure adds an unknown device; it reports false for a removed one.
func (b *Bridge) ensure(id string) bool {
	b.mu.Lock()
	gone := b.removed[id]
	b.mu.Unlock()
	if gone {
		return false
	}
	if _, ok := b.Fleet.Device(id); !ok {
		b.Fleet.PutDevice(fleet.Device{ID: id, Name: id})
	}
	return true
}

// Add puts a device added in the console into the live fleet.
func (b *Bridge) Add(d fleet.Device) {
	b.mu.Lock()
	delete(b.removed, d.ID)
	b.mu.Unlock()
	if old, ok := b.Fleet.Device(d.ID); ok {
		d.Vars, d.Online, d.LastSeen, d.Firmware = old.Vars, old.Online, old.LastSeen, old.Firmware
	}
	b.Fleet.PutDevice(d)
}

// Remove takes a device out of the live fleet.
func (b *Bridge) Remove(id string) {
	b.mu.Lock()
	b.removed[id] = true
	delete(b.connected, id)
	b.mu.Unlock()
	b.Fleet.RemoveDevice(id)
}

// Registered records what the activation token says about a device.
func (b *Bridge) Registered(id, customer string, expires time.Time) {
	if !b.ensure(id) {
		return
	}
	b.Fleet.UpdateDevice(id, func(d *fleet.Device) {
		if customer != "" {
			d.Customer = customer
		}
		d.ActivationExpires = expires
	})
}

// Firmware records a confirmed firmware version.
func (b *Bridge) Firmware(id, version string) {
	b.Fleet.UpdateDevice(id, func(d *fleet.Device) { d.Firmware = version })
}

// Stored applies a batch that was just stored for the first time.
func (b *Bridge) Stored(bt telemetry.Batch) {
	if !b.ensure(bt.DeviceID) {
		return
	}
	now := time.Now()
	for _, s := range bt.Samples {
		if s.Num != nil {
			b.Fleet.RecordNumber(bt.DeviceID, s.Name, "", *s.Num, s.Time)
		} else {
			b.Fleet.RecordValue(bt.DeviceID, s.Name, fleet.Value{Bool: s.Bool, Text: s.Text, At: s.Time})
		}
	}
	b.Fleet.UpdateDevice(bt.DeviceID, func(d *fleet.Device) { d.LastSeen, d.Online = now, true })
}

// Connected and Disconnected track MQTT sessions.
func (b *Bridge) Connected(id string) {
	if !b.ensure(id) {
		return
	}
	b.mu.Lock()
	b.connected[id] = true
	b.mu.Unlock()
	was := false
	b.Fleet.UpdateDevice(id, func(d *fleet.Device) { was = d.Online; d.Online, d.LastSeen = true, time.Now() })
	if !was {
		b.event(id, "device.online", "connected over MQTT", "info")
	}
}

func (b *Bridge) Disconnected(id string) {
	b.mu.Lock()
	delete(b.connected, id)
	b.mu.Unlock()
	b.Fleet.UpdateDevice(id, func(d *fleet.Device) { d.Online = false })
	b.event(id, "device.offline", "MQTT session closed", "warn")
}

func (b *Bridge) event(id, name, data, lvl string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	b.Emit(ctx, integrations.Event{DeviceID: id, Name: name, Data: data, Level: lvl})
}

// Emit publishes an event to the console stream and stores it (and, with a
// Sink, queues it for matching webhooks).
func (b *Bridge) Emit(ctx context.Context, e integrations.Event) {
	fe := b.Fleet.Emit(fleet.Event{At: e.At, DeviceID: e.DeviceID, Customer: e.Customer, Name: e.Name, Data: e.Data, Level: e.Level})
	if e.Customer == "" {
		e.Customer = fe.Customer
	}
	e.At = fe.At
	if b.Sink != nil {
		b.Sink(ctx, e)
		return
	}
	b.DB.AddEvent(ctx, pgstore.Event{At: e.At, DeviceID: e.DeviceID, Customer: e.Customer, Name: e.Name, Data: e.Data, Lvl: e.Level})
}

// Customer returns a device's customer ("" if unknown).
func (b *Bridge) Customer(id string) string {
	d, _ := b.Fleet.Device(id)
	return d.Customer
}

// States lists devices for offline rules.
func (b *Bridge) States() []rules.DeviceState {
	ds := b.Fleet.Devices(fleet.Filter{})
	out := make([]rules.DeviceState, len(ds))
	for i, d := range ds {
		out[i] = rules.DeviceState{ID: d.ID, Customer: d.Customer, LastSeen: d.LastSeen}
	}
	return out
}

// Sweep marks HTTP-only devices offline after OfflineAfter of silence.
func (b *Bridge) Sweep(now time.Time) {
	b.mu.Lock()
	conn := make(map[string]bool, len(b.connected))
	for k := range b.connected {
		conn[k] = true
	}
	b.mu.Unlock()
	for _, d := range b.Fleet.Devices(fleet.Filter{Status: "online"}) {
		if !conn[d.ID] && now.Sub(d.LastSeen) > OfflineAfter {
			b.Fleet.UpdateDevice(d.ID, func(x *fleet.Device) { x.Online = false })
			b.event(d.ID, "device.offline", fmt.Sprintf("silent for %s", OfflineAfter), "warn")
		}
	}
}

// History reads variable history from PostgreSQL (last 24 h, up to 2000 points).
func (b *Bridge) History(ctx context.Context, device, name string) ([]fleet.Point, error) {
	pts, err := b.DB.Series(ctx, device, name, time.Now().Add(-24*time.Hour), 2000)
	if err != nil {
		return nil, err
	}
	out := make([]fleet.Point, len(pts))
	for i, p := range pts {
		out[i] = fleet.Point{T: p.T, V: p.V}
	}
	return out, nil
}
