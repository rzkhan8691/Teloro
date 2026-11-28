// Command teloro-server is the production Teloro cloud service in one
// binary: device ingest over MQTT and HTTPS, signed OTA campaigns, the
// console API and web app, all backed by PostgreSQL.
//
// Environment:
//
//	TELORO_DB_URL         PostgreSQL URL (required), e.g. postgres://teloro@db:5432/teloro
//	TELORO_LICENSE_PUB    hex Ed25519 public key for activation tokens (required)
//	TELORO_ADDR           HTTP listen address (default :8080): /v1 device API, /api console API
//	TELORO_MQTT_ADDR      MQTT listen address (default :1883; "off" disables)
//	TELORO_CONSOLE_DIR    built console (console/dist), optional
//	INFLUX_URL, INFLUX_ORG, INFLUX_BUCKET, INFLUX_TOKEN   optional forwarding
//	TELORO_OTA_MANIFEST, TELORO_OTA_IMAGE, TELORO_OTA_DEVICES, TELORO_OTA_CANARY, TELORO_OTA_MAXFAIL
//	                      optional: start a campaign; an active campaign is restored from the database on restart
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/rzkhan8691/teloro/backend/internal/api"
	"github.com/rzkhan8691/teloro/backend/internal/fleet"
	"github.com/rzkhan8691/teloro/backend/internal/influx"
	"github.com/rzkhan8691/teloro/backend/internal/ingest"
	"github.com/rzkhan8691/teloro/backend/internal/license"
	"github.com/rzkhan8691/teloro/backend/internal/live"
	"github.com/rzkhan8691/teloro/backend/internal/mqttgw"
	"github.com/rzkhan8691/teloro/backend/internal/ota"
	"github.com/rzkhan8691/teloro/backend/internal/otaserve"
	"github.com/rzkhan8691/teloro/backend/internal/pgstore"
	"github.com/rzkhan8691/teloro/backend/internal/telemetry"
)

// storer stores in PostgreSQL, then fans a new batch out to the console
// and InfluxDB. The ack depends only on the database write.
type storer struct {
	db  *pgstore.Store
	bus *live.Bridge
	fwd *influx.Writer
}

func (s storer) Store(ctx context.Context, b telemetry.Batch) (bool, uint64, error) {
	dup, wm, err := s.db.Ingest(ctx, b)
	if err != nil {
		log.Printf("store %s/%d: %v", b.DeviceID, b.Seq, err)
		return false, 0, err
	}
	if !dup {
		s.bus.Stored(b)
		if s.fwd != nil {
			go func() {
				c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				if err := s.fwd.Write(c, b); err != nil {
					log.Printf("influx %s/%d: %v", b.DeviceID, b.Seq, err)
				}
			}()
		}
	}
	return dup, wm, nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pub, err := hex.DecodeString(strings.TrimSpace(os.Getenv("TELORO_LICENSE_PUB")))
	if err != nil || len(pub) != ed25519.PublicKeySize {
		log.Fatal("TELORO_LICENSE_PUB must be a hex Ed25519 public key")
	}
	dbURL := os.Getenv("TELORO_DB_URL")
	if dbURL == "" {
		log.Fatal("TELORO_DB_URL is required")
	}
	var db *pgstore.Store
	for i := 0; ; i++ { // the database may still be starting
		if db, err = pgstore.Open(ctx, dbURL); err == nil {
			break
		}
		if i == 30 {
			log.Fatalf("database: %v", err)
		}
		time.Sleep(time.Second)
	}
	defer db.Close()

	fl := fleet.NewStore()
	bus := live.New(fl, db)
	if err := bus.Hydrate(ctx); err != nil {
		log.Fatalf("load fleet: %v", err)
	}
	var fwd *influx.Writer
	if u := os.Getenv("INFLUX_URL"); u != "" {
		fwd = &influx.Writer{Cfg: influx.Config{URL: u, Org: os.Getenv("INFLUX_ORG"), Bucket: os.Getenv("INFLUX_BUCKET"), Token: os.Getenv("INFLUX_TOKEN")}}
	}
	st := storer{db: db, bus: bus, fwd: fwd}

	var registered sync.Map
	verify := func(tok string) (string, bool) {
		c, err := license.Verify(pub, tok, time.Now(), 0)
		if err != nil || c.Kind != license.KindDevice {
			return "", false
		}
		// The activation token carries the customer and the 5-year expiry:
		// record them the first time this process sees the device.
		if _, seen := registered.LoadOrStore(c.Subject, true); !seen {
			rc, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			db.UpsertDevice(rc, pgstore.Device{ID: c.Subject, Customer: c.Customer, ActivationExpires: c.ExpiresAt})
			cancel()
			bus.Registered(c.Subject, c.Customer, c.ExpiresAt)
		}
		return c.Subject, true
	}
	httpAuth := func(r *http.Request) (string, bool) {
		tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			return "", false
		}
		return verify(tok)
	}

	// OTA, with campaign state persisted and restored across restarts.
	otaSrv := &otaserve.Server{Auth: httpAuth}
	var campaignID string
	otaSrv.OnReport = func(version, dev string, s ota.Status) error {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := db.SetCampaignStatus(c, campaignID, dev, string(s)); err != nil {
			return err
		}
		if s == ota.Installed {
			db.UpsertDevice(c, pgstore.Device{ID: dev, Firmware: version})
			bus.Firmware(dev, version)
		}
		return nil
	}
	if campaignID, err = setupCampaign(ctx, db, otaSrv); err != nil {
		log.Fatalf("OTA: %v", err)
	}

	mux := http.NewServeMux()
	mux.Handle("/v1/telemetry", &ingest.Handler{Auth: httpAuth, Store: st})
	otaSrv.Register(mux)
	console := &api.Server{Store: fl, History: bus.History}
	if dir := os.Getenv("TELORO_CONSOLE_DIR"); dir != "" {
		console.Console = os.DirFS(dir)
	}
	mux.Handle("/", console.Handler())
	hs := &http.Server{Addr: env("TELORO_ADDR", ":8080"), Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		log.Printf("HTTP on %s", hs.Addr)
		if err := hs.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()

	if addr := env("TELORO_MQTT_ADDR", ":1883"); addr != "off" {
		gw, err := mqttgw.New(mqttgw.Config{
			Addr:         addr,
			Auth:         func(user, pass string) (string, bool) { return verify(pass) },
			Store:        st,
			OnConnect:    bus.Connected,
			OnDisconnect: bus.Disconnected,
		})
		if err != nil {
			log.Fatal(err)
		}
		if err := gw.Serve(); err != nil {
			log.Fatal(err)
		}
		defer gw.Close()
		log.Printf("MQTT on %s", addr)
	}

	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	day := time.NewTicker(24 * time.Hour)
	defer day.Stop()
	for {
		select {
		case <-ctx.Done():
			log.Print("shutting down")
			sc, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			hs.Shutdown(sc)
			cancel()
			return
		case now := <-tick.C:
			bus.Sweep(now)
		case now := <-day.C:
			db.EnsurePartitions(ctx, now)
		}
	}
}

