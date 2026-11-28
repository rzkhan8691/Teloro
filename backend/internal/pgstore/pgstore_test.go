package pgstore

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/rzkhan8691/teloro/backend/internal/telemetry"
)

// Tests run against a real PostgreSQL when TELORO_TEST_DB is set, e.g.
// postgres://teloro@localhost:5432/teloro_test (CI provides one).
func open(t *testing.T) *Store {
	url := os.Getenv("TELORO_TEST_DB")
	if url == "" {
		t.Skip("TELORO_TEST_DB not set")
	}
	ctx := context.Background()
	s, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `TRUNCATE batches, readings, latest, events, campaign_devices, campaigns, devices`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func num(v float64) *float64 { return &v }

func batch(dev string, seq uint64, at time.Time) telemetry.Batch {
	return telemetry.Batch{DeviceID: dev, Seq: seq, Samples: []telemetry.Sample{
		{Name: "temperature", Num: num(20 + float64(seq)), Time: at},
		{Name: "flow", Num: num(1.5), Time: at},
	}}
}

func TestStoreBatchExactlyOnce(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	at := time.Now().UTC().Truncate(time.Second)
	// 20 devices x 10 batches, each sent 3 times concurrently (retries,
	// reconnects, two server instances).
	var wg sync.WaitGroup
	var mu sync.Mutex
	stored := 0
	for d := 0; d < 20; d++ {
		for seq := uint64(1); seq <= 10; seq++ {
			for r := 0; r < 3; r++ {
				wg.Add(1)
				go func(dev string, seq uint64) {
					defer wg.Done()
					dup, err := s.StoreBatch(ctx, batch(dev, seq, at.Add(time.Duration(seq)*time.Second)))
					if err != nil {
						t.Error(err)
						return
					}
					if !dup {
						mu.Lock()
						stored++
						mu.Unlock()
					}
				}(fmt.Sprintf("dev-%02d", d), seq)
			}
		}
	}
	wg.Wait()
	if stored != 200 {
		t.Fatalf("stored %d new batches, want 200", stored)
	}
	var readings int
	s.Pool.QueryRow(ctx, `SELECT count(*) FROM readings`).Scan(&readings)
	if readings != 400 {
		t.Fatalf("%d readings, want 400 (no duplicates)", readings)
	}
	lat, _ := s.LatestAll(ctx)
	for _, l := range lat {
		if l.Device == "dev-03" && l.Name == "temperature" && *l.Num != 30 {
			t.Fatalf("latest temperature %v, want 30 (newest sample wins)", *l.Num)
		}
	}
	pts, err := s.Series(ctx, "dev-03", "temperature", at.Add(-time.Hour), 5)
	if err != nil || len(pts) != 5 || pts[4].V != 30 {
		t.Fatalf("series %v %v", pts, err)
	}
	devs, _ := s.Devices(ctx)
	if len(devs) != 20 || devs[0].LastSeen == nil {
		t.Fatalf("devices %d", len(devs))
	}
}

func TestOldDataLandsInDefaultPartition(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	// A device that was offline for a year uploads its backlog.
	old := time.Now().AddDate(-1, 0, 0)
	if _, err := s.StoreBatch(ctx, batch("dev-old", 1, old)); err != nil {
		t.Fatal(err)
	}
	var n int
	s.Pool.QueryRow(ctx, `SELECT count(*) FROM readings WHERE device_id='dev-old'`).Scan(&n)
	if n != 2 {
		t.Fatalf("%d readings, want 2", n)
	}
}

func TestCampaignPersistence(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	if _, err := s.ActiveCampaign(ctx); err != ErrNoCampaign {
		t.Fatalf("err=%v, want ErrNoCampaign", err)
	}
	c := Campaign{ID: "c1", Version: "2.0.0", Plan: []byte(`{"CanaryPercent":5}`), Devices: []string{"a", "b"},
		Manifest: []byte(`{"version":"2.0.0"}`), Image: []byte{1, 2, 3}}
	if err := s.SaveCampaign(ctx, c); err != nil {
		t.Fatal(err)
	}
	s.SetCampaignStatus(ctx, "c1", "a", "downloading")
	s.SetCampaignStatus(ctx, "c1", "a", "installed")
	s.SetCampaignState(ctx, "c1", "paused")
	got, err := s.ActiveCampaign(ctx)
	if err != nil || got.Status["a"] != "installed" || got.State != "paused" || len(got.Image) != 3 || len(got.Devices) != 2 {
		t.Fatalf("got %+v %v", got, err)
	}
	c.ID = "c2"
	s.SaveCampaign(ctx, c)
	if got, _ := s.ActiveCampaign(ctx); got.ID != "c2" || got.State != "running" {
		t.Fatalf("new campaign should replace the old one: %+v", got.ID)
	}
}

func TestEvents(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		s.AddEvent(ctx, Event{At: time.Now().Add(time.Duration(i) * time.Second), DeviceID: "d", Name: fmt.Sprint("e", i), Lvl: "info"})
	}
	ev, err := s.RecentEvents(ctx, 2)
	if err != nil || len(ev) != 2 || ev[0].Name != "e2" {
		t.Fatalf("%v %v", ev, err)
	}
}
