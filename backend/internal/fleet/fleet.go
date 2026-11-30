// Package fleet is the console's view of the fleet: devices, their latest
// variable values and history, events, firmware, OTA campaigns,
// integrations and an audit log. This in-memory implementation backs the
// dev/demo console; production swaps in Postgres/TimescaleDB behind the
// same methods.
package fleet

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/rzkhan8691/teloro/backend/internal/ota"
)

// Value is a variable's latest value.
type Value struct {
	Num  *float64  `json:"num,omitempty"`
	Bool *bool     `json:"bool,omitempty"`
	Text *string   `json:"text,omitempty"`
	Unit string    `json:"unit,omitempty"`
	At   time.Time `json:"at"`
}

// Device is one board in the field.
type Device struct {
	ID                string           `json:"id"`
	Name              string           `json:"name"`
	Customer          string           `json:"customer"`
	Group             string           `json:"group"`
	Site              string           `json:"site"`
	Tags              []string         `json:"tags"`
	Board             string           `json:"board"`
	Firmware          string           `json:"firmware"`
	Online            bool             `json:"online"`
	LastSeen          time.Time        `json:"lastSeen"`
	SignalDBm         int              `json:"signalDbm"`
	UptimeSec         int64            `json:"uptimeSec"`
	OutboxPending     int              `json:"outboxPending"`
	ActivationExpires time.Time        `json:"activationExpires"`
	Lat               float64          `json:"lat"`
	Lon               float64          `json:"lon"`
	Vars              map[string]Value `json:"vars"`
	Functions         []string         `json:"functions"`
}

// Event is a device or platform event shown in the live stream.
type Event struct {
	ID       uint64    `json:"id"`
	At       time.Time `json:"at"`
	DeviceID string    `json:"deviceId,omitempty"`
	Customer string    `json:"customer,omitempty"`
	Name     string    `json:"name"`
	Data     string    `json:"data"`
	Level    string    `json:"level"` // info, warn, error
}

// Point is one sample in a variable's history.
type Point struct {
	T time.Time `json:"t"`
	V float64   `json:"v"`
}

// Firmware is an uploaded, signed release.
type Firmware struct {
	Version    string    `json:"version"`
	Group      string    `json:"group"`
	Notes      string    `json:"notes"`
	SizeBytes  int       `json:"sizeBytes"`
	SHA256     string    `json:"sha256"`
	UploadedAt time.Time `json:"uploadedAt"`
	UploadedBy string    `json:"uploadedBy"`
}

// CampaignInfo is a campaign plus its live progress.
type CampaignInfo struct {
	ID        string             `json:"id"`
	Firmware  string             `json:"firmware"`
	Group     string             `json:"group"`
	Plan      ota.Plan           `json:"plan"`
	State     ota.State          `json:"state"`
	Progress  map[ota.Status]int `json:"progress"`
	Total     int                `json:"total"`
	Waves     int                `json:"waves"`
	CreatedAt time.Time          `json:"createdAt"`
	CreatedBy string             `json:"createdBy"`
}

// Delivery is one webhook/InfluxDB delivery attempt record.
type Delivery struct {
	At       time.Time `json:"at"`
	OK       bool      `json:"ok"`
	Status   string    `json:"status"`
	Attempts int       `json:"attempts"`
	Event    string    `json:"event"`
}

// Integration is a webhook or InfluxDB destination.
type Integration struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"` // webhook | influxdb
	Name       string     `json:"name"`
	Customer   string     `json:"customer"`
	URL        string     `json:"url"`
	Events     string     `json:"events"` // event name filter, "*" for all
	Bucket     string     `json:"bucket,omitempty"`
	Org        string     `json:"org,omitempty"`
	Token      string     `json:"-"` // never returned by the API
	Enabled    bool       `json:"enabled"`
	CreatedAt  time.Time  `json:"createdAt"`
	Deliveries []Delivery `json:"deliveries"`
}

// AuditEntry records who did what.
type AuditEntry struct {
	At     time.Time `json:"at"`
	Actor  string    `json:"actor"`
	Action string    `json:"action"`
	Target string    `json:"target"`
}

const (
	maxEvents   = 5000
	maxPoints   = 720
	maxDeliver  = 50
	maxAuditLog = 2000
)

// Store is safe for concurrent use.
type Store struct {
	mu           sync.RWMutex
	devices      map[string]*Device
	series       map[string]map[string][]Point
	events       []Event
	nextEvent    uint64
	firmware     []Firmware
	campaigns    map[string]*campaign
	campaignSeq  int
	integrations map[string]*Integration
	integSeq     int
	audit        []AuditEntry
	subs         map[chan Event]struct{}
}

