// Package sim generates a realistic demo fleet for the console: devices at
// customer sites reporting temperature, flow, pressure and status, going
// offline and back, raising alarms, and taking OTA updates. It drives the
// same fleet.Store the real ingestion path writes to, so the console behaves
// exactly as it will with real hardware.
package sim

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"strings"
	"time"

	"github.com/rzkhan8691/teloro/backend/internal/fleet"
	"github.com/rzkhan8691/teloro/backend/internal/influx"
	"github.com/rzkhan8691/teloro/backend/internal/ota"
	"github.com/rzkhan8691/teloro/backend/internal/telemetry"
	"github.com/rzkhan8691/teloro/backend/internal/webhook"
)

type groupDef struct {
	name, prefix, fw string
	vars             []varDef
}

type varDef struct {
	name, unit  string
	base, swing float64
	alarmAbove  float64
}

var groups = []groupDef{
	{"Pump controllers", "PMP", "2.3.1", []varDef{
		{"flow", "L/min", 42, 9, 58}, {"pressure", "bar", 3.1, 0.5, 4.2}, {"motor_temp", "°C", 55, 8, 75},
	}},
	{"Flow meters", "FLM", "1.8.0", []varDef{
		{"flow", "m³/h", 12, 3, 19}, {"total_volume", "m³", 0, 0, 0},
	}},
	{"Cold rooms", "CLD", "3.0.2", []varDef{
		{"temperature", "°C", 3.5, 1.2, 6}, {"humidity", "%", 78, 6, 92},
	}},
}

type customerDef struct {
	name  string
	sites []string
	lat   float64
	lon   float64
}

var customers = []customerDef{
	{"Nordvik Water", []string{"Bergen North", "Bergen Harbour", "Askøy"}, 60.39, 5.32},
	{"Alder Foods", []string{"Leeds DC", "Wakefield Plant"}, 53.80, -1.55},
	{"Meridian Utilities", []string{"Pune East", "Pune Hinjewadi", "Mumbai Port"}, 18.52, 73.86},
}

// Sim owns the demo fleet.
type Sim struct {
	Store   *fleet.Store
	rng     *rand.Rand
	phase   map[string]float64
	otaStep map[string]map[string]int // campaign -> device -> ticks in progress
	sender  *webhook.Sender
}

// New seeds the store with n devices.
func New(store *fleet.Store, n int, seed int64) *Sim {
	s := &Sim{
		Store: store, rng: rand.New(rand.NewSource(seed)),
		phase: map[string]float64{}, otaStep: map[string]map[string]int{},
		sender: &webhook.Sender{MaxAttempts: 3, BaseDelay: 500 * time.Millisecond},
	}
	now := time.Now()
	for _, g := range groups {
		store.AddFirmware(fleet.Firmware{Version: g.fw, Group: g.name, Notes: "Current production release",
			SizeBytes: 640_000 + s.rng.Intn(200_000), SHA256: s.hash(), UploadedAt: now.AddDate(0, -2, 0), UploadedBy: "release-bot"})
	}
	for i := 0; i < n; i++ {
		g := groups[i%len(groups)]
		c := customers[(i/len(groups))%len(customers)]
		site := c.sites[s.rng.Intn(len(c.sites))]
		id := fmt.Sprintf("%s-%04d", g.prefix, 1001+i)
		board := "RTL8721DM reference"
		if i%4 == 0 {
			board = "ESP32-S3"
		}
		start := now.AddDate(0, -s.rng.Intn(58), -s.rng.Intn(28))
		store.PutDevice(fleet.Device{
			ID: id, Name: fmt.Sprintf("%s %s %d", site, strings.TrimSuffix(g.name, "s"), i/len(groups)+1),
			Customer: c.name, Group: g.name, Site: site, Board: board, Firmware: g.fw,
			Tags: []string{strings.ToLower(strings.Fields(site)[0])}, Online: s.rng.Float64() > 0.08,
			LastSeen: now, SignalDBm: -45 - s.rng.Intn(40), UptimeSec: int64(s.rng.Intn(3_000_000)),
			ActivationExpires: start.AddDate(5, 0, 0),
			Lat:               c.lat + (s.rng.Float64()-0.5)*0.4, Lon: c.lon + (s.rng.Float64()-0.5)*0.6,
			Functions: []string{"reboot", "set_interval", "identify"},
		})
		s.phase[id] = s.rng.Float64() * 2 * math.Pi
		// Backfill one hour of history so charts are not empty.
		for k := 60; k > 0; k-- {
			s.sample(id, g, now.Add(-time.Duration(k)*time.Minute), false)
		}
	}
	store.Emit(fleet.Event{Name: "platform.started", Data: fmt.Sprintf("demo fleet with %d devices", n)})
	return s
}

