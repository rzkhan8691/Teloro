// Package licensing issues, lists and revokes prepaid device activations
// (Ed25519 tokens, see package license) and keeps the revocation list the
// device gateways consult.
package licensing

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rzkhan8691/teloro/backend/internal/license"
)

type Activation struct {
	TokenID   string     `json:"tokenId"`
	DeviceID  string     `json:"deviceId"`
	Customer  string     `json:"customer"`
	Plan      string     `json:"plan"`
	IssuedAt  time.Time  `json:"issuedAt"`
	ExpiresAt time.Time  `json:"expiresAt"`
	IssuedBy  string     `json:"issuedBy"`
	RevokedAt *time.Time `json:"revokedAt,omitempty"`
	RevokedBy string     `json:"revokedBy,omitempty"`
	Status    string     `json:"status"` // active | expiring | expired | revoked
	DaysLeft  int        `json:"daysLeft"`
	LastSeen  *time.Time `json:"lastSeen,omitempty"`
}

// Issued is a new activation including its token (shown once).
type Issued struct {
	Activation
	Token string `json:"token"`
}

type Summary struct {
	Active   int `json:"active"`
	Expiring int `json:"expiring90d"`
	Expired  int `json:"expired"`
	Revoked  int `json:"revoked"`
}

type Service struct {
	Pool *pgxpool.Pool
	// Key signs new activations. Nil means issuing is done offline with the
	// teloro-license CLI (recommended: keep the key in a KMS/HSM).
	Key ed25519.PrivateKey

	mu      sync.RWMutex
	revoked map[string]bool
}

var deviceID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,63}$`)

func status(a *Activation, now time.Time) {
	a.DaysLeft = int(a.ExpiresAt.Sub(now).Hours() / 24)
	switch {
	case a.RevokedAt != nil:
		a.Status = "revoked"
	case a.DaysLeft < 0:
		a.Status = "expired"
	case a.DaysLeft < 90:
		a.Status = "expiring"
	default:
		a.Status = "active"
	}
}

// Issue creates count activations for a customer, years long, with device
// IDs prefix-0001... (or the exact ID when count is 1 and exact is set).
func (s *Service) Issue(ctx context.Context, customer, plan, prefix string, count, years int, exact bool, by string) ([]Issued, error) {
	if s.Key == nil {
		return nil, errors.New("issuing is disabled on this server: set TELORO_LICENSE_KEY or use the teloro-license CLI")
	}
	if customer == "" || count < 1 || count > 5000 || years < 1 || years > 10 {
		return nil, errors.New("customer, 1-5000 devices and 1-10 years are required")
	}
	if plan == "" {
		plan = "standard"
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var start int
	if !exact {
		// Continue numbering after the highest existing ID with this prefix.
		tx.QueryRow(ctx, `SELECT count(*) FROM activations WHERE device_id LIKE $1 || '-%'`, prefix).Scan(&start)
	}
	now := time.Now().UTC().Truncate(time.Second)
	out := make([]Issued, 0, count)
	for i := 1; i <= count; i++ {
		id := prefix
		if !exact {
			id = fmt.Sprintf("%s-%04d", prefix, start+i)
		}
		if !deviceID.MatchString(id) {
			return nil, fmt.Errorf("invalid device ID %q", id)
		}
		b := make([]byte, 9)
		rand.Read(b)
		c := license.FiveYearDevice(id, customer, plan, base64.RawURLEncoding.EncodeToString(b), now)
		c.ExpiresAt = now.AddDate(years, 0, 0)
		tok, err := license.Issue(s.Key, c)
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO activations (token_id, device_id, customer, plan, issued_at, expires_at, issued_by)
VALUES ($1,$2,$3,$4,$5,$6,$7)`, c.TokenID, id, customer, plan, now, c.ExpiresAt, by); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO devices (id, customer, activation_expires) VALUES ($1,$2,$3)
ON CONFLICT (id) DO UPDATE SET customer=EXCLUDED.customer, activation_expires=EXCLUDED.activation_expires`, id, customer, c.ExpiresAt); err != nil {
			return nil, err
		}
		a := Activation{TokenID: c.TokenID, DeviceID: id, Customer: customer, Plan: plan, IssuedAt: now, ExpiresAt: c.ExpiresAt, IssuedBy: by}
		status(&a, now)
		out = append(out, Issued{Activation: a, Token: tok})
	}
	return out, tx.Commit(ctx)
}

// Record registers an activation the first time a device presents it (for
// tokens issued offline with the CLI).
func (s *Service) Record(ctx context.Context, c license.Claims) {
	if c.TokenID == "" {
		return
	}
	s.Pool.Exec(ctx, `INSERT INTO activations (token_id, device_id, customer, plan, issued_at, expires_at, issued_by)
