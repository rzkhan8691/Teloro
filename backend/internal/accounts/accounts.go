// Package accounts holds customer accounts, console users, roles and
// sign-in sessions.
//
// Users belong either to a customer (and only ever see that customer's
// devices, data and settings) or to the Teloro platform team (customer "").
// Roles, lowest to highest:
//
//	viewer    read-only
//	operator  + device functions, alert rules and acknowledgements, OTA
//	admin     + integrations, users, billing
//
// Platform admins also manage customers, activations and invoices.
package accounts

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Role string

const (
	Viewer   Role = "viewer"
	Operator Role = "operator"
	Admin    Role = "admin"
)

func (r Role) rank() int {
	switch r {
	case Admin:
		return 3
	case Operator:
		return 2
	case Viewer:
		return 1
	}
	return 0
}

// AtLeast reports whether r includes the permissions of min.
func (r Role) AtLeast(min Role) bool { return r.rank() >= min.rank() && r.rank() > 0 }

type Customer struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Contact   string    `json:"contact"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"createdAt"`
	Users     int       `json:"users"`
	Devices   int       `json:"devices"`
}

type User struct {
	ID        string     `json:"id"`
	Email     string     `json:"email"`
	Name      string     `json:"name"`
	Role      Role       `json:"role"`
	Customer  string     `json:"customer"`
	Disabled  bool       `json:"disabled"`
	CreatedAt time.Time  `json:"createdAt"`
	LastLogin *time.Time `json:"lastLogin,omitempty"`
}

// Platform reports whether the user is on the Teloro platform team.
func (u User) Platform() bool { return u.Customer == "" }

var (
	ErrNotFound    = errors.New("not found")
	ErrBadLogin    = errors.New("wrong email or password")
	ErrExists      = errors.New("already exists")
	ErrWeakPass    = errors.New("password must be at least 10 characters")
	ErrLastAdmin   = errors.New("cannot remove the last platform admin")
	SessionTTL     = 12 * time.Hour
	HashIterations = 600_000 // OWASP 2023 guidance for PBKDF2-HMAC-SHA256
)

type Service struct {
	Pool *pgxpool.Pool
}

// ---- passwords ----

// HashPassword returns "pbkdf2-sha256$iter$salt$hash".
func HashPassword(pw string) (string, error) {
	salt := make([]byte, 16)
	rand.Read(salt)
	key, err := pbkdf2.Key(sha256.New, pw, salt, HashIterations, 32)
	if err != nil {
		return "", err
	}
	enc := base64.RawStdEncoding
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", HashIterations, enc.EncodeToString(salt), enc.EncodeToString(key)), nil
}

// CheckPassword compares in constant time.
func CheckPassword(stored, pw string) bool {
	p := strings.Split(stored, "$")
	if len(p) != 4 || p[0] != "pbkdf2-sha256" {
		return false
	}
	iter, err := strconv.Atoi(p[1])
	if err != nil || iter < 1 {
		return false
	}
	enc := base64.RawStdEncoding
	salt, err1 := enc.DecodeString(p[2])
	want, err2 := enc.DecodeString(p[3])
	if err1 != nil || err2 != nil {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, pw, salt, iter, len(want))
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1
}

// A fixed hash so that unknown emails take as long as wrong passwords.
var dummyHash, _ = HashPassword("teloro-dummy-password")

// ---- customers ----

var slug = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,39}$`)

func (s *Service) CreateCustomer(ctx context.Context, c Customer) (Customer, error) {
	c.ID = strings.ToLower(strings.TrimSpace(c.ID))
	c.Name = strings.TrimSpace(c.Name)
	if !slug.MatchString(c.ID) {
		return c, errors.New("customer ID must be 2-40 lowercase letters, digits or dashes (it must match the ID in device activations)")
	}
	if c.Name == "" {
		return c, errors.New("name is required")
	}
	err := s.Pool.QueryRow(ctx, `INSERT INTO customers (id, name, contact) VALUES ($1,$2,$3) RETURNING status, created_at`,
		c.ID, c.Name, c.Contact).Scan(&c.Status, &c.CreatedAt)
	if isUnique(err) {
		return c, ErrExists
	}
	return c, err
}

func (s *Service) Customers(ctx context.Context) ([]Customer, error) {
	rows, err := s.Pool.Query(ctx, `SELECT c.id, c.name, c.contact, c.status, c.created_at,
  (SELECT count(*) FROM users u WHERE u.customer = c.id),
  (SELECT count(*) FROM devices d WHERE d.customer = c.id)
