// Package rules evaluates alert rules against live device data.
//
// Two kinds of rule:
//
//	threshold  a variable compared with a value (e.g. temperature > 30),
//	           optionally only after it has held for ForSeconds
//	offline    a device has not been heard from for ForSeconds
//
// A rule fires at most one alert per device at a time (enforced by a unique
// index), resolves it when the condition clears, and emits alert.fired /
// alert.resolved events, which webhooks can subscribe to.
package rules

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rzkhan8691/teloro/backend/internal/integrations"
	"github.com/rzkhan8691/teloro/backend/internal/telemetry"
)

type Rule struct {
	ID         string    `json:"id"`
	Customer   string    `json:"customer"`
	Name       string    `json:"name"`
	Kind       string    `json:"kind"` // threshold | offline
	Variable   string    `json:"variable,omitempty"`
	Op         string    `json:"op,omitempty"`
	Threshold  float64   `json:"threshold"`
	ForSeconds int       `json:"forSeconds"`
	Devices    string    `json:"devices"`
	Severity   string    `json:"severity"` // info | warn | critical
	Enabled    bool      `json:"enabled"`
	CreatedBy  string    `json:"createdBy"`
	CreatedAt  time.Time `json:"createdAt"`
	Firing     int       `json:"firing"`
}

type Alert struct {
	ID         int64      `json:"id"`
	RuleID     string     `json:"ruleId"`
	RuleName   string     `json:"ruleName"`
	DeviceID   string     `json:"deviceId"`
	Customer   string     `json:"customer"`
	Severity   string     `json:"severity"`
	Message    string     `json:"message"`
	Value      *float64   `json:"value,omitempty"`
	State      string     `json:"state"`
	StartedAt  time.Time  `json:"startedAt"`
	ResolvedAt *time.Time `json:"resolvedAt,omitempty"`
	AckedBy    string     `json:"ackedBy,omitempty"`
	AckedAt    *time.Time `json:"ackedAt,omitempty"`
}

// DeviceState is what offline rules look at.
type DeviceState struct {
	ID, Customer string
	LastSeen     time.Time
}

var ErrNotFound = errors.New("not found")

var ops = map[string]func(a, b float64) bool{
	">":  func(a, b float64) bool { return a > b },
	">=": func(a, b float64) bool { return a >= b },
	"<":  func(a, b float64) bool { return a < b },
	"<=": func(a, b float64) bool { return a <= b },
	"==": func(a, b float64) bool { return a == b },
	"!=": func(a, b float64) bool { return a != b },
}

// Validate checks and normalises a new rule.
func Validate(r *Rule) error {
	r.Name = strings.TrimSpace(r.Name)
	if r.Name == "" {
		return errors.New("name is required")
	}
	if r.Devices == "" {
		r.Devices = "*"
	}
	switch r.Severity {
	case "":
		r.Severity = "warn"
	case "info", "warn", "critical":
	default:
		return errors.New("severity must be info, warn or critical")
	}
	if r.ForSeconds < 0 || r.ForSeconds > 7*86400 {
		return errors.New("duration out of range")
	}
	switch r.Kind {
	case "threshold":
		if r.Variable == "" {
			return errors.New("variable is required")
		}
		if _, ok := ops[r.Op]; !ok {
			return errors.New("operator must be one of > >= < <= == !=")
		}
		if math.IsNaN(r.Threshold) || math.IsInf(r.Threshold, 0) {
			return errors.New("threshold must be a number")
		}
	case "offline":
		if r.ForSeconds < 60 {
			return errors.New("offline rules need at least 60 seconds")
		}
		r.Variable, r.Op = "", ""
	default:
		return errors.New("kind must be threshold or offline")
	}
	return nil
}

// Emitter publishes an event (stored, streamed to the console, sent to webhooks).
type Emitter func(ctx context.Context, e integrations.Event)

type key struct{ rule, device string }

type Engine struct {
	Pool *pgxpool.Pool
	Emit Emitter
	Now  func() time.Time

	mu      sync.Mutex
	rules   []Rule
	pending map[key]time.Time // condition true since
	firing  map[key]int64     // open alert ID
}