func (s *Sim) hash() string {
	b := make([]byte, 32)
	s.rng.Read(b)
	return fmt.Sprintf("%x", b)
}

func groupOf(name string) groupDef {
	for _, g := range groups {
		if g.name == name {
			return g
		}
	}
	return groups[0]
}

func (s *Sim) sample(id string, g groupDef, at time.Time, live bool) telemetry.Batch {
	b := telemetry.Batch{DeviceID: id}
	ph := s.phase[id]
	t := float64(at.Unix()) / 600
	for _, v := range g.vars {
		var val float64
		if v.name == "total_volume" {
			prev := s.Store.Series(id, v.name)
			if len(prev) > 0 {
				val = prev[len(prev)-1].V
			}
			val += 0.2 + s.rng.Float64()*0.1
		} else {
			val = v.base + v.swing*math.Sin(t+ph)*0.6 + (s.rng.Float64()-0.5)*v.swing*0.5
			if live && s.rng.Float64() < 0.004 {
				val = v.alarmAbove + v.swing*0.3 // occasional excursion
			}
		}
		val = math.Round(val*100) / 100
		s.Store.RecordNumber(id, v.name, v.unit, val, at)
		vv := val
		b.Samples = append(b.Samples, telemetry.Sample{Name: v.name, Num: &vv, Time: at})
		if live && v.alarmAbove > 0 && val > v.alarmAbove {
			s.emit(fleet.Event{DeviceID: id, Name: "alarm." + v.name + ".high", Level: "warn",
				Data: fmt.Sprintf("%s = %.2f %s (limit %.1f)", v.name, val, v.unit, v.alarmAbove)})
		}
	}
	return b
}

// emit records an event and delivers it to matching webhooks.
func (s *Sim) emit(e fleet.Event) {
	e = s.Store.Emit(e)
	for _, in := range s.Store.Integrations() {
		if in.Kind != "webhook" || !in.Enabled || (in.Customer != "" && in.Customer != e.Customer) || !matches(in.Events, e.Name) {
			continue
		}
		go s.deliver(in, e)
	}
}

func matches(filter, name string) bool {
	if filter == "*" || filter == "" {
		return true
	}
	for _, f := range strings.Split(filter, ",") {
		f = strings.TrimSpace(f)
		if f == name || strings.HasSuffix(f, "*") && strings.HasPrefix(name, strings.TrimSuffix(f, "*")) {
			return true
		}
	}
	return false
}

func (s *Sim) deliver(in fleet.Integration, e fleet.Event) {
	body, _ := json.Marshal(e)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	n, err := s.sender.Deliver(ctx, webhook.Endpoint{URL: in.URL, Secret: []byte(in.ID)}, fmt.Sprint(e.ID), body)
	d := fleet.Delivery{At: time.Now(), OK: err == nil, Attempts: n, Event: e.Name, Status: "delivered"}
	if err != nil {
		d.Status = err.Error()
	}
	s.Store.RecordDelivery(in.ID, d)
}

// Run ticks the fleet until ctx is done.
func (s *Sim) Run(ctx context.Context, every time.Duration) {
	tk := time.NewTicker(every)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tk.C:
			s.Tick(now)
		}
	}
}