FROM customers c ORDER BY c.name`)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Customer, error) {
		var c Customer
		err := r.Scan(&c.ID, &c.Name, &c.Contact, &c.Status, &c.CreatedAt, &c.Users, &c.Devices)
		return c, err
	})
	if out == nil {
		out = []Customer{}
	}
	return out, err
}

func (s *Service) Customer(ctx context.Context, id string) (Customer, error) {
	var c Customer
	err := s.Pool.QueryRow(ctx, `SELECT id, name, contact, status, created_at FROM customers WHERE id=$1`, id).
		Scan(&c.ID, &c.Name, &c.Contact, &c.Status, &c.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

// SetCustomerStatus suspends or reactivates a customer. Suspended customers'
// users cannot sign in (their devices keep reporting; data is not lost).
func (s *Service) SetCustomerStatus(ctx context.Context, id, status string) error {
	if status != "active" && status != "suspended" {
		return errors.New("status must be active or suspended")
	}
	tag, err := s.Pool.Exec(ctx, `UPDATE customers SET status=$2 WHERE id=$1`, id, status)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if err == nil && status == "suspended" {
		_, err = s.Pool.Exec(ctx, `DELETE FROM sessions WHERE user_id IN (SELECT id FROM users WHERE customer=$1)`, id)
	}
	return err
}

// ---- users ----

func isUnique(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505"
}

func validRole(r Role) bool { return r == Admin || r == Operator || r == Viewer }

// CreateUser adds a user with an initial password.
func (s *Service) CreateUser(ctx context.Context, u User, password string) (User, error) {
	u.Email = strings.ToLower(strings.TrimSpace(u.Email))
	if _, err := mail.ParseAddress(u.Email); err != nil || !strings.Contains(u.Email, "@") {
		return u, errors.New("a valid email is required")
	}
	if !validRole(u.Role) {
		return u, errors.New("role must be admin, operator or viewer")
	}
	if len(password) < 10 {
		return u, ErrWeakPass
	}
	if u.Customer != "" {
		if _, err := s.Customer(ctx, u.Customer); err != nil {
			return u, fmt.Errorf("customer %q: %w", u.Customer, err)
		}
	}
	h, err := HashPassword(password)
	if err != nil {
		return u, err
	}
	b := make([]byte, 6)
	rand.Read(b)
	u.ID = "usr-" + hex.EncodeToString(b)
	err = s.Pool.QueryRow(ctx, `INSERT INTO users (id, email, name, password_hash, role, customer) VALUES ($1,$2,$3,$4,$5,$6) RETURNING created_at`,
		u.ID, u.Email, u.Name, h, u.Role, u.Customer).Scan(&u.CreatedAt)
	if isUnique(err) {
		return u, ErrExists
	}
	return u, err
}

const userCols = `id, email, name, role, customer, disabled, created_at, last_login`

func scanUser(r pgx.Row) (User, error) {
	var u User
	err := r.Scan(&u.ID, &u.Email, &u.Name, &u.Role, &u.Customer, &u.Disabled, &u.CreatedAt, &u.LastLogin)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, ErrNotFound
	}
	return u, err
}

// Users lists users; customer "*" lists everyone.
func (s *Service) Users(ctx context.Context, customer string) ([]User, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+userCols+` FROM users WHERE $1 = '*' OR customer = $1 ORDER BY customer, email`, customer)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (User, error) { return scanUser(r) })
	if out == nil {
		out = []User{}
	}
	return out, err
}

func (s *Service) User(ctx context.Context, id string) (User, error) {
	return scanUser(s.Pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE id=$1`, id))
}