type campaign struct {
	info CampaignInfo
	c    *ota.Campaign
}

func NewStore() *Store {
	return &Store{
		devices:      map[string]*Device{},
		series:       map[string]map[string][]Point{},
		campaigns:    map[string]*campaign{},
		integrations: map[string]*Integration{},
		subs:         map[chan Event]struct{}{},
	}
}

// ---- devices ----

func (s *Store) PutDevice(d Device) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d.Vars == nil {
		d.Vars = map[string]Value{}
	}
	cp := d
	s.devices[d.ID] = &cp
}

// RemoveDevice drops a device from the live fleet (its history stays in
// the database).
func (s *Store) RemoveDevice(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.devices[id]
	delete(s.devices, id)
	delete(s.series, id)
	return ok
}

func (s *Store) Device(id string) (Device, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d, ok := s.devices[id]
	if !ok {
		return Device{}, false
	}
	return copyDevice(d), true
}

func copyDevice(d *Device) Device {
	out := *d
	out.Vars = make(map[string]Value, len(d.Vars))
	for k, v := range d.Vars {
		out.Vars[k] = v
	}
	out.Tags = append([]string(nil), d.Tags...)
	out.Functions = append([]string(nil), d.Functions...)
	return out
}

// Filter selects devices for the device list.
type Filter struct {
	Query    string
	Group    string
	Customer string
	Status   string // online | offline | ""
}

func (s *Store) Devices(f Filter) []Device {
	s.mu.RLock()
	defer s.mu.RUnlock()
	q := strings.ToLower(f.Query)
	var out []Device
	for _, d := range s.devices {
		if f.Group != "" && d.Group != f.Group {
			continue
		}
		if f.Customer != "" && d.Customer != f.Customer {
			continue
		}
		if f.Status == "online" && !d.Online || f.Status == "offline" && d.Online {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(d.ID+" "+d.Name+" "+d.Site+" "+strings.Join(d.Tags, " ")), q) {
			continue
		}
		out = append(out, copyDevice(d))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// UpdateDevice applies fn to a device under the lock.
func (s *Store) UpdateDevice(id string, fn func(d *Device)) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.devices[id]
	if ok {
		fn(d)
	}
	return ok
}

// RecordNumber stores a numeric reading: latest value plus history.
func (s *Store) RecordNumber(id, name, unit string, v float64, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.devices[id]
	if !ok {
		return
	}
	vv := v
	d.Vars[name] = Value{Num: &vv, Unit: unit, At: at}
	d.LastSeen = at
	m := s.series[id]
	if m == nil {
		m = map[string][]Point{}
		s.series[id] = m
	}
	pts := append(m[name], Point{T: at, V: v})
	if len(pts) > maxPoints {
		pts = pts[len(pts)-maxPoints:]
	}
	m[name] = pts
}

// RecordValue stores a non-numeric latest value.
func (s *Store) RecordValue(id, name string, v Value) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d, ok := s.devices[id]; ok {
		d.Vars[name] = v
		d.LastSeen = v.At
	}
}

func (s *Store) Series(id, name string) []Point {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]Point(nil), s.series[id][name]...)
}

// ---- events ----

func (s *Store) Emit(e Event) Event {
	s.mu.Lock()
	s.nextEvent++
	e.ID = s.nextEvent
	if e.At.IsZero() {
		e.At = time.Now()
	}
	if e.Level == "" {
		e.Level = "info"
	}
	if e.Customer == "" && e.DeviceID != "" {
		if d, ok := s.devices[e.DeviceID]; ok {
			e.Customer = d.Customer
		}
	}
	s.events = append(s.events, e)
	if len(s.events) > maxEvents {
		s.events = s.events[len(s.events)-maxEvents:]
	}
	subs := make([]chan Event, 0, len(s.subs))
	for ch := range s.subs {
		subs = append(subs, ch)
	}
	s.mu.Unlock()
	for _, ch := range subs {
		select {
		case ch <- e:
		default: // slow subscriber: drop rather than block the fleet
		}
	}
	return e
}

// Events returns the newest events first, optionally for one device.
func (s *Store) Events(deviceID string, limit int) []Event { return s.EventsFor(deviceID, "", limit) }