// Tick advances the simulation by one step.
func (s *Sim) Tick(now time.Time) {
	influxByCustomer := map[string][]fleet.Integration{}
	for _, in := range s.Store.Integrations() {
		if in.Kind == "influxdb" && in.Enabled {
			influxByCustomer[in.Customer] = append(influxByCustomer[in.Customer], in)
		}
	}
	for _, d := range s.Store.Devices(fleet.Filter{}) {
		// Connectivity changes.
		if d.Online && s.rng.Float64() < 0.003 {
			s.Store.UpdateDevice(d.ID, func(x *fleet.Device) { x.Online = false })
			s.emit(fleet.Event{DeviceID: d.ID, Name: "device.offline", Level: "warn", Data: "connection lost; buffering locally"})
			continue
		}
		if !d.Online {
			if s.rng.Float64() < 0.03 {
				pending := d.OutboxPending
				s.Store.UpdateDevice(d.ID, func(x *fleet.Device) { x.Online = true; x.OutboxPending = 0; x.LastSeen = now })
				s.emit(fleet.Event{DeviceID: d.ID, Name: "device.online", Data: fmt.Sprintf("reconnected; replayed %d buffered batches", pending)})
			} else {
				s.Store.UpdateDevice(d.ID, func(x *fleet.Device) { x.OutboxPending++ })
			}
			continue
		}
		b := s.sample(d.ID, groupOf(d.Group), now, true)
		s.Store.UpdateDevice(d.ID, func(x *fleet.Device) {
			x.UptimeSec += 5
			x.SignalDBm = clamp(x.SignalDBm+s.rng.Intn(5)-2, -95, -40)
		})
		for _, in := range influxByCustomer[d.Customer] {
			go s.forwardInflux(in, b)
		}
		if s.rng.Float64() < 0.002 {
			s.emit(fleet.Event{DeviceID: d.ID, Name: "status", Data: "heartbeat ok"})
		}
	}
	s.tickCampaigns()
}

func (s *Sim) forwardInflux(in fleet.Integration, b telemetry.Batch) {
	w := &influx.Writer{Cfg: influx.Config{URL: in.URL, Org: in.Org, Bucket: in.Bucket, Token: in.Token}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := w.Write(ctx, b)
	d := fleet.Delivery{At: time.Now(), OK: err == nil, Attempts: 1, Event: "telemetry " + b.DeviceID, Status: "written"}
	if err != nil {
		d.Status = err.Error()
	}
	s.Store.RecordDelivery(in.ID, d)
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (s *Sim) tickCampaigns() {
	for _, info := range s.Store.Campaigns() {
		c, _, ok := s.Store.OTACampaign(info.ID)
		if !ok || c.State() != ota.Running {
			continue
		}
		steps := s.otaStep[info.ID]
		if steps == nil {
			steps = map[string]int{}
			s.otaStep[info.ID] = steps
		}
		for _, dev := range c.NextWave() {
			steps[dev] = 0
			s.emit(fleet.Event{DeviceID: dev, Name: "ota.notified", Data: "firmware " + info.Firmware + " available"})
		}
		for dev, n := range steps {
			d, ok := s.Store.Device(dev)
			if !ok || !d.Online {
				continue // offline devices update when they reconnect
			}
			steps[dev] = n + 1
			switch {
			case n == 0:
				c.Report(dev, ota.Downloading)
			case n >= 2+s.rng.Intn(4):
				if s.rng.Float64() < 0.03 {
					c.Report(dev, ota.RolledBack)
					s.emit(fleet.Event{DeviceID: dev, Name: "ota.rolled_back", Level: "error", Data: "new image failed health check; restored " + d.Firmware})
				} else {
					c.Report(dev, ota.Installed)
					s.Store.UpdateDevice(dev, func(x *fleet.Device) { x.Firmware = info.Firmware; x.UptimeSec = 0 })
					s.emit(fleet.Event{DeviceID: dev, Name: "ota.installed", Data: "running " + info.Firmware})
				}
				delete(steps, dev)
			}
		}
		if st := c.State(); st != ota.Running {
			s.emit(fleet.Event{Name: "ota.campaign." + string(st), Data: info.ID + " " + info.Firmware + " → " + info.Group})
		}
	}
}
