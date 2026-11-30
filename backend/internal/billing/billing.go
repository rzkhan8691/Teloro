// Package billing implements Teloro's commercial model:
//
//   - a prepaid activation per device, valid 5 years (charged once, on the
//     invoice for the term in which the device was activated), and
//   - a yearly platform subscription per active device.
//
// Invoices are generated per customer per yearly term and move
// draft -> issued -> paid (or void). Card/bank collection is left to a
// payment provider; this package produces the amounts and the records.
package billing

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Plan is a price list entry. Prices are placeholders to be set by Teloro.
type Plan struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	DeviceYearCents int64  `json:"deviceYearCents"`
	ActivationCents int64  `json:"activationCents"`
	Features        string `json:"features"`
}

var Plans = []Plan{
	{"starter", "Starter", 1800, 3900, "Telemetry, alerts, webhooks, 1-year data retention"},
	{"professional", "Professional", 3000, 3900, "Starter + InfluxDB links, OTA campaigns, 3-year retention"},
	{"enterprise", "Enterprise", 4800, 2900, "Professional + SSO, on-prem option, 24/7 support"},
}

func PlanByID(id string) (Plan, bool) {
	for _, p := range Plans {
		if p.ID == id {
			return p, true
		}
	}
	return Plan{}, false
}

type Subscription struct {
	Customer        string    `json:"customer"`
	Plan            string    `json:"plan"`
	Currency        string    `json:"currency"`
	DeviceYearCents int64     `json:"deviceYearCents"`
	ActivationCents int64     `json:"activationCents"`
	PeriodStart     time.Time `json:"periodStart"` // current term start
	PeriodEnd       time.Time `json:"periodEnd"`
	Status          string    `json:"status"`
	ActiveDevices   int       `json:"activeDevices"`
	NewActivations  int       `json:"newActivations"` // in the current term
	EstimateCents   int64     `json:"estimateCents"`
}

type Line struct {
	Description string `json:"description"`
	Quantity    int    `json:"quantity"`
	UnitCents   int64  `json:"unitCents"`
	AmountCents int64  `json:"amountCents"`
}

type Invoice struct {
	ID          string     `json:"id"`
	Number      string     `json:"number"`
	Customer    string     `json:"customer"`
	PeriodStart time.Time  `json:"periodStart"`
	PeriodEnd   time.Time  `json:"periodEnd"`
	Currency    string     `json:"currency"`
	Lines       []Line     `json:"lines"`
	TotalCents  int64      `json:"totalCents"`
	Status      string     `json:"status"`
	CreatedAt   time.Time  `json:"createdAt"`
	IssuedAt    *time.Time `json:"issuedAt,omitempty"`
	DueAt       *time.Time `json:"dueAt,omitempty"`
	PaidAt      *time.Time `json:"paidAt,omitempty"`
}

var (
	ErrNoSubscription = errors.New("customer has no subscription")
	ErrNotFound       = errors.New("invoice not found")
	ErrDuplicate      = errors.New("an invoice for this term already exists (void it first)")
)

type Service struct {
	Pool *pgxpool.Pool
	Now  func() time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// term returns the yearly term containing t for an anniversary date.
func term(anniv, t time.Time) (time.Time, time.Time) {
	start := anniv
	for !start.AddDate(1, 0, 0).After(t) {
		start = start.AddDate(1, 0, 0)
	}
	for start.After(t) {
		start = start.AddDate(-1, 0, 0)
	}
	return start, start.AddDate(1, 0, 0)
}

// Subscribe creates or changes a customer's subscription. Zero prices take
// the plan's list price.
func (s *Service) Subscribe(ctx context.Context, sub Subscription) (Subscription, error) {
	p, ok := PlanByID(sub.Plan)
	if !ok {
		return sub, errors.New("unknown plan")
	}
	if sub.Currency == "" {
		sub.Currency = "USD"
	}
	if sub.DeviceYearCents == 0 {
		sub.DeviceYearCents = p.DeviceYearCents
	}
	if sub.ActivationCents == 0 {
		sub.ActivationCents = p.ActivationCents
	}
	if sub.DeviceYearCents < 0 || sub.ActivationCents < 0 {
		return sub, errors.New("prices cannot be negative")
	}
	if sub.PeriodStart.IsZero() {
		n := s.now().UTC()
		sub.PeriodStart = time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, time.UTC)
	}
	if sub.Status == "" {
		sub.Status = "active"
	}
	_, err := s.Pool.Exec(ctx, `INSERT INTO subscriptions (customer, plan, currency, device_year_cents, activation_cents, period_start, status)
VALUES ($1,$2,$3,$4,$5,$6,$7)
ON CONFLICT (customer) DO UPDATE SET plan=EXCLUDED.plan, currency=EXCLUDED.currency, device_year_cents=EXCLUDED.device_year_cents,
  activation_cents=EXCLUDED.activation_cents, period_start=EXCLUDED.period_start, status=EXCLUDED.status, updated_at=now()`,
		sub.Customer, sub.Plan, sub.Currency, sub.DeviceYearCents, sub.ActivationCents, sub.PeriodStart, sub.Status)
	if err != nil {
		return sub, err
	}
	return s.Subscription(ctx, sub.Customer)
}

