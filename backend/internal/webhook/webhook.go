// Package webhook delivers events to customer HTTP endpoints. Every request
// is signed with HMAC-SHA256 so receivers can verify it came from Teloro,
// and failed deliveries are retried with exponential backoff before being
// moved to a dead-letter queue (handled by the caller).
package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

const (
	HeaderSignature = "X-Teloro-Signature"
	HeaderTimestamp = "X-Teloro-Timestamp"
	HeaderEventID   = "X-Teloro-Event-Id"
)

// Endpoint is one customer webhook.
type Endpoint struct {
	URL    string
	Secret []byte
}

// Sign returns hex(HMAC-SHA256(secret, timestamp + "." + body)).
func Sign(secret []byte, ts int64, body []byte) string {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(strconv.FormatInt(ts, 10)))
	m.Write([]byte("."))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

// Verify is what receivers (and our SDK helpers) call; it rejects requests
// older than maxAge to stop replays.
func Verify(secret []byte, ts int64, body []byte, sig string, now time.Time, maxAge time.Duration) bool {
	if d := now.Sub(time.Unix(ts, 0)); d > maxAge || d < -maxAge {
		return false
	}
	return hmac.Equal([]byte(Sign(secret, ts, body)), []byte(sig))
}

// Sender delivers with retries.
type Sender struct {
	Client      *http.Client
	MaxAttempts int           // default 6
	BaseDelay   time.Duration // default 1s, doubles each attempt
	Now         func() time.Time
}

// Deliver posts body to ep. It returns the number of attempts used and the
// last error if every attempt failed (the caller then dead-letters it).
func (s *Sender) Deliver(ctx context.Context, ep Endpoint, eventID string, body []byte) (int, error) {
	attempts, delay := s.MaxAttempts, s.BaseDelay
	if attempts <= 0 {
		attempts = 6
	}
	if delay <= 0 {
		delay = time.Second
	}
	now := s.Now
	if now == nil {
		now = time.Now
	}
	client := s.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	var lastErr error
	for i := 1; i <= attempts; i++ {
		ts := now().Unix()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep.URL, bytes.NewReader(body))
		if err != nil {
			return i, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(HeaderTimestamp, strconv.FormatInt(ts, 10))
		req.Header.Set(HeaderSignature, Sign(ep.Secret, ts, body))
		req.Header.Set(HeaderEventID, eventID)
		resp, err := client.Do(req)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode/100 == 2 {
				return i, nil
			}
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
			// 4xx other than 408/429 will not get better by retrying.
			if resp.StatusCode/100 == 4 && resp.StatusCode != 408 && resp.StatusCode != 429 {
				return i, lastErr
			}
		} else {
			lastErr = err
		}
		if i < attempts {
			select {
			case <-ctx.Done():
				return i, ctx.Err()
			case <-time.After(delay):
			}
			delay *= 2
		}
	}
	return attempts, lastErr
}
