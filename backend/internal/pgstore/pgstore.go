// Package pgstore is Teloro's PostgreSQL storage: devices, idempotent batch
// ingestion, readings (partitioned by month), latest values, events and
// OTA campaign state. Works on Amazon RDS for PostgreSQL and on-prem.
package pgstore

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rzkhan8691/teloro/backend/internal/telemetry"
)

//go:embed schema.sql
var schema string

// Store wraps a connection pool.
type Store struct {
	Pool *pgxpool.Pool
}

// Open connects and applies the schema.
func Open(ctx context.Context, url string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	if cfg.MaxConns < 16 {
		cfg.MaxConns = 16
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	s := &Store{Pool: pool}
	if _, err := pool.Exec(ctx, schema); err != nil {
		pool.Close()
		return nil, fmt.Errorf("apply schema: %w", err)
	}
	if err := s.EnsurePartitions(ctx, time.Now()); err != nil {
		pool.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() { s.Pool.Close() }

// EnsurePartitions creates monthly readings partitions from last month to
// two months ahead. Call at start and daily.
func (s *Store) EnsurePartitions(ctx context.Context, now time.Time) error {
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	for i := -1; i <= 2; i++ {
		from := first.AddDate(0, i, 0)
		to := from.AddDate(0, 1, 0)
		name := fmt.Sprintf("readings_%04d%02d", from.Year(), from.Month())
		var exists bool
		if err := s.Pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&exists); err != nil {
			return err
		}
		if exists {
			continue
		}
		sql := fmt.Sprintf(`CREATE TABLE %s PARTITION OF readings FOR VALUES FROM ('%s') TO ('%s')`,
			name, from.Format(time.RFC3339), to.Format(time.RFC3339))
		if _, err := s.Pool.Exec(ctx, sql); err != nil {
			// Rows for this month already sit in the default partition;
			// they stay there and remain queryable.
			continue
		}
	}
	return nil
}

// Device is the registry row.
type Device struct {
	ID, Customer, Group, Name, Site, Board, Firmware string
	ActivationExpires                                time.Time
	LastSeen                                         *time.Time
}

// UpsertDevice creates or updates registry fields (empty fields are kept).
func (s *Store) UpsertDevice(ctx context.Context, d Device) error {
	var exp any
	if !d.ActivationExpires.IsZero() {
		exp = d.ActivationExpires
	}
	_, err := s.Pool.Exec(ctx, `
INSERT INTO devices (id, customer, grp, name, site, board, firmware, activation_expires)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
ON CONFLICT (id) DO UPDATE SET
  customer = COALESCE(NULLIF(EXCLUDED.customer,''), devices.customer),
  grp      = COALESCE(NULLIF(EXCLUDED.grp,''), devices.grp),
  name     = COALESCE(NULLIF(EXCLUDED.name,''), devices.name),
  site     = COALESCE(NULLIF(EXCLUDED.site,''), devices.site),
  board    = COALESCE(NULLIF(EXCLUDED.board,''), devices.board),
  firmware = COALESCE(NULLIF(EXCLUDED.firmware,''), devices.firmware),
  activation_expires = COALESCE(EXCLUDED.activation_expires, devices.activation_expires)`,
		d.ID, d.Customer, d.Group, d.Name, d.Site, d.Board, d.Firmware, exp)
	return err
}

// Devices lists the registry (removed devices are left out).
func (s *Store) Devices(ctx context.Context) ([]Device, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id, customer, grp, name, site, board, firmware,
	  COALESCE(activation_expires, 'epoch'), last_seen FROM devices
	  WHERE decommissioned_at IS NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Device, error) {
		var d Device
		err := r.Scan(&d.ID, &d.Customer, &d.Group, &d.Name, &d.Site, &d.Board, &d.Firmware, &d.ActivationExpires, &d.LastSeen)
		return d, err
	})
}

// StoreBatch writes a batch exactly once. It returns duplicate=true (and
// writes nothing) if this (device, seq) was stored before, by any server.
func (s *Store) StoreBatch(ctx context.Context, b telemetry.Batch) (duplicate bool, err error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `INSERT INTO batches (device_id, seq, samples) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`,
		b.DeviceID, int64(b.Seq), len(b.Samples))
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		return true, nil
	}
	rows := make([][]any, len(b.Samples))
	var last time.Time
	for i, sm := range b.Samples {
		rows[i] = []any{b.DeviceID, sm.Name, sm.Time, sm.Num, sm.Bool, sm.Text, int64(b.Seq)}
		if sm.Time.After(last) {
			last = sm.Time
		}
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"readings"},
		[]string{"device_id", "name", "t", "num", "bool", "txt", "seq"}, pgx.CopyFromRows(rows)); err != nil {
		return false, err
	}
	batch := &pgx.Batch{}
	for _, sm := range b.Samples {
		batch.Queue(`INSERT INTO latest (device_id, name, t, num, bool, txt) VALUES ($1,$2,$3,$4,$5,$6)
ON CONFLICT (device_id, name) DO UPDATE SET t=EXCLUDED.t, num=EXCLUDED.num, bool=EXCLUDED.bool, txt=EXCLUDED.txt
WHERE latest.t <= EXCLUDED.t`, b.DeviceID, sm.Name, sm.Time, sm.Num, sm.Bool, sm.Text)
	}
	batch.Queue(`INSERT INTO devices (id, last_seen) VALUES ($1, now())
ON CONFLICT (id) DO UPDATE SET last_seen = now()`, b.DeviceID)
	// Forwarding to the customer's InfluxDB goes through the outbox, in this
	// same transaction: stored data is always forwarded, even after outages.
	payload, _ := json.Marshal(b)
	batch.Queue(`INSERT INTO deliveries (integration_id, event, payload)
SELECT i.id, 'telemetry', $2 FROM integrations i JOIN devices d ON d.id = $1
WHERE i.kind = 'influxdb' AND i.enabled AND (i.customer = '' OR i.customer = d.customer)`, b.DeviceID, payload)
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return false, err
	}
	return false, tx.Commit(ctx)
}