func New(pool *pgxpool.Pool, emit Emitter) *Engine {
	return &Engine{Pool: pool, Emit: emit, pending: map[key]time.Time{}, firing: map[key]int64{}}
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

// Load reads rules and open alerts (call at start and after rule changes).
func (e *Engine) Load(ctx context.Context) error {
	rs, err := e.Rules(ctx, "")
	if err != nil {
		return err
	}
	rows, err := e.Pool.Query(ctx, `SELECT id, rule_id, device_id FROM alerts WHERE state='firing'`)
	if err != nil {
		return err
	}
	firing := map[key]int64{}
	for rows.Next() {
		var id int64
		var k key
		rows.Scan(&id, &k.rule, &k.device)
		firing[k] = id
	}
	rows.Close()
	e.mu.Lock()
	e.rules, e.firing = rs, firing
	for k := range e.pending {
		if !e.hasRule(k.rule) {
			delete(e.pending, k)
		}
	}
	e.mu.Unlock()
	return rows.Err()
}

func (e *Engine) hasRule(id string) bool {
	for _, r := range e.rules {
		if r.ID == id && r.Enabled {
			return true
		}
	}
	return false
}

func newID() string {
	b := make([]byte, 5)
	rand.Read(b)
	return "rule-" + hex.EncodeToString(b)
}

func (e *Engine) Create(ctx context.Context, r Rule) (Rule, error) {
	if err := Validate(&r); err != nil {
		return r, err
	}
	r.ID = newID()
	err := e.Pool.QueryRow(ctx, `INSERT INTO rules (id, customer, name, kind, variable, op, threshold, for_seconds, devices, severity, created_by)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) RETURNING enabled, created_at`,
		r.ID, r.Customer, r.Name, r.Kind, r.Variable, r.Op, r.Threshold, r.ForSeconds, r.Devices, r.Severity, r.CreatedBy).
		Scan(&r.Enabled, &r.CreatedAt)
	if err != nil {
		return r, err
	}
	return r, e.Load(ctx)
}

// Get returns one rule.
func (e *Engine) Get(ctx context.Context, id string) (Rule, error) {
	rs, err := e.query(ctx, `WHERE r.id = $1`, id)
	if err != nil {
		return Rule{}, err
	}
	if len(rs) == 0 {
		return Rule{}, ErrNotFound
	}
	return rs[0], nil
}

func (e *Engine) SetEnabled(ctx context.Context, id string, on bool) error {
	tag, err := e.Pool.Exec(ctx, `UPDATE rules SET enabled=$2 WHERE id=$1`, id, on)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if !on {
		e.resolveRule(ctx, id, "rule disabled")
	}
	return e.Load(ctx)
}

func (e *Engine) Delete(ctx context.Context, id string) error {
	tag, err := e.Pool.Exec(ctx, `DELETE FROM rules WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return e.Load(ctx)
}

// Rules lists rules ("" = all customers) with their firing counts.
func (e *Engine) Rules(ctx context.Context, customer string) ([]Rule, error) {
	return e.query(ctx, `WHERE $1 = '' OR r.customer = $1`, customer)
}

func (e *Engine) query(ctx context.Context, where string, arg string) ([]Rule, error) {
	rows, err := e.Pool.Query(ctx, `SELECT r.id, r.customer, r.name, r.kind, r.variable, r.op, r.threshold, r.for_seconds,
  r.devices, r.severity, r.enabled, r.created_by, r.created_at,
  (SELECT count(*) FROM alerts a WHERE a.rule_id = r.id AND a.state = 'firing')
FROM rules r `+where+` ORDER BY r.created_at`, arg)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Rule, error) {
		var r Rule
		err := row.Scan(&r.ID, &r.Customer, &r.Name, &r.Kind, &r.Variable, &r.Op, &r.Threshold, &r.ForSeconds,
			&r.Devices, &r.Severity, &r.Enabled, &r.CreatedBy, &r.CreatedAt, &r.Firing)
		return r, err
	})
	if out == nil {
		out = []Rule{}
	}
	return out, err
}

// Alerts lists alerts, newest first. state is "firing", "resolved" or "".
func (e *Engine) Alerts(ctx context.Context, customer, state string, limit int) ([]Alert, error) {
	rows, err := e.Pool.Query(ctx, `SELECT a.id, a.rule_id, COALESCE(r.name,''), a.device_id, a.customer, a.severity, a.message, a.value,
  a.state, a.started_at, a.resolved_at, a.acked_by, a.acked_at
FROM alerts a LEFT JOIN rules r ON r.id = a.rule_id
WHERE ($1 = '' OR a.customer = $1) AND ($2 = '' OR a.state = $2)
ORDER BY (a.state = 'firing') DESC, a.started_at DESC LIMIT $3`, customer, state, limit)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Alert, error) {
		var a Alert
		err := row.Scan(&a.ID, &a.RuleID, &a.RuleName, &a.DeviceID, &a.Customer, &a.Severity, &a.Message, &a.Value,
			&a.State, &a.StartedAt, &a.ResolvedAt, &a.AckedBy, &a.AckedAt)
		return a, err
	})
	if out == nil {
		out = []Alert{}
	}
	return out, err
}

// Alert returns one alert.
func (e *Engine) Alert(ctx context.Context, id int64) (Alert, error) {
	var a Alert
	err := e.Pool.QueryRow(ctx, `SELECT id, device_id, customer, state FROM alerts WHERE id=$1`, id).
		Scan(&a.ID, &a.DeviceID, &a.Customer, &a.State)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

// Ack records that a person has seen an alert.
func (e *Engine) Ack(ctx context.Context, id int64, by string) error {
	tag, err := e.Pool.Exec(ctx, `UPDATE alerts SET acked_by=$2, acked_at=now() WHERE id=$1 AND acked_at IS NULL`, id, by)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

func matchDevice(filter, id string) bool { return integrations.Matches(filter, id) }

func applies(r Rule, device, customer string) bool {
	return r.Enabled && (r.Customer == "" || r.Customer == customer) && matchDevice(r.Devices, device)
}

// Observe evaluates threshold rules against a newly stored batch.
func (e *Engine) Observe(ctx context.Context, b telemetry.Batch, customer string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range e.rules {
		if r.Kind != "threshold" || !applies(r, b.DeviceID, customer) {
			continue
		}
		for _, s := range b.Samples {
			if s.Name != r.Variable || s.Num == nil {
				continue
			}
			k := key{r.ID, b.DeviceID}
			if ops[r.Op](*s.Num, r.Threshold) {
				since, ok := e.pending[k]
				if !ok {
					since = s.Time
					e.pending[k] = since
				}
				if _, open := e.firing[k]; !open && s.Time.Sub(since) >= time.Duration(r.ForSeconds)*time.Second {
					msg := fmt.Sprintf("%s %s %g (value %g)", r.Variable, r.Op, r.Threshold, *s.Num)
					e.fire(ctx, r, b.DeviceID, customer, msg, s.Num)
				}
			} else {
				delete(e.pending, k)
				if _, open := e.firing[k]; open {
					e.resolve(ctx, r, k, fmt.Sprintf("%s back to %g", r.Variable, *s.Num))
				}
			}
		}
	}
}

// CheckOffline evaluates offline rules (call periodically).
func (e *Engine) CheckOffline(ctx context.Context, devices []DeviceState) {
	now := e.now()
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range e.rules {
		if r.Kind != "offline" {
			continue
		}
		for _, d := range devices {
			if !applies(r, d.ID, d.Customer) || d.LastSeen.IsZero() {
				continue
			}
			k := key{r.ID, d.ID}
			silent := now.Sub(d.LastSeen)
			_, open := e.firing[k]
			switch {
			case silent >= time.Duration(r.ForSeconds)*time.Second && !open:
				e.fire(ctx, r, d.ID, d.Customer, fmt.Sprintf("no data for %s", silent.Round(time.Second)), nil)
			case silent < time.Duration(r.ForSeconds)*time.Second && open:
				e.resolve(ctx, r, k, "device reporting again")
			}
		}
	}
}

func level(sev string) string {
	switch sev {
	case "critical":
		return "error"
	case "info":
		return "info"
	}
	return "warn"
}

func (e *Engine) fire(ctx context.Context, r Rule, device, customer, msg string, v *float64) {
	var id int64
	err := e.Pool.QueryRow(ctx, `INSERT INTO alerts (rule_id, device_id, customer, severity, message, value)
VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING RETURNING id`, r.ID, device, customer, r.Severity, msg, v).Scan(&id)
	if err != nil {
		return // already firing (another instance) or the database is down; retried on the next sample
	}
	e.firing[key{r.ID, device}] = id
	if e.Emit != nil {
		e.Emit(ctx, integrations.Event{DeviceID: device, Customer: customer, Name: "alert.fired", Level: level(r.Severity),
			Data: fmt.Sprintf("%s: %s", r.Name, msg)})
	}
}

func (e *Engine) resolve(ctx context.Context, r Rule, k key, why string) {
	id := e.firing[k]
	if _, err := e.Pool.Exec(ctx, `UPDATE alerts SET state='resolved', resolved_at=now() WHERE id=$1 AND state='firing'`, id); err != nil {
		return
	}
	delete(e.firing, k)
	delete(e.pending, k)
	if e.Emit != nil {
		e.Emit(ctx, integrations.Event{DeviceID: k.device, Name: "alert.resolved", Level: "info", Data: fmt.Sprintf("%s: %s", r.Name, why)})
	}
}

func (e *Engine) resolveRule(ctx context.Context, ruleID, why string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range e.rules {
		if r.ID != ruleID {
			continue
		}
		for k := range e.firing {
			if k.rule == ruleID {
				e.resolve(ctx, r, k, why)
			}
		}
	}
}
