package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/rzkhan8691/teloro/backend/internal/dedupe"
	"github.com/rzkhan8691/teloro/backend/internal/telemetry"
)

type memSink struct {
	mu      sync.Mutex
	stored  map[string]int
	failing bool
}

func (m *memSink) Accept(_ context.Context, b telemetry.Batch) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failing {
		return errors.New("db down")
	}
	m.stored[fmt.Sprintf("%s/%d", b.DeviceID, b.Seq)]++
	return nil
}

func newHandler(s *memSink) *Handler {
	return &Handler{
		Auth:  func(r *http.Request) (string, bool) { d := r.Header.Get("X-Device"); return d, d != "" },
		Dedup: dedupe.NewTracker(),
		Sink:  s,
	}
}

func post(h http.Handler, device string, seq int) *httptest.ResponseRecorder {
	body := fmt.Sprintf(`{"d":%q,"s":%d,"m":[{"n":"flow","v":1.5,"t":"2026-11-28T10:00:00Z"}]}`, device, seq)
	r := httptest.NewRequest(http.MethodPost, "/v1/telemetry", strings.NewReader(body))
	r.Header.Set("X-Device", device)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// Simulates a device that loses connectivity, buffers, and replays with
// retries and duplicates. Every batch must be stored exactly once.
func TestNoLossNoDuplicates(t *testing.T) {
	sink := &memSink{stored: map[string]int{}}
	h := newHandler(sink)
	for seq := 1; seq <= 50; seq++ {
		if seq == 20 {
			sink.failing = true // backend outage
		}
		if seq == 30 {
			sink.failing = false
		}
		post(h, "dev-1", seq)
	}
	// Device replays everything not acked (and some that were, as duplicates).
	for seq := 1; seq <= 50; seq++ {
		if w := post(h, "dev-1", seq); w.Code != 200 {
			t.Fatalf("replay seq %d: HTTP %d", seq, w.Code)
		}
	}
	for seq := 1; seq <= 50; seq++ {
		if n := sink.stored[fmt.Sprintf("dev-1/%d", seq)]; n != 1 {
			t.Fatalf("seq %d stored %d times, want exactly 1", seq, n)
		}
	}
	var ack Ack
	json.NewDecoder(post(h, "dev-1", 50).Body).Decode(&ack)
	if !ack.Duplicate || ack.Watermark != 50 {
		t.Fatalf("ack=%+v, want duplicate with watermark 50", ack)
	}
}

func TestOutageReturns503(t *testing.T) {
	h := newHandler(&memSink{stored: map[string]int{}, failing: true})
	if w := post(h, "dev-1", 1); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("HTTP %d, want 503 so device keeps the batch", w.Code)
	}
}

func TestSpoofedDeviceRejected(t *testing.T) {
	h := newHandler(&memSink{stored: map[string]int{}})
	body := `{"d":"victim","s":1,"m":[{"n":"x","v":1,"t":"2026-11-28T10:00:00Z"}]}`
	r := httptest.NewRequest(http.MethodPost, "/v1/telemetry", strings.NewReader(body))
	r.Header.Set("X-Device", "attacker")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("HTTP %d, want 403", w.Code)
	}
}
