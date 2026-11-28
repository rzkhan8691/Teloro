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
	"errors"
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

// Storer durably stores a batch exactly once and reports whether it had
// already been stored. Watermark may be 0 when the store does not track it.
// Returning an error means "not stored": the device keeps the batch.
type Storer interface {
	Store(ctx context.Context, b telemetry.Batch) (duplicate bool, watermark uint64, err error)
}

// MemStorer combines an in-memory dedupe tracker with a Sink (dev and tests).
type MemStorer struct {
	Dedup dedupe.Store
	Sink  Sink
}

func (m MemStorer) Store(ctx context.Context, b telemetry.Batch) (bool, uint64, error) {
	if m.Dedup.Seen(b.DeviceID, b.Seq) {
		return true, m.Dedup.Watermark(b.DeviceID), nil
	}
	if err := m.Sink.Accept(ctx, b); err != nil {
		return false, 0, err
	}
	m.Dedup.MarkIfNew(b.DeviceID, b.Seq)
	return false, m.Dedup.Watermark(b.DeviceID), nil
}

// Errors from Process. Transports map them to their own codes.
var (
	ErrForbidden   = errors.New("device id does not match credentials")
	ErrUnavailable = errors.New("temporarily unavailable")
)

// BadBatchError means the payload is invalid; retrying will not help.
type BadBatchError struct{ Err error }

func (e BadBatchError) Error() string { return e.Err.Error() }

// Process is the transport-independent ingest path shared by HTTP and MQTT:
// decode, check the batch belongs to the authenticated device, store once,
// and build the ack. The ack must only be sent when err is nil.
func Process(ctx context.Context, st Storer, device string, body []byte) (Ack, error) {
	b, err := telemetry.Decode(body)
	if err != nil {
		return Ack{}, BadBatchError{err}
	}
	if b.DeviceID != device {
		return Ack{}, ErrForbidden
	}
	dup, wm, err := st.Store(ctx, b)
	if err != nil {
		return Ack{}, ErrUnavailable
	}
	return Ack{Seq: b.Seq, Duplicate: dup, Watermark: wm}, nil
}

// Handler serves POST /v1/telemetry. Set Store, or Dedup and Sink.
type Handler struct {
	Auth  Authenticator
	Store Storer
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
	st := h.Store
	if st == nil {
		st = MemStorer{Dedup: h.Dedup, Sink: h.Sink}
	}
	ack, err := Process(r.Context(), st, device, body)
	var bad BadBatchError
	switch {
	case errors.As(err, &bad):
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	case errors.Is(err, ErrForbidden):
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	case err != nil:
		// Not stored: 503 tells the device to keep the batch and retry.
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(ack)
}
