package billing

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"testing"
	"time"

	"github.com/rzkhan8691/teloro/backend/internal/license"
	"github.com/rzkhan8691/teloro/backend/internal/licensing"
	"github.com/rzkhan8691/teloro/backend/internal/pgstore"
)

func TestTerm(t *testing.T) {
	anniv := time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC)
	s, e := term(anniv, time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC))
	if !s.Equal(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)) || !e.Equal(time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatal(s, e)
	}
}

func TestLicensingAndInvoices(t *testing.T) {
	url := os.Getenv("TELORO_TEST_DB")
	if url == "" {
		t.Skip("TELORO_TEST_DB not set")
	}
	ctx := context.Background()
	db, err := pgstore.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.Pool.Exec(ctx, `TRUNCATE activations, subscriptions, invoices, devices CASCADE`)

	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	lic := &licensing.Service{Pool: db.Pool, Key: priv}
	issued, err := lic.Issue(ctx, "acme", "professional", "PUMP", 3, 5, false, "ops")
	if err != nil {
		t.Fatal(err)
	}
	if issued[2].DeviceID != "PUMP-0003" {
		t.Fatalf("ids %s", issued[2].DeviceID)
	}
	c, err := license.Verify(pub, issued[0].Token, time.Now(), 0)
	if err != nil || c.Subject != "PUMP-0001" || c.Customer != "acme" || c.ExpiresAt.Year() != time.Now().Year()+5 {
		t.Fatalf("token %+v %v", c, err)
	}
	more, _ := lic.Issue(ctx, "acme", "professional", "PUMP", 2, 5, false, "ops")
	if more[0].DeviceID != "PUMP-0004" {
		t.Fatalf("numbering continued at %s", more[0].DeviceID)
	}
	lic.Issue(ctx, "other", "starter", "X", 1, 5, false, "ops")
	if err := lic.Revoke(ctx, issued[1].TokenID, "other", "x"); err == nil {
		t.Fatal("revoked another customer's activation")
	}
	if err := lic.Revoke(ctx, issued[1].TokenID, "acme", "ana"); err != nil {
		t.Fatal(err)
	}
	fresh := &licensing.Service{Pool: db.Pool}
	fresh.Refresh(ctx)
	if !fresh.Revoked(issued[1].TokenID) || fresh.Revoked(issued[0].TokenID) {
		t.Fatal("revocation list")
	}
	list, sum, _ := lic.List(ctx, "acme", 100)
	if len(list) != 5 || sum.Active != 4 || sum.Revoked != 1 {
		t.Fatalf("list %d %+v", len(list), sum)
	}
	if _, err := fresh.Issue(ctx, "acme", "", "Y", 1, 5, false, "x"); err == nil {
		t.Fatal("issued without a key")
	}

	b := &Service{Pool: db.Pool}
	if _, err := b.Generate(ctx, "acme"); err != ErrNoSubscription {
		t.Fatal("invoice without subscription")
	}
	sub, err := b.Subscribe(ctx, Subscription{Customer: "acme", Plan: "professional"})
	if err != nil {
		t.Fatal(err)
	}
	// 4 active devices (1 revoked), 5 activations issued this term.
	if sub.ActiveDevices != 4 || sub.NewActivations != 5 || sub.EstimateCents != 4*3000+5*3900 {
		t.Fatalf("subscription %+v", sub)
	}
	inv, err := b.Generate(ctx, "acme")
	if err != nil || inv.TotalCents != sub.EstimateCents || len(inv.Lines) != 2 || inv.Number == "" {
		t.Fatalf("invoice %+v %v", inv, err)
	}
	if _, err := b.Generate(ctx, "acme"); err != ErrDuplicate {
		t.Fatal("second invoice for the same term")
	}
	if err := b.Transition(ctx, inv.ID, "paid"); err == nil {
		t.Fatal("draft marked paid")
	}
	b.Transition(ctx, inv.ID, "issue")
	if err := b.Transition(ctx, inv.ID, "paid"); err != nil {
		t.Fatal(err)
	}
	all, _ := b.Invoices(ctx, "acme")
	if len(all) != 1 || all[0].Status != "paid" || all[0].DueAt == nil || all[0].Lines[0].Quantity != 4 {
		t.Fatalf("invoices %+v", all)
	}
}
