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
	"github.com/rzkhan8691/teloro/backend/internal/pgstore"
	"github.com/rzkhan8691/teloro/backend/internal/telemetry"
)

// OfflineAfter marks a device offline when it has not been heard from.
const OfflineAfter = 3 * time.Minute

type Bridge struct {
	Fleet *fleet.Store
	DB    *pgstore.Store

	mu        sync.Mutex
	connected map[string]bool
}

func New(f *fleet.Store, db *pgstore.Store) *Bridge {
	return &Bridge{Fleet: f, DB: db, connected: map[string]bool{}}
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

func (b *Bridge) ensure(id string) {
	if _, ok := b.Fleet.Device(id); !ok {
		b.Fleet.PutDevice(fleet.Device{ID: id, Name: id})
	}
}

// Registered records what the activation token says about a device.
func (b *Bridge) Registered(id, customer string, expires time.Time) {
	b.ensure(id)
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
	b.ensure(bt.DeviceID)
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
	b.ensure(id)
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
	e := b.Fleet.Emit(fleet.Event{DeviceID: id, Name: name, Data: data, Level: lvl})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	b.DB.AddEvent(ctx, pgstore.Event{At: e.At, DeviceID: id, Customer: e.Customer, Name: name, Data: data, Lvl: lvl})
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
