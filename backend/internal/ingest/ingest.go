// Package ingest is the cloud entry point for device telemetry.
//
// Delivery contract with devices (store-and-forward):
//   - A device keeps every batch in flash until it receives an ack for it.
//   - The server acks a batch only after the Sink has durably accepted it.
//   - A resent batch the server already stored is acked again but not
//     forwarded twice, so retries never create duplicates.
//
// In production the same handler logic sits behind the MQTT broker; the
// HTTP endpoint here is used for dev, tests and HTTP-only devices.
package ingest

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/rzkhan8691/teloro/backend/internal/dedupe"
	"github.com/rzkhan8691/teloro/backend/internal/telemetry"
)

// Sink durably accepts a batch (database write, queue publish, fan-out).
// Returning an error means "not stored": the device will retry.
type Sink interface {
	Accept(ctx context.Context, b telemetry.Batch) error
}

// SinkFunc adapts a function to Sink.
type SinkFunc func(context.Context, telemetry.Batch) error

func (f SinkFunc) Accept(ctx context.Context, b telemetry.Batch) error { return f(ctx, b) }

// Authenticator maps a request to the device ID it is allowed to publish as.
type Authenticator func(r *http.Request) (deviceID string, ok bool)

// Ack is the server's reply.
type Ack struct {
	Seq       uint64 `json:"ack"`
	Duplicate bool   `json:"dup,omitempty"`
	Watermark uint64 `json:"wm"`
}

// Handler serves POST /v1/telemetry.
type Handler struct {
	Auth  Authenticator
	Dedup dedupe.Store
	Sink  Sink
}

const maxBody = 1 << 20

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	device, ok := h.Auth(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		http.Error(w, "body too large or unreadable", http.StatusRequestEntityTooLarge)
		return
	}
	b, err := telemetry.Decode(body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if b.DeviceID != device {
		http.Error(w, "device id does not match credentials", http.StatusForbidden)
		return
	}
	ack := Ack{Seq: b.Seq}
	if h.Dedup.Seen(b.DeviceID, b.Seq) {
		ack.Duplicate = true
	} else {
		if err := h.Sink.Accept(r.Context(), b); err != nil {
			// Not stored: 503 tells the device to keep the batch and retry.
			http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		h.Dedup.MarkIfNew(b.DeviceID, b.Seq)
	}
	ack.Watermark = h.Dedup.Watermark(b.DeviceID)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(ack)
}
