// Package integrations delivers device data and events to customer
// systems: signed webhooks and InfluxDB links.
//
// Every delivery goes through a PostgreSQL outbox. Telemetry rows are queued
// in the same transaction that stores the batch (see pgstore.StoreBatch) and
// event rows in the same transaction as the event, so nothing is lost if a
// destination is down or the server restarts. Workers retry with backoff,
// and several server instances can drain the outbox concurrently
// (FOR UPDATE SKIP LOCKED).
package integrations

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rzkhan8691/teloro/backend/internal/influx"
	"github.com/rzkhan8691/teloro/backend/internal/telemetry"
	"github.com/rzkhan8691/teloro/backend/internal/webhook"
)

// Integration is a configured destination. Secret is never returned by List.
type Integration struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"` // webhook | influxdb
	Name      string    `json:"name"`
	Customer  string    `json:"customer"`
	URL       string    `json:"url"`
	Events    string    `json:"events"`
	Org       string    `json:"org,omitempty"`
	Bucket    string    `json:"bucket,omitempty"`
	Enabled   bool      `json:"enabled"`
	CreatedBy string    `json:"createdBy"`
	CreatedAt time.Time `json:"createdAt"`
	Stats     Stats     `json:"stats"`
	Secret    string    `json:"-"`
}

// Stats summarises the outbox for one integration.
type Stats struct {
	Pending     int        `json:"pending"`
	Delivered24 int        `json:"delivered24h"`
	Dead        int        `json:"dead"`
	LastOK      *time.Time `json:"lastOk,omitempty"`
	LastError   string     `json:"lastError,omitempty"`
	LastErrorAt *time.Time `json:"lastErrorAt,omitempty"`
}

// Delivery is one outbox row.
type Delivery struct {
	ID        int64      `json:"id"`
	Event     string     `json:"event"`
	Status    string     `json:"status"`
	Attempts  int        `json:"attempts"`
	LastCode  int        `json:"lastCode"`
	LastError string     `json:"lastError,omitempty"`
	CreatedAt time.Time  `json:"createdAt"`
	DoneAt    *time.Time `json:"doneAt,omitempty"`
	NextAt    time.Time  `json:"nextAt"`
}

// Event is what webhooks receive.
type Event struct {
	ID       int64     `json:"id"`
	At       time.Time `json:"at"`
	DeviceID string    `json:"deviceId,omitempty"`
	Customer string    `json:"customer,omitempty"`
	Name     string    `json:"event"`
	Data     string    `json:"data"`
	Level    string    `json:"level"`
}

