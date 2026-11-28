package influx

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rzkhan8691/teloro/backend/internal/telemetry"
)

func batch() telemetry.Batch {
	f, s := 23.5, `say "hi"`
	ts := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	return telemetry.Batch{DeviceID: "pump 7", Seq: 1, Samples: []telemetry.Sample{
		{Name: "temperature", Num: &f, Time: ts},
		{Name: "note", Text: &s, Time: ts},
	}}
}

func TestEncode(t *testing.T) {
	got := string(Encode("", batch()))
	want := "teloro,device=pump\\ 7,variable=temperature value=23.5 1795860000000000000\n" +
		"teloro,device=pump\\ 7,variable=note value=\"say \\\"hi\\\"\" 1795860000000000000\n"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestWriter(t *testing.T) {
	var gotAuth, gotBody, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotQuery = r.Header.Get("Authorization"), r.URL.RawQuery
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	w := &Writer{Cfg: Config{URL: srv.URL, Org: "acme", Bucket: "plant", Token: "tok"}}
	if err := w.Write(context.Background(), batch()); err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Token tok" || !strings.Contains(gotQuery, "bucket=plant") || !strings.Contains(gotBody, "temperature") {
		t.Fatalf("unexpected request: auth=%q query=%q body=%q", gotAuth, gotQuery, gotBody)
	}
}

func TestWriterErrorStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	w := &Writer{Cfg: Config{URL: srv.URL}}
	if err := w.Write(context.Background(), batch()); err == nil {
		t.Fatal("expected error on 503 so the outbox retries")
	}
}
