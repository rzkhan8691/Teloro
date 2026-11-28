package otaserve

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rzkhan8691/teloro/backend/internal/ota"
)

func TestCheckDownloadReport(t *testing.T) {
	img := bytes.Repeat([]byte{7}, 1000)
	s := &Server{Auth: func(r *http.Request) (string, bool) { d := r.Header.Get("X-Device"); return d, d != "" }}
	devs := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"}
	if err := s.Start(&Release{Version: "2.0.0", Image: img,
		Manifest: []byte(`{"version":"2.0.0","size":1000,"sha256":"00","sig":"00"}`)},
		ota.Plan{CanaryPercent: 10, MaxFailureRate: 0.5}, devs); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	s.Register(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	do := func(method, path, dev, body string) *http.Response {
		req, _ := http.NewRequest(method, srv.URL+path, bytes.NewBufferString(body))
		req.Header.Set("X-Device", dev)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	// Canary is "a" (sorted, 10% of 10 = 1).
	if r := do("GET", "/v1/ota/check", "a", ""); r.StatusCode != 200 {
		t.Fatalf("canary check HTTP %d", r.StatusCode)
	}
	if r := do("GET", "/v1/ota/check", "b", ""); r.StatusCode != 204 {
		t.Fatalf("non-canary must wait, got HTTP %d", r.StatusCode)
	}
	r := do("GET", "/v1/ota/image/2.0.0", "a", "")
	b, _ := io.ReadAll(r.Body)
	if len(b) != 1000 {
		t.Fatalf("image len %d", len(b))
	}
	do("POST", "/v1/ota/report", "a", `{"version":"2.0.0","status":"installed"}`)
	// Canary done: the rest are released.
	if r := do("GET", "/v1/ota/check", "b", ""); r.StatusCode != 200 {
		t.Fatalf("second wave not released, HTTP %d", r.StatusCode)
	}
	for _, d := range devs[1:] {
		do("POST", "/v1/ota/report", d, `{"version":"2.0.0","status":"installed"}`)
	}
	st, p, _ := s.Progress()
	if st != ota.Completed || p[ota.Installed] != 10 {
		t.Fatalf("state %s progress %v", st, p)
	}
	if r := do("POST", "/v1/ota/report", "zz", `{"version":"2.0.0","status":"installed"}`); r.StatusCode != 404 {
		t.Fatalf("unknown device HTTP %d", r.StatusCode)
	}
}