type Service struct {
	Pool   *pgxpool.Pool
	Client *http.Client
	// MaxAge after which an undeliverable row is marked dead (default 72h).
	MaxAge time.Duration
	// MaxBackoff caps the retry delay (default 10 minutes).
	MaxBackoff time.Duration
	Now        func() time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

var ErrNotFound = errors.New("integration not found")

func newID(prefix string, n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

// Validate checks a new integration.
func Validate(in *Integration) error {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return errors.New("name is required")
	}
	u, err := url.Parse(in.URL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return errors.New("url must be an http(s) URL")
	}
	switch in.Kind {
	case "webhook":
		if in.Events == "" {
			in.Events = "*"
		}
	case "influxdb":
		if in.Org == "" || in.Bucket == "" || in.Secret == "" {
			return errors.New("InfluxDB needs org, bucket and token")
		}
		in.Events = "telemetry"
	default:
		return errors.New("kind must be webhook or influxdb")
	}
	return nil
}

// Create stores an integration. For webhooks a signing secret is generated
// and returned (shown once in the console).
func (s *Service) Create(ctx context.Context, in Integration) (Integration, string, error) {
	if err := Validate(&in); err != nil {
		return in, "", err
	}
	in.ID = newID("int-", 5)
	shown := ""
	if in.Kind == "webhook" {
		in.Secret = "whsec_" + newID("", 24)
		shown = in.Secret
	}
	err := s.Pool.QueryRow(ctx, `INSERT INTO integrations (id, customer, kind, name, url, events, org, bucket, secret, created_by)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING created_at, enabled`,
		in.ID, in.Customer, in.Kind, in.Name, in.URL, in.Events, in.Org, in.Bucket, in.Secret, in.CreatedBy).Scan(&in.CreatedAt, &in.Enabled)
	return in, shown, err
}

// List returns integrations (all when customer is "", else that customer's
// and platform-level ones) with outbox stats.
func (s *Service) List(ctx context.Context, customer string) ([]Integration, error) {
	rows, err := s.Pool.Query(ctx, `
SELECT i.id, i.kind, i.name, i.customer, i.url, i.events, i.org, i.bucket, i.enabled, i.created_by, i.created_at,
  count(*) FILTER (WHERE d.status = 'pending'),
  count(*) FILTER (WHERE d.status = 'done' AND d.done_at > now() - interval '24 hours'),
  count(*) FILTER (WHERE d.status = 'dead'),
  max(d.done_at) FILTER (WHERE d.status = 'done')
FROM integrations i LEFT JOIN deliveries d ON d.integration_id = i.id
WHERE $1 = '' OR i.customer = $1
GROUP BY i.id ORDER BY i.created_at`, customer)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Integration, error) {
		var in Integration
		err := r.Scan(&in.ID, &in.Kind, &in.Name, &in.Customer, &in.URL, &in.Events, &in.Org, &in.Bucket, &in.Enabled,
			&in.CreatedBy, &in.CreatedAt, &in.Stats.Pending, &in.Stats.Delivered24, &in.Stats.Dead, &in.Stats.LastOK)
		return in, err
	})
	if err != nil {
		return nil, err
	}
	for i := range out {
		var msg string
		var at time.Time
		err := s.Pool.QueryRow(ctx, `SELECT last_error, created_at FROM deliveries
WHERE integration_id=$1 AND last_error <> '' ORDER BY id DESC LIMIT 1`, out[i].ID).Scan(&msg, &at)
		if err == nil {
			out[i].Stats.LastError, out[i].Stats.LastErrorAt = msg, &at
		}
	}
	if out == nil {
		out = []Integration{}
	}
	return out, nil
}

// Get returns one integration including its secret.
func (s *Service) Get(ctx context.Context, id string) (Integration, error) {
	var in Integration
	err := s.Pool.QueryRow(ctx, `SELECT id, kind, name, customer, url, events, org, bucket, secret, enabled, created_by, created_at
FROM integrations WHERE id=$1`, id).Scan(&in.ID, &in.Kind, &in.Name, &in.Customer, &in.URL, &in.Events, &in.Org,
		&in.Bucket, &in.Secret, &in.Enabled, &in.CreatedBy, &in.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return in, ErrNotFound
	}
	return in, err
}

