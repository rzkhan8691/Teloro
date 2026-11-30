// Package registry adds devices to the fleet and removes them, from the console.
//
// Adding a device registers it (name, group, site) and issues its 5-year
// activation token in one step. Removing a device revokes every activation it
// holds, so it is refused at its next connection, and hides it from the
// fleet; its row and all its readings are kept for history and export.
package registry

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rzkhan8691/teloro/backend/internal/licensing"
)

var (
	ErrExists   = errors.New("a device with this ID is already in the fleet")
	ErrNotFound = errors.New("device not found")
	validID     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,63}$`)
)

type Service struct {
	Pool      *pgxpool.Pool
	Licensing *licensing.Service
}

// NewDevice is what the console sends to add a device.
type NewDevice struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Customer string `json:"customer"`
	Group    string `json:"group"`
	Site     string `json:"site"`
	Board    string `json:"board"`
	Plan     string `json:"plan"`
	Years    int    `json:"years"`
}

// Added is the result: the activation token is shown once and not stored.
type Added struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Customer  string    `json:"customer"`
	Group     string    `json:"group"`
	Site      string    `json:"site"`
	Board     string    `json:"board"`
	Token     string    `json:"token,omitempty"`
	TokenID   string    `json:"tokenId,omitempty"`
	ExpiresAt time.Time `json:"expiresAt"`
	// Note explains a missing token (issuing disabled on this server).
	Note string `json:"note,omitempty"`
}

// Add registers a device and issues its activation.
func (s *Service) Add(ctx context.Context, d NewDevice, by string) (Added, error) {
	d.ID = strings.TrimSpace(d.ID)
	d.Name = strings.TrimSpace(d.Name)
	if !validID.MatchString(d.ID) {
		return Added{}, errors.New("device ID: 1-64 letters, digits, '-', '_', '.' or ':', starting with a letter or digit")
	}
	if d.Customer == "" {
		return Added{}, errors.New("choose a customer")
	}
	if d.Years == 0 {
		d.Years = 5
	}
	if d.Name == "" {
		d.Name = d.ID
	}
	var live bool
	err := s.Pool.QueryRow(ctx, `SELECT decommissioned_at IS NULL FROM devices WHERE id=$1`, d.ID).Scan(&live)
	if err == nil && live {
		return Added{}, ErrExists
	}
	out := Added{ID: d.ID, Name: d.Name, Customer: d.Customer, Group: d.Group, Site: d.Site, Board: d.Board}
	if s.Licensing != nil && s.Licensing.Key != nil {
		iss, err := s.Licensing.Issue(ctx, d.Customer, d.Plan, d.ID, 1, d.Years, true, by)
		if err != nil {
			return Added{}, err
		}
		out.Token, out.TokenID, out.ExpiresAt = iss[0].Token, iss[0].TokenID, iss[0].ExpiresAt
	} else {
		out.Note = "This server does not issue tokens (TELORO_LICENSE_KEY is not set). Issue one with: teloro-license device -device " + d.ID + " -customer " + d.Customer
	}
	var exp any
	if !out.ExpiresAt.IsZero() {
		exp = out.ExpiresAt
	}
	_, err = s.Pool.Exec(ctx, `
INSERT INTO devices (id, customer, grp, name, site, board, activation_expires)
VALUES ($1,$2,$3,$4,$5,$6,$7)
ON CONFLICT (id) DO UPDATE SET customer=EXCLUDED.customer, grp=EXCLUDED.grp, name=EXCLUDED.name,
  site=EXCLUDED.site, board=EXCLUDED.board,
  activation_expires=COALESCE(EXCLUDED.activation_expires, devices.activation_expires),
  decommissioned_at=NULL, decommissioned_by=''`,
		d.ID, d.Customer, d.Group, d.Name, d.Site, d.Board, exp)
	if err != nil {
		return Added{}, fmt.Errorf("register device: %w", err)
	}
	return out, nil
}

// Remove decommissions a device: its activations are revoked and it leaves
// the fleet. customer limits the call to one customer's devices ("" = any).
// It returns the revoked token IDs.
func (s *Service) Remove(ctx context.Context, id, customer, by string) ([]string, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `UPDATE devices SET decommissioned_at=now(), decommissioned_by=$3
WHERE id=$1 AND ($2 = '' OR customer = $2) AND decommissioned_at IS NULL`, id, customer, by)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	rows, err := tx.Query(ctx, `UPDATE activations SET revoked_at=now(), revoked_by=$2
WHERE device_id=$1 AND revoked_at IS NULL RETURNING token_id`, id, by)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	if s.Licensing != nil {
		s.Licensing.MarkRevoked(ids...)
	}
	return ids, nil
}
