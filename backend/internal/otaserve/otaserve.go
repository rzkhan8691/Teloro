// Package otaserve is the device-facing side of OTA campaigns:
//
//	GET  /v1/ota/check            -> 200 manifest JSON + image URL, or 204 when nothing to do
//	GET  /v1/ota/image/{version}  -> the signed image bytes
//	POST /v1/ota/report           -> {"version":"2.4.0","status":"downloading|installed|failed|rolled_back"}
//	GET  /v1/ota/progress         -> campaign progress (operator/diagnostics)
//
// Devices authenticate with the same activation token as telemetry.
package otaserve

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"

	"github.com/rzkhan8691/teloro/backend/internal/ota"
)

// Release is a signed firmware build.
type Release struct {
	Version  string          `json:"version"`
	Manifest json.RawMessage `json:"-"` // as produced by teloro-fwsign
	Image    []byte          `json:"-"`
}

// Authenticator maps a request to a device ID.
type Authenticator func(r *http.Request) (string, bool)

// Server serves one active campaign at a time.
type Server struct {
	Auth Authenticator
	// OnReport, if set, persists a device report before it is acknowledged
	// (so campaign progress survives a server restart). An error makes the
	// device retry the report.
	OnReport func(version, device string, s ota.Status) error

	mu       sync.Mutex
	release  *Release
	campaign *ota.Campaign
}

// Start replaces the active campaign.
func (s *Server) Start(rel *Release, plan ota.Plan, devices []string) error {
	if rel == nil || len(rel.Image) == 0 || len(rel.Manifest) == 0 {
		return errors.New("otaserve: release needs manifest and image")
	}
	var m struct {
		Version string `json:"version"`
		Size    int    `json:"size"`
	}
	if err := json.Unmarshal(rel.Manifest, &m); err != nil {
		return fmt.Errorf("otaserve: manifest: %w", err)
	}
	if m.Version != rel.Version || m.Size != len(rel.Image) {
		return errors.New("otaserve: manifest does not match release version or image size")
	}
	plan.FirmwareVersion = rel.Version
	c, err := ota.New(plan, devices)
	if err != nil {
		return err
	}
	return s.Install(rel, c)
}

// Install makes an existing (e.g. restored) campaign the active one.
func (s *Server) Install(rel *Release, c *ota.Campaign) error {
	if rel == nil || c == nil || c.Plan().FirmwareVersion != rel.Version {
		return errors.New("otaserve: campaign does not match release")
	}
	s.mu.Lock()
	s.release, s.campaign = rel, c
	s.mu.Unlock()
	return nil
}

// Progress returns the current campaign state and counts.
func (s *Server) Progress() (ota.State, map[ota.Status]int, bool) {
	s.mu.Lock()
	c := s.campaign
	s.mu.Unlock()
	if c == nil {
		return "", nil, false
	}
	return c.State(), c.Progress(), true
}

// Status returns one device's status in the campaign.
func (s *Server) status(c *ota.Campaign, dev string) (ota.Status, bool) {
	st, ok := c.DeviceStatus(dev)
	return st, ok
}

func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/ota/check", s.check)
	mux.HandleFunc("GET /v1/ota/image/{version}", s.image)
	mux.HandleFunc("POST /v1/ota/report", s.report)
	mux.HandleFunc("GET /v1/ota/progress", s.progress)
}

func (s *Server) active() (*Release, *ota.Campaign) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.release, s.campaign
}

func (s *Server) check(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.Auth(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	rel, c := s.active()
	if c == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	c.NextWave() // releases the next wave when the previous one is done
	st, in := s.status(c, dev)
	if !in || (st != ota.Notified && st != ota.Downloading) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	// The manifest is sent exactly as signed, plus the download path.
	var m map[string]any
	json.Unmarshal(rel.Manifest, &m)
	m["url"] = "/v1/ota/image/" + rel.Version
	json.NewEncoder(w).Encode(m)
}

func (s *Server) image(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.Auth(r); !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	rel, _ := s.active()
	if rel == nil || r.PathValue("version") != rel.Version {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", fmt.Sprint(len(rel.Image)))
	w.Write(rel.Image)
}

func (s *Server) report(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.Auth(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var req struct {
		Version string `json:"version"`
		Status  string `json:"status"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	rel, c := s.active()
	if c == nil || rel.Version != req.Version {
		http.Error(w, "no such campaign", http.StatusConflict)
		return
	}
	st := ota.Status(req.Status)
	switch st {
	case ota.Downloading, ota.Installed, ota.Failed, ota.RolledBack:
	default:
		http.Error(w, "bad status", http.StatusBadRequest)
		return
	}
	if _, in := c.DeviceStatus(dev); !in {
		http.Error(w, "device not in campaign", http.StatusNotFound)
		return
	}
	if s.OnReport != nil {
		if err := s.OnReport(rel.Version, dev, st); err != nil {
			http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
	}
	if err := c.Report(dev, st); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) progress(w http.ResponseWriter, r *http.Request) {
	state, p, ok := s.Progress()
	if !ok {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"state": state, "progress": p})
}