// Update changes a user's role or disabled flag. It refuses to leave the
// platform without an enabled admin.
func (s *Service) Update(ctx context.Context, id string, role Role, disabled bool) error {
	if !validRole(role) {
		return errors.New("role must be admin, operator or viewer")
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `UPDATE users SET role=$2, disabled=$3 WHERE id=$1`, id, role, disabled)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	var admins int
	tx.QueryRow(ctx, `SELECT count(*) FROM users WHERE customer='' AND role='admin' AND NOT disabled`).Scan(&admins)
	if admins == 0 {
		return ErrLastAdmin
	}
	if disabled {
		if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id=$1`, id); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *Service) SetPassword(ctx context.Context, id, password string) error {
	if len(password) < 10 {
		return ErrWeakPass
	}
	h, err := HashPassword(password)
	if err != nil {
		return err
	}
	tag, err := s.Pool.Exec(ctx, `UPDATE users SET password_hash=$2 WHERE id=$1`, id, h)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if err == nil {
		_, err = s.Pool.Exec(ctx, `DELETE FROM sessions WHERE user_id=$1`, id)
	}
	return err
}

// EnsureAdmin creates the first platform admin if there are no users yet.
func (s *Service) EnsureAdmin(ctx context.Context, email, password string) (bool, error) {
	var n int
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n); err != nil {
		return false, err
	}
	if n > 0 {
		return false, nil
	}
	_, err := s.CreateUser(ctx, User{Email: email, Name: "Platform admin", Role: Admin}, password)
	return err == nil, err
}

// ---- sessions ----

func hashToken(tok string) []byte {
	h := sha256.Sum256([]byte(tok))
	return h[:]
}

// Login checks credentials and returns a new session token.
func (s *Service) Login(ctx context.Context, email, password string) (string, User, error) {
	var u User
	var hash, cstatus string
	err := s.Pool.QueryRow(ctx, `SELECT u.id, u.email, u.name, u.role, u.customer, u.disabled, u.created_at, u.last_login,
  u.password_hash, COALESCE(c.status, 'active')
FROM users u LEFT JOIN customers c ON c.id = u.customer WHERE lower(u.email) = lower($1)`, strings.TrimSpace(email)).
		Scan(&u.ID, &u.Email, &u.Name, &u.Role, &u.Customer, &u.Disabled, &u.CreatedAt, &u.LastLogin, &hash, &cstatus)
	if errors.Is(err, pgx.ErrNoRows) {
		CheckPassword(dummyHash, password)
		return "", u, ErrBadLogin
	}
	if err != nil {
		return "", u, err
	}
	if !CheckPassword(hash, password) || u.Disabled || cstatus != "active" {
		return "", u, ErrBadLogin
	}
	b := make([]byte, 32)
	rand.Read(b)
	tok := base64.RawURLEncoding.EncodeToString(b)
	if _, err := s.Pool.Exec(ctx, `INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1,$2,$3)`,
		hashToken(tok), u.ID, time.Now().Add(SessionTTL)); err != nil {
		return "", u, err
	}
	s.Pool.Exec(ctx, `UPDATE users SET last_login=now() WHERE id=$1`, u.ID)
	s.Pool.Exec(ctx, `DELETE FROM sessions WHERE expires_at < now()`)
	return tok, u, nil
}

// Session resolves a session token to its user.
func (s *Service) Session(ctx context.Context, tok string) (User, error) {
	if tok == "" {
		return User{}, ErrNotFound
	}
	return scanUser(s.Pool.QueryRow(ctx, `SELECT u.id, u.email, u.name, u.role, u.customer, u.disabled, u.created_at, u.last_login
FROM sessions s JOIN users u ON u.id = s.user_id LEFT JOIN customers c ON c.id = u.customer
WHERE s.token_hash = $1 AND s.expires_at > now() AND NOT u.disabled AND COALESCE(c.status,'active') = 'active'`, hashToken(tok)))
}

func (s *Service) Logout(ctx context.Context, tok string) {
	s.Pool.Exec(ctx, `DELETE FROM sessions WHERE token_hash=$1`, hashToken(tok))
}

// ---- audit ----

type AuditEntry struct {
	At       time.Time `json:"at"`
	Actor    string    `json:"actor"`
	Customer string    `json:"customer"`
	Action   string    `json:"action"`
	Target   string    `json:"target"`
}

func (s *Service) Audit(ctx context.Context, actor, customer, action, target string) {
	s.Pool.Exec(ctx, `INSERT INTO audit_log (actor, customer, action, target) VALUES ($1,$2,$3,$4)`, actor, customer, action, target)
}

func (s *Service) AuditLog(ctx context.Context, customer string, limit int) ([]AuditEntry, error) {
	rows, err := s.Pool.Query(ctx, `SELECT at, actor, customer, action, target FROM audit_log
WHERE $1 = '' OR customer = $1 ORDER BY at DESC LIMIT $2`, customer, limit)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (AuditEntry, error) {
		var a AuditEntry
		err := r.Scan(&a.At, &a.Actor, &a.Customer, &a.Action, &a.Target)
		return a, err
	})
	if out == nil {
		out = []AuditEntry{}
	}
	return out, err
}