// Subscription returns a customer's subscription with live usage for the current term.
func (s *Service) Subscription(ctx context.Context, customer string) (Subscription, error) {
	var sub Subscription
	var anniv time.Time
	err := s.Pool.QueryRow(ctx, `SELECT customer, plan, currency, device_year_cents, activation_cents, period_start, status
FROM subscriptions WHERE customer=$1`, customer).Scan(&sub.Customer, &sub.Plan, &sub.Currency, &sub.DeviceYearCents,
		&sub.ActivationCents, &anniv, &sub.Status)
	if errors.Is(err, pgx.ErrNoRows) {
		return sub, ErrNoSubscription
	}
	if err != nil {
		return sub, err
	}
	sub.PeriodStart, sub.PeriodEnd = term(anniv, s.now())
	if err := s.usage(ctx, customer, sub.PeriodStart, sub.PeriodEnd, &sub.ActiveDevices, &sub.NewActivations); err != nil {
		return sub, err
	}
	sub.EstimateCents = int64(sub.ActiveDevices)*sub.DeviceYearCents + int64(sub.NewActivations)*sub.ActivationCents
	return sub, nil
}

// usage: devices with a valid activation at term start or activated during
// the term (billable for the year), and activations issued in the term.
func (s *Service) usage(ctx context.Context, customer string, from, to time.Time, active, activated *int) error {
	if err := s.Pool.QueryRow(ctx, `SELECT count(DISTINCT device_id) FROM activations
WHERE customer=$1 AND revoked_at IS NULL AND issued_at < $3 AND expires_at > $2`, customer, from, to).Scan(active); err != nil {
		return err
	}
	return s.Pool.QueryRow(ctx, `SELECT count(*) FROM activations
WHERE customer=$1 AND issued_at >= $2 AND issued_at < $3`, customer, from, to).Scan(activated)
}

func isUnique(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505"
}

// Generate creates the draft invoice for the customer's current term.
func (s *Service) Generate(ctx context.Context, customer string) (Invoice, error) {
	sub, err := s.Subscription(ctx, customer)
	if err != nil {
		return Invoice{}, err
	}
	if sub.Status != "active" {
		return Invoice{}, errors.New("subscription is cancelled")
	}
	p, _ := PlanByID(sub.Plan)
	inv := Invoice{Customer: customer, PeriodStart: sub.PeriodStart, PeriodEnd: sub.PeriodEnd, Currency: sub.Currency, Status: "draft"}
	add := func(desc string, q int, unit int64) {
		if q > 0 {
			inv.Lines = append(inv.Lines, Line{desc, q, unit, int64(q) * unit})
			inv.TotalCents += int64(q) * unit
		}
	}
	add(fmt.Sprintf("%s platform subscription, %s to %s, per active device", p.Name,
		sub.PeriodStart.Format("2 Jan 2006"), sub.PeriodEnd.AddDate(0, 0, -1).Format("2 Jan 2006")), sub.ActiveDevices, sub.DeviceYearCents)
	add("Device activation, prepaid 5 years", sub.NewActivations, sub.ActivationCents)
	if inv.Lines == nil {
		inv.Lines = []Line{}
	}
	b := make([]byte, 6)
	rand.Read(b)
	inv.ID = "inv-" + hex.EncodeToString(b)
	lines, _ := json.Marshal(inv.Lines)
	err = s.Pool.QueryRow(ctx, `INSERT INTO invoices (id, number, customer, period_start, period_end, currency, lines, total_cents)
VALUES ($1, 'TEL-' || to_char(now(),'YYYY') || '-' || nextval('invoice_number'), $2, $3, $4, $5, $6, $7)
RETURNING number, created_at`, inv.ID, customer, inv.PeriodStart, inv.PeriodEnd, inv.Currency, lines, inv.TotalCents).
		Scan(&inv.Number, &inv.CreatedAt)
	if isUnique(err) {
		return inv, ErrDuplicate
	}
	return inv, err
}

// Invoices lists invoices ("" = all customers), newest first.
func (s *Service) Invoices(ctx context.Context, customer string) ([]Invoice, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id, number, customer, period_start, period_end, currency, lines, total_cents, status,
  created_at, issued_at, due_at, paid_at FROM invoices WHERE $1 = '' OR customer = $1 ORDER BY created_at DESC`, customer)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Invoice, error) {
		var inv Invoice
		var lines []byte
		err := r.Scan(&inv.ID, &inv.Number, &inv.Customer, &inv.PeriodStart, &inv.PeriodEnd, &inv.Currency, &lines,
			&inv.TotalCents, &inv.Status, &inv.CreatedAt, &inv.IssuedAt, &inv.DueAt, &inv.PaidAt)
		json.Unmarshal(lines, &inv.Lines)
		return inv, err
	})
	if out == nil {
		out = []Invoice{}
	}
	return out, err
}

// Invoice returns one invoice's customer and status (for access checks).
func (s *Service) InvoiceCustomer(ctx context.Context, id string) (string, error) {
	var c string
	err := s.Pool.QueryRow(ctx, `SELECT customer FROM invoices WHERE id=$1`, id).Scan(&c)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return c, err
}

// Transition moves an invoice: issue (draft->issued, due in 30 days),
// paid (issued->paid), void (draft|issued->void).
func (s *Service) Transition(ctx context.Context, id, action string) error {
	var q string
	switch action {
	case "issue":
		q = `UPDATE invoices SET status='issued', issued_at=now(), due_at=now() + interval '30 days' WHERE id=$1 AND status='draft'`
	case "paid":
		q = `UPDATE invoices SET status='paid', paid_at=now() WHERE id=$1 AND status='issued'`
	case "void":
		q = `UPDATE invoices SET status='void' WHERE id=$1 AND status IN ('draft','issued')`
	default:
		return errors.New("action must be issue, paid or void")
	}
	tag, err := s.Pool.Exec(ctx, q, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("invoice cannot be marked %s from its current status", action)
	}
	return nil
}
