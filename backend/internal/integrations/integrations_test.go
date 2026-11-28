package integrations

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rzkhan8691/teloro/backend/internal/pgstore"
	"github.com/rzkhan8691/teloro/backend/internal/telemetry"
	"github.com/rzkhan8691/teloro/backend/internal/webhook"
)

func setup(t *testing.T) (*pgstore.Store, *Service) {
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
	if _, err := db.Pool.Exec(ctx, `TRUNCATE deliveries, integrations, batches, readings, latest, events, devices CASCADE`); err != nil {
		t.Fatal(err)
	}
	return db, &Service{Pool: db.Pool}
}

func TestMatches(t *testing.T) {
	for _, c := range []struct {
		f, n string
		ok   bool
	}{{"*", "x", true}, {"alert.*", "alert.fired", true}, {"alert.*", "device.offline", false},
		{"device.offline, alert.*", "device.offline", true}, {"ota.campaign.created", "ota.campaign", false}} {
		if Matches(c.f, c.n) != c.ok {
			t.Errorf("Matches(%q,%q) != %v", c.f, c.n, c.ok)
		}
	}
}

// The customer's InfluxDB is down for a while: every stored batch must still
// arrive once it comes back, and only batches of that customer's devices.
func TestInfluxOutboxSurvivesOutage(t *testing.T) {
	db, svc := setup(t)
	ctx := context.Background()
	var mu sync.Mutex
	var down atomic.Bool
	down.Store(true)
	lines := map[string]bool{}
	influxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			http.Error(w, "unavailable", 503)
			return
		}
		if r.Header.Get("Authorization") != "Token tok" || r.URL.Query().Get("bucket") != "plant" {
			http.Error(w, "bad auth", 401)
			return
		}
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			lines[l] = true
		}
		mu.Unlock()
		w.WriteHeader(204)
	}))
	defer influxSrv.Close()

	db.UpsertDevice(ctx, pgstore.Device{ID: "acme-1", Customer: "acme"})
	db.UpsertDevice(ctx, pgstore.Device{ID: "other-1", Customer: "other"})
	if _, _, err := svc.Create(ctx, Integration{Kind: "influxdb", Name: "Plant", Customer: "acme", URL: influxSrv.URL, Org: "o", Bucket: "plant", Secret: "tok"}); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC()
	v := 1.0
	for seq := uint64(1); seq <= 20; seq++ {
		for _, dev := range []string{"acme-1", "other-1"} {
			db.StoreBatch(ctx, telemetry.Batch{DeviceID: dev, Seq: seq, Samples: []telemetry.Sample{{Name: "flow", Num: &v, Time: at.Add(time.Duration(seq) * time.Second)}}})
		}
	}
	// A resent (duplicate) batch must not be queued again.
	db.StoreBatch(ctx, telemetry.Batch{DeviceID: "acme-1", Seq: 1, Samples: []telemetry.Sample{{Name: "flow", Num: &v, Time: at}}})

	svc.Drain(ctx, 100)
	list, _ := svc.List(ctx, "acme")
	if list[0].Stats.Pending != 20 || list[0].Stats.LastError == "" {
		t.Fatalf("during outage: %+v", list[0].Stats)
	}
	down.Store(false)
	// Retries are due after their backoff; pull them forward for the test.
	db.Pool.Exec(ctx, `UPDATE deliveries SET next_at = now()`)
	svc.Drain(ctx, 100)
	list, _ = svc.List(ctx, "acme")
	if list[0].Stats.Pending != 0 || list[0].Stats.Delivered24 != 20 {
		t.Fatalf("after outage: %+v", list[0].Stats)
	}
	if len(lines) != 20 {
		t.Fatalf("influx got %d distinct lines, want 20", len(lines))
	}
	for l := range lines {
		if !strings.Contains(l, "device=acme-1") {
			t.Fatalf("other customer's data forwarded: %s", l)
		}
	}
	ds, _ := svc.Deliveries(ctx, list[0].ID, 5)
	if len(ds) != 5 || ds[0].Status != "done" || ds[0].Attempts != 2 || ds[0].LastCode != 204 {
		t.Fatalf("deliveries %+v", ds[0])
	}
}

func TestWebhookSignedAndFiltered(t *testing.T) {
	db, svc := setup(t)
	ctx := context.Background()
	var got []string
	var secret string
	var mu sync.Mutex
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		ts, _ := strconv.ParseInt(r.Header.Get(webhook.HeaderTimestamp), 10, 64)
		if !webhook.Verify([]byte(secret), ts, body, r.Header.Get(webhook.HeaderSignature), time.Now(), time.Minute) {
			http.Error(w, "bad signature", 400)
			return
		}
		mu.Lock()
		got = append(got, string(body))
		mu.Unlock()
	}))
	defer hook.Close()
	db.UpsertDevice(ctx, pgstore.Device{ID: "acme-1", Customer: "acme"})
	in, sec, err := svc.Create(ctx, Integration{Kind: "webhook", Name: "Ops", Customer: "acme", URL: hook.URL, Events: "alert.*"})
	if err != nil || !strings.HasPrefix(sec, "whsec_") {
		t.Fatal(err, sec)
	}
	secret = sec
	svc.Emit(ctx, Event{DeviceID: "acme-1", Name: "alert.fired", Data: "flow > 50"})
	svc.Emit(ctx, Event{DeviceID: "acme-1", Name: "device.online"}) // filtered out
	if e, _ := svc.Emit(ctx, Event{Customer: "other", Name: "alert.fired"}); e.ID == 0 {
		t.Fatal("event not stored")
	}
	svc.Drain(ctx, 10)
	if len(got) != 1 || !strings.Contains(got[0], `"event":"alert.fired"`) || !strings.Contains(got[0], `"customer":"acme"`) {
		t.Fatalf("webhook got %v", got)
	}
	// A disabled integration gets nothing new; rows already queued are held
	// (not dropped) and go out once it is enabled again.
	svc.Emit(ctx, Event{DeviceID: "acme-1", Name: "alert.resolved"})
	svc.SetEnabled(ctx, in.ID, false)
	svc.Emit(ctx, Event{DeviceID: "acme-1", Name: "alert.fired"})
	svc.Drain(ctx, 10)
	if len(got) != 1 {
		t.Fatalf("delivered while disabled: %d", len(got))
	}
	svc.SetEnabled(ctx, in.ID, true)
	db.Pool.Exec(ctx, `UPDATE deliveries SET next_at = now()`)
	svc.Test(ctx, in.ID)
	svc.Drain(ctx, 10)
	if len(got) != 3 {
		t.Fatalf("after re-enable got %d deliveries", len(got))
	}
	if err := svc.Delete(ctx, in.ID); err != nil {
		t.Fatal(err)
	}
	if l, _ := svc.List(ctx, ""); len(l) != 0 {
		t.Fatal("not deleted")
	}
}

func TestValidate(t *testing.T) {
	bad := []Integration{{Kind: "webhook", Name: "x", URL: "ftp://x"}, {Kind: "influxdb", Name: "x", URL: "https://i"}, {Kind: "mail", Name: "x", URL: "https://x"}, {Kind: "webhook", URL: "https://x"}}
	for _, in := range bad {
		if Validate(&in) == nil {
			t.Errorf("accepted %+v", in)
		}
	}
}