func (s *Service) SetEnabled(ctx context.Context, id string, on bool) error {
	tag, err := s.Pool.Exec(ctx, `UPDATE integrations SET enabled=$2 WHERE id=$1`, id, on)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

func (s *Service) Delete(ctx context.Context, id string) error {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM integrations WHERE id=$1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// Deliveries returns recent outbox rows for an integration.
func (s *Service) Deliveries(ctx context.Context, id string, limit int) ([]Delivery, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id, event, status, attempts, last_code, last_error, created_at, done_at, next_at
FROM deliveries WHERE integration_id=$1 ORDER BY id DESC LIMIT $2`, id, limit)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Delivery, error) {
		var d Delivery
		err := r.Scan(&d.ID, &d.Event, &d.Status, &d.Attempts, &d.LastCode, &d.LastError, &d.CreatedAt, &d.DoneAt, &d.NextAt)
		return d, err
	})
	if out == nil {
		out = []Delivery{}
	}
	return out, err
}

// Retry puts dead rows of an integration back in the queue.
func (s *Service) Retry(ctx context.Context, id string) (int64, error) {
	tag, err := s.Pool.Exec(ctx, `UPDATE deliveries SET status='pending', next_at=now(), attempts=0
WHERE integration_id=$1 AND status='dead'`, id)
	return tag.RowsAffected(), err
}

// Matches reports whether an event name passes a filter like "alert.*,device.offline".
func Matches(filter, name string) bool {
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

// Emit stores an event and queues it for every matching webhook, in one
// transaction. It returns the event with its ID.
func (s *Service) Emit(ctx context.Context, e Event) (Event, error) {
	if e.At.IsZero() {
		e.At = s.now()
	}
	if e.Level == "" {
		e.Level = "info"
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return e, err
	}
	defer tx.Rollback(ctx)
	if e.Customer == "" && e.DeviceID != "" {
		tx.QueryRow(ctx, `SELECT customer FROM devices WHERE id=$1`, e.DeviceID).Scan(&e.Customer)
	}
	if err := tx.QueryRow(ctx, `INSERT INTO events (at, device_id, customer, name, data, level)
VALUES ($1, NULLIF($2,''), NULLIF($3,''), $4, $5, $6) RETURNING id`,
		e.At, e.DeviceID, e.Customer, e.Name, e.Data, e.Level).Scan(&e.ID); err != nil {
		return e, err
	}
	rows, err := tx.Query(ctx, `SELECT id, events FROM integrations
WHERE kind='webhook' AND enabled AND (customer='' OR customer=$1)`, e.Customer)
	if err != nil {
		return e, err
	}
	type target struct{ id, filter string }
	var targets []target
	for rows.Next() {
		var t target
		rows.Scan(&t.id, &t.filter)
		targets = append(targets, t)
	}
	rows.Close()
	payload, _ := json.Marshal(e)
	for _, t := range targets {
		if !Matches(t.filter, e.Name) {
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO deliveries (integration_id, event, payload) VALUES ($1,$2,$3)`, t.id, e.Name, payload); err != nil {
			return e, err
		}
	}
	return e, tx.Commit(ctx)
}

// Test queues a test delivery: a test event for webhooks, one sample for InfluxDB.
func (s *Service) Test(ctx context.Context, id string) error {
	in, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	var payload []byte
	ev := "test"
	if in.Kind == "webhook" {
		payload, _ = json.Marshal(Event{At: s.now(), Name: "test.ping", Data: "Test delivery from Teloro", Level: "info", Customer: in.Customer})
		ev = "test.ping"
	} else {
		v := 1.0
		payload, _ = json.Marshal(telemetry.Batch{DeviceID: "teloro-test", Samples: []telemetry.Sample{{Name: "test", Num: &v, Time: s.now()}}})
	}
	_, err = s.Pool.Exec(ctx, `INSERT INTO deliveries (integration_id, event, payload) VALUES ($1,$2,$3)`, id, ev, payload)
	return err
}

// ---- worker ----

type job struct {
	id       int64
	event    string
	payload  []byte
	attempts int
	created  time.Time
	in       Integration
}

