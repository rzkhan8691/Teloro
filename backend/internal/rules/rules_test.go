package rules

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/rzkhan8691/teloro/backend/internal/integrations"
	"github.com/rzkhan8691/teloro/backend/internal/pgstore"
	"github.com/rzkhan8691/teloro/backend/internal/telemetry"
)

type sink struct {
	mu  sync.Mutex
	evs []integrations.Event
}

func (s *sink) emit(_ context.Context, e integrations.Event) {
	s.mu.Lock()
	s.evs = append(s.evs, e)
	s.mu.Unlock()
}

func setup(t *testing.T) (*Engine, *sink) {
	url := os.Getenv("TELORO_TEST_DB")
	if url == "" {
		t.Skip("TELORO_TEST_DB not set")
	}
	ctx := context.Background()
	db, err := pgstore.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	db.Pool.Exec(ctx, `TRUNCATE alerts, rules CASCADE`)
	s := &sink{}
	e := New(db.Pool, s.emit)
	if err := e.Load(ctx); err != nil {
		t.Fatal(err)
	}
	return e, s
}

func sample(dev string, at time.Time, v float64) telemetry.Batch {
	return telemetry.Batch{DeviceID: dev, Samples: []telemetry.Sample{{Name: "temperature", Num: &v, Time: at}}}
}

func TestThresholdWithDuration(t *testing.T) {
	e, s := setup(t)
	ctx := context.Background()
	r, err := e.Create(ctx, Rule{Name: "Hot pump", Kind: "threshold", Variable: "temperature", Op: ">", Threshold: 30,
		ForSeconds: 60, Devices: "pump-*", Customer: "acme", Severity: "critical"})
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	e.Observe(ctx, sample("pump-1", t0, 35), "acme")
	e.Observe(ctx, sample("pump-1", t0.Add(30*time.Second), 36), "acme")
	if len(s.evs) != 0 {
		t.Fatal("fired before the duration elapsed")
	}
	e.Observe(ctx, sample("pump-1", t0.Add(61*time.Second), 37), "acme")
	e.Observe(ctx, sample("pump-1", t0.Add(70*time.Second), 38), "acme")  // still firing: no second alert
	e.Observe(ctx, sample("valve-1", t0.Add(70*time.Second), 99), "acme") // not matched by "pump-*"
	e.Observe(ctx, sample("pump-9", t0.Add(70*time.Second), 99), "other") // other customer
	if len(s.evs) != 1 || s.evs[0].Name != "alert.fired" || s.evs[0].Level != "error" {
		t.Fatalf("events %+v", s.evs)
	}
	al, _ := e.Alerts(ctx, "acme", "firing", 10)
	if len(al) != 1 || al[0].DeviceID != "pump-1" || *al[0].Value != 37 || al[0].RuleName != "Hot pump" {
		t.Fatalf("alerts %+v", al)
	}
	if rs, _ := e.Rules(ctx, "acme"); rs[0].Firing != 1 {
		t.Fatalf("firing count %d", rs[0].Firing)
	}
	// Restart: the open alert is reloaded, so it is not fired twice.
	e2 := New(e.Pool, s.emit)
	e2.Load(ctx)
	e2.Observe(ctx, sample("pump-1", t0.Add(200*time.Second), 40), "acme")
	if len(s.evs) != 1 {
		t.Fatal("re-fired after restart")
	}
	if err := e2.Ack(ctx, al[0].ID, "ana@acme"); err != nil {
		t.Fatal(err)
	}
	e2.Observe(ctx, sample("pump-1", t0.Add(210*time.Second), 25), "acme")
	if len(s.evs) != 2 || s.evs[1].Name != "alert.resolved" {
		t.Fatalf("events %+v", s.evs)
	}
	al, _ = e2.Alerts(ctx, "acme", "", 10)
	if al[0].State != "resolved" || al[0].AckedBy != "ana@acme" {
		t.Fatalf("alert %+v", al[0])
	}
	// Disabling a rule resolves its open alerts.
	e2.Observe(ctx, sample("pump-2", t0.Add(300*time.Second), 50), "acme")
	e2.Observe(ctx, sample("pump-2", t0.Add(400*time.Second), 50), "acme")
	e2.SetEnabled(ctx, r.ID, false)
	if fa, _ := e2.Alerts(ctx, "", "firing", 10); len(fa) != 0 {
		t.Fatal("alert still firing after disabling the rule")
	}
}

func TestOffline(t *testing.T) {
	e, s := setup(t)
	ctx := context.Background()
	now := time.Now()
	e.Now = func() time.Time { return now }
	if _, err := e.Create(ctx, Rule{Name: "Silent", Kind: "offline", ForSeconds: 300}); err != nil {
		t.Fatal(err)
	}
	devs := []DeviceState{{ID: "a", LastSeen: now.Add(-10 * time.Minute)}, {ID: "b", LastSeen: now.Add(-time.Minute)}}
	e.CheckOffline(ctx, devs)
	e.CheckOffline(ctx, devs)
	if len(s.evs) != 1 || s.evs[0].DeviceID != "a" {
		t.Fatalf("events %+v", s.evs)
	}
	devs[0].LastSeen = now
	e.CheckOffline(ctx, devs)
	if len(s.evs) != 2 || s.evs[1].Name != "alert.resolved" {
		t.Fatalf("events %+v", s.evs)
	}
}

func TestValidate(t *testing.T) {
	bad := []Rule{
		{Name: "x", Kind: "threshold", Op: ">"},
		{Name: "x", Kind: "threshold", Variable: "t", Op: "~"},
		{Name: "x", Kind: "offline", ForSeconds: 10},
		{Kind: "offline", ForSeconds: 100},
		{Name: "x", Kind: "threshold", Variable: "t", Op: ">", Severity: "huge"},
	}
	for _, r := range bad {
		if Validate(&r) == nil {
			t.Errorf("accepted %+v", r)
		}
	}
}