// setupCampaign restores the active campaign, or starts the one named in
// the environment if it is not already the active one.
func setupCampaign(ctx context.Context, db *pgstore.Store, s *otaserve.Server) (string, error) {
	active, err := db.ActiveCampaign(ctx)
	if err != nil && !errors.Is(err, pgstore.ErrNoCampaign) {
		return "", err
	}
	mf := os.Getenv("TELORO_OTA_MANIFEST")
	var man []byte
	var ver string
	if mf != "" {
		if man, err = os.ReadFile(mf); err != nil {
			return "", err
		}
		var m struct{ Version string }
		if err := json.Unmarshal(man, &m); err != nil {
			return "", err
		}
		ver = m.Version
	}
	if active.ID != "" && (mf == "" || active.Version == ver) {
		var plan ota.Plan
		json.Unmarshal(active.Plan, &plan)
		status := map[string]ota.Status{}
		for d, v := range active.Status {
			status[d] = ota.Status(v)
		}
		c, err := ota.Restore(plan, active.Devices, status, ota.State(active.State))
		if err != nil {
			return "", err
		}
		rel := &otaserve.Release{Version: active.Version, Manifest: active.Manifest, Image: active.Image}
		if err := s.Install(rel, c); err != nil {
			return "", err
		}
		log.Printf("OTA campaign %s (%s) restored: %v, %v", active.ID, active.Version, c.State(), c.Progress())
		return active.ID, nil
	}
	if mf == "" {
		return "", nil
	}
	img, err := os.ReadFile(os.Getenv("TELORO_OTA_IMAGE"))
	if err != nil {
		return "", err
	}
	ids, err := os.ReadFile(os.Getenv("TELORO_OTA_DEVICES"))
	if err != nil {
		return "", err
	}
	var devices []string
	for _, l := range strings.Split(string(ids), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			devices = append(devices, l)
		}
	}
	canary, _ := strconv.Atoi(env("TELORO_OTA_CANARY", "5"))
	maxFail, _ := strconv.ParseFloat(env("TELORO_OTA_MAXFAIL", "0.1"), 64)
	plan := ota.Plan{FirmwareVersion: ver, CanaryPercent: canary, MaxFailureRate: maxFail}
	rel := &otaserve.Release{Version: ver, Manifest: man, Image: img}
	if err := s.Start(rel, plan, devices); err != nil {
		return "", err
	}
	id := newID()
	pj, _ := json.Marshal(plan)
	if err := db.SaveCampaign(ctx, pgstore.Campaign{ID: id, Version: ver, Plan: pj, Devices: devices, Manifest: man, Image: img}); err != nil {
		return "", err
	}
	log.Printf("OTA campaign %s: %s (%d bytes) to %d devices, canary %d%%", id, ver, len(img), len(devices), canary)
	return id, nil
}

func newID() string {
	b := make([]byte, 6)
	rand.Read(b)
	return fmt.Sprintf("c-%x", b)
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