// Latest returns the latest value of every variable of a device.
type Latest struct {
	Device, Name string
	T            time.Time
	Num          *float64
	Bool         *bool
	Text         *string
}

func (s *Store) LatestAll(ctx context.Context) ([]Latest, error) {
	rows, err := s.Pool.Query(ctx, `SELECT device_id, name, t, num, bool, txt FROM latest`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Latest, error) {
		var l Latest
		err := r.Scan(&l.Device, &l.Name, &l.T, &l.Num, &l.Bool, &l.Text)
		return l, err
	})
}

// Point is one numeric reading.
type Point struct {
	T time.Time
	V float64
}

// Series returns numeric readings for a variable since a time, oldest first.
func (s *Store) Series(ctx context.Context, device, name string, since time.Time, limit int) ([]Point, error) {
	rows, err := s.Pool.Query(ctx, `SELECT t, num FROM (
  SELECT t, num FROM readings WHERE device_id=$1 AND name=$2 AND t >= $3 AND num IS NOT NULL ORDER BY t DESC LIMIT $4
) x ORDER BY t`, device, name, since, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Point, error) {
		var p Point
		err := r.Scan(&p.T, &p.V)
		return p, err
	})
}

// CountBatches returns stored batches (used by tests and diagnostics).
func (s *Store) CountBatches(ctx context.Context) (int64, error) {
	var n int64
	err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM batches`).Scan(&n)
	return n, err
}

// Event is a stored event.
type Event struct {
	ID                                  int64
	At                                  time.Time
	DeviceID, Customer, Name, Data, Lvl string
}

func (s *Store) AddEvent(ctx context.Context, e Event) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO events (at, device_id, customer, name, data, level) VALUES ($1,NULLIF($2,''),NULLIF($3,''),$4,$5,$6)`,
		e.At, e.DeviceID, e.Customer, e.Name, e.Data, e.Lvl)
	return err
}

func (s *Store) RecentEvents(ctx context.Context, limit int) ([]Event, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id, at, COALESCE(device_id,''), COALESCE(customer,''), name, data, level
FROM events ORDER BY at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Event, error) {
		var e Event
		err := r.Scan(&e.ID, &e.At, &e.DeviceID, &e.Customer, &e.Name, &e.Data, &e.Lvl)
		return e, err
	})
}

// ---- OTA campaigns ----

// Campaign is the persisted form of an OTA campaign.
type Campaign struct {
	ID       string
	Version  string
	Plan     json.RawMessage
	Devices  []string
	Manifest json.RawMessage
	Image    []byte
	State    string
	Status   map[string]string
}

var ErrNoCampaign = errors.New("no active campaign")

func (s *Store) SaveCampaign(ctx context.Context, c Campaign) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE campaigns SET active=false WHERE active`); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO campaigns (id, version, plan, devices, manifest, image) VALUES ($1,$2,$3,$4,$5,$6)`,
		c.ID, c.Version, c.Plan, c.Devices, c.Manifest, c.Image); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) SetCampaignStatus(ctx context.Context, campaign, device, status string) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO campaign_devices (campaign_id, device_id, status) VALUES ($1,$2,$3)
ON CONFLICT (campaign_id, device_id) DO UPDATE SET status=EXCLUDED.status, updated_at=now()`, campaign, device, status)
	return err
}

// SetCampaignState records an operator state change (paused, aborted, running).
func (s *Store) SetCampaignState(ctx context.Context, campaign, state string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE campaigns SET state=$2 WHERE id=$1`, campaign, state)
	return err
}

// Storer adapts the store to ingest.Storer-shaped calls (watermark not tracked).
func (s *Store) Ingest(ctx context.Context, b telemetry.Batch) (bool, uint64, error) {
	dup, err := s.StoreBatch(ctx, b)
	return dup, 0, err
}

// ActiveCampaign loads the active campaign with per-device statuses.
func (s *Store) ActiveCampaign(ctx context.Context) (Campaign, error) {
	var c Campaign
	err := s.Pool.QueryRow(ctx, `SELECT id, version, plan, devices, manifest, image, state FROM campaigns WHERE active ORDER BY created_at DESC LIMIT 1`).
		Scan(&c.ID, &c.Version, &c.Plan, &c.Devices, &c.Manifest, &c.Image, &c.State)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, ErrNoCampaign
	}
	if err != nil {
		return c, err
	}
	rows, err := s.Pool.Query(ctx, `SELECT device_id, status FROM campaign_devices WHERE campaign_id=$1`, c.ID)
	if err != nil {
		return c, err
	}
	defer rows.Close()
	c.Status = map[string]string{}
	for rows.Next() {
		var d, st string
		if err := rows.Scan(&d, &st); err != nil {
			return c, err
		}
		c.Status[d] = st
	}
	return c, rows.Err()
}
