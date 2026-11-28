// Command teloro-ingest runs the HTTP telemetry endpoint.
//
// Devices authenticate with their activation token as a bearer token, so a
// device whose 5-year activation has expired can no longer publish.
//
// Environment:
//
//	TELORO_ADDR            listen address (default :8080)
//	TELORO_LICENSE_PUB     hex Ed25519 public key (required)
//	INFLUX_URL, INFLUX_ORG, INFLUX_BUCKET, INFLUX_TOKEN   optional forwarding
//	TELORO_OTA_MANIFEST, TELORO_OTA_IMAGE   optional: start an OTA campaign (manifest from teloro-fwsign)
//	TELORO_OTA_DEVICES     file with one target device ID per line
//	TELORO_OTA_CANARY      canary wave percent (default 5)
//	TELORO_OTA_MAXFAIL     failure rate that pauses the campaign (default 0.1)
package main

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/rzkhan8691/teloro/backend/internal/dedupe"
	"github.com/rzkhan8691/teloro/backend/internal/influx"
	"github.com/rzkhan8691/teloro/backend/internal/ingest"
	"github.com/rzkhan8691/teloro/backend/internal/license"
	"github.com/rzkhan8691/teloro/backend/internal/ota"
	"github.com/rzkhan8691/teloro/backend/internal/otaserve"
	"github.com/rzkhan8691/teloro/backend/internal/telemetry"
)

func main() {
	addr := env("TELORO_ADDR", ":8080")
	pub, err := hex.DecodeString(strings.TrimSpace(os.Getenv("TELORO_LICENSE_PUB")))
	if err != nil || len(pub) != ed25519.PublicKeySize {
		log.Fatal("TELORO_LICENSE_PUB must be a hex Ed25519 public key")
	}
	var fwd *influx.Writer
	if u := os.Getenv("INFLUX_URL"); u != "" {
		fwd = &influx.Writer{Cfg: influx.Config{
			URL: u, Org: os.Getenv("INFLUX_ORG"), Bucket: os.Getenv("INFLUX_BUCKET"), Token: os.Getenv("INFLUX_TOKEN"),
		}}
		log.Printf("forwarding to InfluxDB at %s", u)
	}
	sink := ingest.SinkFunc(func(ctx context.Context, b telemetry.Batch) error {
		// Dev sink: log, then forward. Production publishes to the durable
		// queue here and the InfluxDB forwarder consumes from it with an outbox.
		log.Printf("device=%s seq=%d samples=%d", b.DeviceID, b.Seq, len(b.Samples))
		if fwd != nil {
			return fwd.Write(ctx, b)
		}
		return nil
	})
	auth := func(r *http.Request) (string, bool) {
		tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			return "", false
		}
		c, err := license.Verify(pub, tok, time.Now(), 0)
		if err != nil || c.Kind != license.KindDevice {
			return "", false
		}
		return c.Subject, true
	}
	h := &ingest.Handler{Auth: auth, Dedup: dedupe.NewTracker(), Sink: sink}
	mux := http.NewServeMux()
	mux.Handle("/v1/telemetry", h)
	otaSrv := &otaserve.Server{Auth: auth}
	otaSrv.Register(mux)
	if mf := os.Getenv("TELORO_OTA_MANIFEST"); mf != "" {
		if err := startCampaign(otaSrv, mf); err != nil {
			log.Fatalf("OTA campaign: %v", err)
		}
	}
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	log.Printf("teloro-ingest listening on %s", addr)
	log.Fatal(srv.ListenAndServe())
}

func startCampaign(s *otaserve.Server, manifestPath string) error {
	man, err := os.ReadFile(manifestPath)
	if err != nil {
		return err
	}
	img, err := os.ReadFile(os.Getenv("TELORO_OTA_IMAGE"))
	if err != nil {
		return err
	}
	ids, err := os.ReadFile(os.Getenv("TELORO_OTA_DEVICES"))
	if err != nil {
		return err
	}
	var devices []string
	for _, l := range strings.Split(string(ids), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			devices = append(devices, l)
		}
	}
	var m struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(man, &m); err != nil {
		return err
	}
	canary, _ := strconv.Atoi(env("TELORO_OTA_CANARY", "5"))
	maxFail, _ := strconv.ParseFloat(env("TELORO_OTA_MAXFAIL", "0.1"), 64)
	if err := s.Start(&otaserve.Release{Version: m.Version, Manifest: man, Image: img},
		ota.Plan{CanaryPercent: canary, MaxFailureRate: maxFail}, devices); err != nil {
		return err
	}
	log.Printf("OTA campaign: %s (%d bytes) to %d devices, canary %d%%", m.Version, len(img), len(devices), canary)
	return nil
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