// Run drains the outbox until ctx ends.
func (s *Service) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		for {
			n, err := s.Drain(ctx, 50)
			if err != nil || n == 0 {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Drain attempts up to limit due deliveries once each and returns how many it tried.
func (s *Service) Drain(ctx context.Context, limit int) (int, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, `
SELECT d.id, d.event, d.payload, d.attempts, d.created_at,
       i.id, i.kind, i.url, i.org, i.bucket, i.secret, i.enabled
FROM deliveries d JOIN integrations i ON i.id = d.integration_id
WHERE d.status = 'pending' AND d.next_at <= now()
ORDER BY d.next_at, d.id LIMIT $1
FOR UPDATE OF d SKIP LOCKED`, limit)
	if err != nil {
		return 0, err
	}
	var jobs []job
	for rows.Next() {
		var j job
		if err := rows.Scan(&j.id, &j.event, &j.payload, &j.attempts, &j.created, &j.in.ID, &j.in.Kind, &j.in.URL,
			&j.in.Org, &j.in.Bucket, &j.in.Secret, &j.in.Enabled); err != nil {
			rows.Close()
			return 0, err
		}
		jobs = append(jobs, j)
	}
	rows.Close()
	if len(jobs) == 0 {
		return 0, nil
	}
	type result struct {
		code int
		err  error
	}
	res := make([]result, len(jobs))
	done := make(chan struct{}, len(jobs))
	sem := make(chan struct{}, 8)
	for i := range jobs {
		go func(i int) {
			sem <- struct{}{}
			defer func() { <-sem; done <- struct{}{} }()
			if !jobs[i].in.Enabled {
				res[i] = result{0, errors.New("integration disabled")}
				return
			}
			res[i].code, res[i].err = s.deliver(ctx, jobs[i])
		}(i)
	}
	for range jobs {
		<-done
	}
	maxAge, maxBack := s.MaxAge, s.MaxBackoff
	if maxAge == 0 {
		maxAge = 72 * time.Hour
	}
	if maxBack == 0 {
		maxBack = 10 * time.Minute
	}
	now := s.now()
	for i, j := range jobs {
		r := res[i]
		if r.err == nil {
			_, err = tx.Exec(ctx, `UPDATE deliveries SET status='done', attempts=attempts+1, last_code=$2, last_error='', done_at=now() WHERE id=$1`, j.id, r.code)
		} else {
			status := "pending"
			if now.Sub(j.created) > maxAge {
				status = "dead"
			}
			back := time.Second << min(j.attempts, 20)
			if back > maxBack {
				back = maxBack
			}
			if !j.in.Enabled {
				back = maxBack // paused: keep the data, check again later
			}
			msg := r.err.Error()
			if len(msg) > 300 {
				msg = msg[:300]
			}
			_, err = tx.Exec(ctx, `UPDATE deliveries SET status=$2, attempts=attempts+1, last_code=$3, last_error=$4, next_at=$5 WHERE id=$1`,
				j.id, status, r.code, msg, now.Add(back))
		}
		if err != nil {
			return 0, err
		}
	}
	return len(jobs), tx.Commit(ctx)
}

func (s *Service) client() *http.Client {
	if s.Client != nil {
		return s.Client
	}
	return &http.Client{Timeout: 10 * time.Second}
}

// recorder notes the HTTP status of the last response.
type recorder struct {
	base http.RoundTripper
	last int
}

func (r *recorder) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := r.base.RoundTrip(req)
	if resp != nil {
		r.last = resp.StatusCode
	}
	return resp, err
}

func (s *Service) recording() (*http.Client, *recorder) {
	base := s.client()
	rt := base.Transport
	if rt == nil {
		rt = http.DefaultTransport
	}
	rec := &recorder{base: rt}
	c := *base
	c.Transport = rec
	return &c, rec
}

func (s *Service) deliver(ctx context.Context, j job) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	c, rec := s.recording()
	switch j.in.Kind {
	case "webhook":
		snd := &webhook.Sender{Client: c, MaxAttempts: 1}
		_, err := snd.Deliver(ctx, webhook.Endpoint{URL: j.in.URL, Secret: []byte(j.in.Secret)}, fmt.Sprintf("dlv-%d", j.id), j.payload)
		return rec.last, err
	case "influxdb":
		var b telemetry.Batch
		if err := json.Unmarshal(j.payload, &b); err != nil {
			return 0, err
		}
		w := &influx.Writer{Cfg: influx.Config{URL: j.in.URL, Org: j.in.Org, Bucket: j.in.Bucket, Token: j.in.Secret}, Client: c}
		err := w.Write(ctx, b)
		return rec.last, err
	}
	return 0, fmt.Errorf("unknown kind %q", j.in.Kind)
}
