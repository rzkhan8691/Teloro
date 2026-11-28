package live

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/rzkhan8691/teloro/backend/internal/fleet"
	"github.com/rzkhan8691/teloro/backend/internal/pgstore"
	"github.com/rzkhan8691/teloro/backend/internal/telemetry"
)

func TestHydrateAfterRestart(t *testing.T) {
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
	db.Pool.Exec(ctx, `TRUNCATE batches, readings, latest, events, campaign_devices, campaigns, devices`)
	exp := time.Now().AddDate(5, 0, 0).UTC().Truncate(time.Second)
	db.UpsertDevice(ctx, pgstore.Device{ID: "pump-1", Customer: "acme", ActivationExpires: exp})
	v := 3.5
	now := time.Now().UTC().Truncate(time.Millisecond)
	db.StoreBatch(ctx, telemetry.Batch{DeviceID: "pump-1", Seq: 1, Samples: []telemetry.Sample{{Name: "flow", Num: &v, Time: now}}})

	// A fresh process: the console view is rebuilt from the database.
	b := New(fleet.NewStore(), db)
	if err := b.Hydrate(ctx); err != nil {
		t.Fatal(err)
	}
	d, ok := b.Fleet.Device("pump-1")
	if !ok || d.Customer != "acme" || !d.Online || *d.Vars["flow"].Num != 3.5 || !d.ActivationExpires.Equal(exp) {
		t.Fatalf("device %+v", d)
	}
	pts, err := b.History(ctx, "pump-1", "flow")
	if err != nil || len(pts) != 1 || pts[0].V != 3.5 {
		t.Fatalf("history %v %v", pts, err)
	}
	b.Disconnected("pump-1")
	if d, _ := b.Fleet.Device("pump-1"); d.Online {
		t.Fatal("still online after disconnect")
	}
	if ev, _ := db.RecentEvents(ctx, 5); len(ev) != 1 || ev[0].Name != "device.offline" {
		t.Fatalf("events %v", ev)
	}
}