// EventsFor also limits events to one customer ("" = all).
func (s *Store) EventsFor(deviceID, customer string, limit int) []Event {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Event
	for i := len(s.events) - 1; i >= 0 && len(out) < limit; i-- {
		if customer != "" && s.events[i].Customer != customer {
			continue
		}
		if deviceID == "" || s.events[i].DeviceID == deviceID {
			out = append(out, s.events[i])
		}
	}
	return out
}

// Subscribe returns a channel of new events and a cancel func.
func (s *Store) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 256)
	s.mu.Lock()
	s.subs[ch] = struct{}{}
	s.mu.Unlock()
	return ch, func() {
		s.mu.Lock()
		delete(s.subs, ch)
		s.mu.Unlock()
	}
}

// ---- firmware and campaigns ----

func (s *Store) AddFirmware(f Firmware) error {
	if f.Version == "" || f.Group == "" {
		return errors.New("version and group are required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range s.firmware {
		if x.Version == f.Version && x.Group == f.Group {
			return fmt.Errorf("firmware %s already exists for %s", f.Version, f.Group)
		}
	}
	if f.UploadedAt.IsZero() {
		f.UploadedAt = time.Now()
	}
	s.firmware = append(s.firmware, f)
	return nil
}

func (s *Store) Firmware() []Firmware {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := append([]Firmware(nil), s.firmware...)
	sort.Slice(out, func(i, j int) bool { return out[i].UploadedAt.After(out[j].UploadedAt) })
	return out
}

// CreateCampaign targets every device in group.
func (s *Store) CreateCampaign(group string, plan ota.Plan, actor string) (CampaignInfo, error) {
	s.mu.Lock()
	found := false
	for _, f := range s.firmware {
		if f.Version == plan.FirmwareVersion && f.Group == group {
			found = true
		}
	}
	var targets []string
	for _, d := range s.devices {
		if d.Group == group && d.Firmware != plan.FirmwareVersion {
			targets = append(targets, d.ID)
		}
	}
	s.mu.Unlock()
	if !found {
		return CampaignInfo{}, fmt.Errorf("firmware %s not uploaded for %s", plan.FirmwareVersion, group)
	}
	c, err := ota.New(plan, targets)
	if err != nil {
		return CampaignInfo{}, err
	}
	s.mu.Lock()
	s.campaignSeq++
	id := fmt.Sprintf("cmp-%03d", s.campaignSeq)
	s.campaigns[id] = &campaign{c: c, info: CampaignInfo{
		ID: id, Firmware: plan.FirmwareVersion, Group: group, Plan: plan,
		Total: len(targets), Waves: c.Waves(), CreatedAt: time.Now(), CreatedBy: actor,
	}}
	s.mu.Unlock()
	return s.Campaign(id)
}

func (s *Store) Campaign(id string) (CampaignInfo, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c, ok := s.campaigns[id]
	if !ok {
		return CampaignInfo{}, fmt.Errorf("campaign %s not found", id)
	}
	info := c.info
	info.State = c.c.State()
	info.Progress = c.c.Progress()
	return info, nil
}

func (s *Store) Campaigns() []CampaignInfo {
	s.mu.RLock()
	ids := make([]string, 0, len(s.campaigns))
	for id := range s.campaigns {
		ids = append(ids, id)
	}
	s.mu.RUnlock()
	sort.Sort(sort.Reverse(sort.StringSlice(ids)))
	out := make([]CampaignInfo, 0, len(ids))
	for _, id := range ids {
		if c, err := s.Campaign(id); err == nil {
			out = append(out, c)
		}
	}
	return out
}

// CampaignControl runs pause, resume or abort.
func (s *Store) CampaignControl(id, action string) error {
	s.mu.RLock()
	c, ok := s.campaigns[id]
	s.mu.RUnlock()
	if !ok {
		return fmt.Errorf("campaign %s not found", id)
	}
	switch action {
	case "pause":
		c.c.Pause()
	case "resume":
		c.c.Resume()
	case "abort":
		c.c.Abort()
	default:
		return fmt.Errorf("unknown action %q", action)
	}
	return nil
}

// OTACampaign exposes the underlying campaign to the rollout worker.
func (s *Store) OTACampaign(id string) (*ota.Campaign, CampaignInfo, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c, ok := s.campaigns[id]
	if !ok {
		return nil, CampaignInfo{}, false
	}
	return c.c, c.info, true
}

// ---- integrations ----

func (s *Store) AddIntegration(in Integration) (Integration, error) {
	if in.Kind != "webhook" && in.Kind != "influxdb" {
		return Integration{}, errors.New("kind must be webhook or influxdb")
	}
	if in.Name == "" || !(strings.HasPrefix(in.URL, "https://") || strings.HasPrefix(in.URL, "http://")) {
		return Integration{}, errors.New("name and an http(s) URL are required")
	}
	if in.Kind == "influxdb" && (in.Bucket == "" || in.Org == "") {
		return Integration{}, errors.New("InfluxDB needs org and bucket")
	}
	if in.Events == "" {
		in.Events = "*"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.integSeq++
	in.ID = fmt.Sprintf("int-%03d", s.integSeq)
	in.Enabled = true
	in.CreatedAt = time.Now()
	in.Deliveries = nil
	cp := in
	s.integrations[in.ID] = &cp
	return cp, nil
}

func (s *Store) Integrations() []Integration {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Integration, 0, len(s.integrations))
	for _, in := range s.integrations {
		cp := *in
		cp.Deliveries = append([]Delivery(nil), in.Deliveries...)
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (s *Store) SetIntegrationEnabled(id string, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	in, ok := s.integrations[id]
	if !ok {
		return fmt.Errorf("integration %s not found", id)
	}
	in.Enabled = on
	return nil
}

func (s *Store) RecordDelivery(id string, d Delivery) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if in, ok := s.integrations[id]; ok {
		in.Deliveries = append([]Delivery{d}, in.Deliveries...)
		if len(in.Deliveries) > maxDeliver {
			in.Deliveries = in.Deliveries[:maxDeliver]
		}
	}
}

// ---- audit ----

func (s *Store) Audit(actor, action, target string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.audit = append(s.audit, AuditEntry{At: time.Now(), Actor: actor, Action: action, Target: target})
	if len(s.audit) > maxAuditLog {
		s.audit = s.audit[len(s.audit)-maxAuditLog:]
	}
}

func (s *Store) AuditLog(limit int) []AuditEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []AuditEntry
	for i := len(s.audit) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, s.audit[i])
	}
	return out
}

