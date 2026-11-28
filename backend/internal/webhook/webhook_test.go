package webhook

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

func TestSignVerify(t *testing.T) {
	secret, body := []byte("s3cret"), []byte(`{"a":1}`)
	now := time.Unix(1_800_000_000, 0)
	sig := Sign(secret, now.Unix(), body)
	if !Verify(secret, now.Unix(), body, sig, now, 5*time.Minute) {
		t.Fatal("valid signature rejected")
	}
	if Verify(secret, now.Unix(), []byte(`{"a":2}`), sig, now, 5*time.Minute) {
		t.Fatal("tampered body accepted")
	}
	if Verify(secret, now.Unix(), body, sig, now.Add(10*time.Minute), 5*time.Minute) {
		t.Fatal("replayed request accepted")
	}
}

func TestDeliverRetriesThenSucceeds(t *testing.T) {
	var calls int32
	secret := []byte("k")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		ts, _ := strconv.ParseInt(r.Header.Get(HeaderTimestamp), 10, 64)
		if !Verify(secret, ts, b, r.Header.Get(HeaderSignature), time.Now(), time.Minute) {
			w.WriteHeader(401)
			return
		}
		if atomic.AddInt32(&calls, 1) < 3 {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(200)
	}))
	defer srv.Close()
	s := &Sender{BaseDelay: time.Millisecond}
	n, err := s.Deliver(context.Background(), Endpoint{URL: srv.URL, Secret: secret}, "evt-1", []byte(`{}`))
	if err != nil || n != 3 {
		t.Fatalf("attempts=%d err=%v, want 3 attempts and success", n, err)
	}
}

func TestDeliverStopsOnClientError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(404) }))
	defer srv.Close()
	s := &Sender{BaseDelay: time.Millisecond}
	n, err := s.Deliver(context.Background(), Endpoint{URL: srv.URL}, "e", []byte(`{}`))
	if err == nil || n != 1 {
		t.Fatalf("attempts=%d err=%v, want 1 attempt and error", n, err)
	}
}
