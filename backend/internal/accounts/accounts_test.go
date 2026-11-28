package accounts

import (
	"context"
	"os"
	"testing"

	"github.com/rzkhan8691/teloro/backend/internal/pgstore"
)

func setup(t *testing.T) *Service {
	url := os.Getenv("TELORO_TEST_DB")
	if url == "" {
		t.Skip("TELORO_TEST_DB not set")
	}
	HashIterations = 1000 // keep tests fast; production uses 600k
	ctx := context.Background()
	db, err := pgstore.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	db.Pool.Exec(ctx, `TRUNCATE sessions, users, customers, audit_log CASCADE`)
	return &Service{Pool: db.Pool}
}

func TestPasswordHash(t *testing.T) {
	h, err := HashPassword("correct horse battery")
	if err != nil || !CheckPassword(h, "correct horse battery") || CheckPassword(h, "wrong password!") || CheckPassword("garbage", "x") {
		t.Fatal("password hashing broken")
	}
	h2, _ := HashPassword("correct horse battery")
	if h == h2 {
		t.Fatal("no salt")
	}
}

func TestRoles(t *testing.T) {
	if !Admin.AtLeast(Operator) || Viewer.AtLeast(Operator) || !Operator.AtLeast(Viewer) || Role("root").AtLeast(Viewer) {
		t.Fatal("role ordering")
	}
}

func TestAccountsAndSessions(t *testing.T) {
	s := setup(t)
	ctx := context.Background()
	created, err := s.EnsureAdmin(ctx, "ops@teloro.io", "very-secret-pass")
	if err != nil || !created {
		t.Fatal(err)
	}
	if again, _ := s.EnsureAdmin(ctx, "x@y.z", "very-secret-pass"); again {
		t.Fatal("second bootstrap admin created")
	}
	if _, err := s.CreateCustomer(ctx, Customer{ID: "Acme Water", Name: "Acme"}); err == nil {
		t.Fatal("bad customer id accepted")
	}
	if _, err := s.CreateCustomer(ctx, Customer{ID: "acme", Name: "Acme Water"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateCustomer(ctx, Customer{ID: "acme", Name: "dup"}); err != ErrExists {
		t.Fatalf("dup customer: %v", err)
	}
	if _, err := s.CreateUser(ctx, User{Email: "ana@acme.com", Role: Viewer, Customer: "nope"}, "long-enough-pw"); err == nil {
		t.Fatal("user for unknown customer")
	}
	if _, err := s.CreateUser(ctx, User{Email: "ana@acme.com", Role: Viewer, Customer: "acme"}, "short"); err != ErrWeakPass {
		t.Fatal("weak password accepted")
	}
	u, err := s.CreateUser(ctx, User{Email: "Ana@Acme.com", Name: "Ana", Role: Operator, Customer: "acme"}, "long-enough-pw")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateUser(ctx, User{Email: "ana@acme.com", Role: Viewer, Customer: "acme"}, "long-enough-pw"); err != ErrExists {
		t.Fatal("duplicate email (case-insensitive) accepted")
	}
	if _, _, err := s.Login(ctx, "ana@acme.com", "wrong-password"); err != ErrBadLogin {
		t.Fatal("wrong password accepted")
	}
	if _, _, err := s.Login(ctx, "nobody@acme.com", "long-enough-pw"); err != ErrBadLogin {
		t.Fatal("unknown user accepted")
	}
	tok, lu, err := s.Login(ctx, "ANA@acme.com", "long-enough-pw")
	if err != nil || lu.ID != u.ID || lu.Customer != "acme" {
		t.Fatal(err)
	}
	if su, err := s.Session(ctx, tok); err != nil || su.Role != Operator {
		t.Fatal("session", err)
	}
	// Suspending the customer ends its sessions and blocks sign-in.
	s.SetCustomerStatus(ctx, "acme", "suspended")
	if _, err := s.Session(ctx, tok); err == nil {
		t.Fatal("session survived suspension")
	}
	if _, _, err := s.Login(ctx, "ana@acme.com", "long-enough-pw"); err != ErrBadLogin {
		t.Fatal("suspended customer signed in")
	}
	s.SetCustomerStatus(ctx, "acme", "active")
	tok, _, _ = s.Login(ctx, "ana@acme.com", "long-enough-pw")
	if err := s.Update(ctx, u.ID, Viewer, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Session(ctx, tok); err == nil {
		t.Fatal("disabled user still signed in")
	}
	admins, _ := s.Users(ctx, "")
	if err := s.Update(ctx, admins[0].ID, Viewer, false); err != ErrLastAdmin {
		t.Fatalf("last admin demoted: %v", err)
	}
	if all, _ := s.Users(ctx, "*"); len(all) != 2 {
		t.Fatalf("%d users", len(all))
	}
	cs, _ := s.Customers(ctx)
	if len(cs) != 1 || cs[0].Users != 1 {
		t.Fatalf("customers %+v", cs)
	}
	s.Audit(ctx, "ops@teloro.io", "acme", "user.create", u.ID)
	if a, _ := s.AuditLog(ctx, "acme", 10); len(a) != 1 {
		t.Fatal("audit")
	}
}