// ---- overview ----

// Overview is the fleet summary on the console home page.
type Overview struct {
	Devices        int            `json:"devices"`
	Online         int            `json:"online"`
	Offline        int            `json:"offline"`
	Alerts24h      int            `json:"alerts24h"`
	Events24h      int            `json:"events24h"`
	Buffered       int            `json:"bufferedBatches"`
	ByFirmware     map[string]int `json:"byFirmware"`
	ByGroup        map[string]int `json:"byGroup"`
	ByCustomer     map[string]int `json:"byCustomer"`
	ExpiringIn90d  int            `json:"activationsExpiring90d"`
	ActiveCampaign int            `json:"activeCampaigns"`
	Groups         []string       `json:"groups"`
	Customers      []string       `json:"customers"`
}

func (s *Store) Overview(now time.Time) Overview { return s.OverviewFor(now, "") }

// OverviewFor limits the overview to one customer ("" = whole fleet).
func (s *Store) OverviewFor(now time.Time, customer string) Overview {
	s.mu.RLock()
	defer s.mu.RUnlock()
	o := Overview{ByFirmware: map[string]int{}, ByGroup: map[string]int{}, ByCustomer: map[string]int{}}
	for _, d := range s.devices {
		if customer != "" && d.Customer != customer {
			continue
		}
		o.Devices++
		if d.Online {
			o.Online++
		} else {
			o.Offline++
		}
		o.Buffered += d.OutboxPending
		o.ByFirmware[d.Group+" "+d.Firmware]++
		o.ByGroup[d.Group]++
		o.ByCustomer[d.Customer]++
		if d.ActivationExpires.Sub(now) < 90*24*time.Hour {
			o.ExpiringIn90d++
		}
	}
	cut := now.Add(-24 * time.Hour)
	for i := len(s.events) - 1; i >= 0 && s.events[i].At.After(cut); i-- {
		if customer != "" && s.events[i].Customer != customer {
			continue
		}
		o.Events24h++
		if s.events[i].Level != "info" {
			o.Alerts24h++
		}
	}
	for _, c := range s.campaigns {
		if st := c.c.State(); st == ota.Running || st == ota.Paused {
			o.ActiveCampaign++
		}
	}
	for g := range o.ByGroup {
		o.Groups = append(o.Groups, g)
	}
	for c := range o.ByCustomer {
		o.Customers = append(o.Customers, c)
	}
	sort.Strings(o.Groups)
	sort.Strings(o.Customers)
	return o
}