VALUES ($1,$2,$3,$4,$5,$6,'cli') ON CONFLICT DO NOTHING`, c.TokenID, c.Subject, c.Customer, c.Plan, c.IssuedAt, c.ExpiresAt)
}

// List returns activations ("" = all customers).
func (s *Service) List(ctx context.Context, customer string, limit int) ([]Activation, Summary, error) {
	rows, err := s.Pool.Query(ctx, `SELECT a.token_id, a.device_id, a.customer, a.plan, a.issued_at, a.expires_at, a.issued_by,
  a.revoked_at, a.revoked_by, d.last_seen
FROM activations a LEFT JOIN devices d ON d.id = a.device_id
WHERE $1 = '' OR a.customer = $1 ORDER BY a.expires_at, a.device_id LIMIT $2`, customer, limit)
	var sum Summary
	if err != nil {
		return nil, sum, err
	}
	now := time.Now()
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Activation, error) {
		var a Activation
		err := r.Scan(&a.TokenID, &a.DeviceID, &a.Customer, &a.Plan, &a.IssuedAt, &a.ExpiresAt, &a.IssuedBy, &a.RevokedAt, &a.RevokedBy, &a.LastSeen)
		status(&a, now)
		return a, err
	})
	for _, a := range out {
		switch a.Status {
		case "active":
			sum.Active++
		case "expiring":
			sum.Expiring++
		case "expired":
			sum.Expired++
		case "revoked":
			sum.Revoked++
		}
	}
	if out == nil {
		out = []Activation{}
	}
	return out, sum, err
}

var ErrNotFound = errors.New("activation not found")

// Revoke blocks an activation immediately (stolen or decommissioned device).
func (s *Service) Revoke(ctx context.Context, tokenID, customer, by string) error {
	tag, err := s.Pool.Exec(ctx, `UPDATE activations SET revoked_at=now(), revoked_by=$3
WHERE token_id=$1 AND ($2 = '' OR customer = $2) AND revoked_at IS NULL`, tokenID, customer, by)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	s.mu.Lock()
	if s.revoked == nil {
		s.revoked = map[string]bool{}
	}
	s.revoked[tokenID] = true
	s.mu.Unlock()
	return nil
}

// MarkRevoked adds token IDs revoked elsewhere (e.g. by removing a device)
// to the cached list, so they are refused at once.
func (s *Service) MarkRevoked(ids ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.revoked == nil {
		s.revoked = map[string]bool{}
	}
	for _, id := range ids {
		s.revoked[id] = true
	}
}

// Revoked reports whether a token ID is revoked (from the cached list).
func (s *Service) Revoked(tokenID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.revoked[tokenID]
}

// Refresh reloads the revocation list; call at start and periodically so
// revocations made on another server instance take effect here.
func (s *Service) Refresh(ctx context.Context) error {
	rows, err := s.Pool.Query(ctx, `SELECT token_id FROM activations WHERE revoked_at IS NOT NULL`)
	if err != nil {
		return err
	}
	m := map[string]bool{}
	for rows.Next() {
		var id string
		rows.Scan(&id)
		m[id] = true
	}
	rows.Close()
	s.mu.Lock()
	s.revoked = m
	s.mu.Unlock()
	return rows.Err()
}
