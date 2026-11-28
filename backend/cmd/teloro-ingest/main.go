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
package main

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/rzkhan8691/teloro/backend/internal/dedupe"
	"github.com/rzkhan8691/teloro/backend/internal/influx"
	"github.com/rzkhan8691/teloro/backend/internal/ingest"
	"github.com/rzkhan8691/teloro/backend/internal/license"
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
	h := &ingest.Handler{
		Auth: func(r *http.Request) (string, bool) {
			tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok {
				return "", false
			}
			c, err := license.Verify(pub, tok, time.Now(), 0)
			if err != nil || c.Kind != license.KindDevice {
				return "", false
			}
			return c.Subject, true
		},
		Dedup: dedupe.NewTracker(),
		Sink:  sink,
	}
	mux := http.NewServeMux()
	mux.Handle("/v1/telemetry", h)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	log.Printf("teloro-ingest listening on %s", addr)
	log.Fatal(srv.ListenAndServe())
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
