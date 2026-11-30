// Package api is the REST + Server-Sent Events API behind the Teloro Console.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rzkhan8691/teloro/backend/internal/fleet"
	"github.com/rzkhan8691/teloro/backend/internal/ota"
)

// Server wires the HTTP routes.
type Server struct {
	Store *fleet.Store
	// Console, if set, serves the built web app (index.html fallback for SPA routes).
	Console fs.FS
	// History, if set, serves variable history (e.g. from PostgreSQL)
	// instead of the in-memory series.
	History func(ctx context.Context, device, name string) ([]fleet.Point, error)
	// Scope returns the customer a request is limited to ("" = whole fleet,
	// for platform staff). Set by the sign-in layer.
	Scope func(r *http.Request) string
	// Routes adds or replaces routes (pattern -> handler), e.g. database-backed
	// integrations, rules, accounts and billing in teloro-server.
	Routes map[string]http.HandlerFunc
	// Actor names the signed-in user for the audit log. SSO/RBAC replaces this.
	Actor func(r *http.Request) string
}

func (s *Server) scope(r *http.Request) string {
	if s.Scope != nil {
		return s.Scope(r)
	}
	return ""
}

// visible returns a device if the request may see it.
func (s *Server) visible(r *http.Request, id string) (fleet.Device, bool) {
	d, ok := s.Store.Device(id)
	if !ok {
		return d, false
	}
	if sc := s.scope(r); sc != "" && d.Customer != sc {
		return fleet.Device{}, false
	}
	return d, true
}

func (s *Server) actor(r *http.Request) string {
	if s.Actor != nil {
		return s.Actor(r)
	}
	return "admin"
}

// Handler returns the root handler.
func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	routes := map[string]http.HandlerFunc{}
	h := func(pattern string, fn http.HandlerFunc) {
		if o, ok := s.Routes[pattern]; ok {
			fn = o
		}
		routes[pattern] = fn
		m.HandleFunc(pattern, fn)
	}
	defer func() {
		for p, fn := range s.Routes {
			if _, done := routes[p]; !done {
				m.HandleFunc(p, fn)
			}
		}
	}()
	h("GET /api/overview", s.overview)
	h("GET /api/devices", s.devices)
	h("GET /api/devices/{id}", s.device)
	h("GET /api/devices/{id}/series/{var}", s.series)
	h("GET /api/devices/{id}/events", s.deviceEvents)
	h("POST /api/devices/{id}/functions/{fn}", s.callFunction)
	h("POST /api/devices", s.addDevice)
	h("DELETE /api/devices/{id}", s.removeDevice)
	h("GET /api/events", s.events)
	h("GET /api/stream", s.stream)
	h("GET /api/firmware", s.firmware)
	h("POST /api/firmware", s.addFirmware)
	h("GET /api/campaigns", s.campaigns)
	h("POST /api/campaigns", s.createCampaign)
	h("POST /api/campaigns/{id}/{action}", s.controlCampaign)
	h("GET /api/integrations", s.integrations)
	h("POST /api/integrations", s.addIntegration)
	h("POST /api/integrations/{id}/{action}", s.toggleIntegration)
	h("GET /api/licenses", s.licenses)
	h("GET /api/audit", s.audit)
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	if s.Console != nil {
		m.Handle("/", spa(s.Console))
	}
	return m
}

func spa(root fs.FS) http.Handler {
	files := http.FileServer(http.FS(root))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p != "" {
			if _, err := fs.Stat(root, p); err == nil {
				files.ServeHTTP(w, r)
				return
			}
		}
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/"
		files.ServeHTTP(w, r2)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func limit(r *http.Request, def, max int) int {
	n, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || n <= 0 {
		return def
	}
	if n > max {
		return max
	}
	return n
}

func (s *Server) overview(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.Store.OverviewFor(time.Now(), s.scope(r)))
}

func (s *Server) devices(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	cust := q.Get("customer")
	if sc := s.scope(r); sc != "" {
		cust = sc
	}
	ds := s.Store.Devices(fleet.Filter{Query: q.Get("q"), Group: q.Get("group"), Customer: cust, Status: q.Get("status")})
	if ds == nil {
		ds = []fleet.Device{}
	}
	writeJSON(w, 200, ds)
}

// addDevice and removeDevice serve the demo fleet; teloro-server replaces
// them with versions that issue and revoke activations in PostgreSQL.
func (s *Server) addDevice(w http.ResponseWriter, r *http.Request) {
	var d fleet.Device
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&d); err != nil || d.ID == "" {
		writeErr(w, 400, fmt.Errorf("device ID is required"))
		return
	}
	if sc := s.scope(r); sc != "" {
		d.Customer = sc
	}
	if _, ok := s.Store.Device(d.ID); ok {
		writeErr(w, 409, fmt.Errorf("a device with this ID is already in the fleet"))
		return
	}
	if d.Name == "" {
		d.Name = d.ID
	}
	d.ActivationExpires = time.Now().AddDate(5, 0, 0)
	s.Store.PutDevice(d)
	s.Store.Audit(s.actor(r), "device.add", d.ID)
	writeJSON(w, 201, map[string]any{"id": d.ID, "name": d.Name, "customer": d.Customer, "group": d.Group,
		"site": d.Site, "expiresAt": d.ActivationExpires, "note": "Demo server: no activation token is issued."})
}

func (s *Server) removeDevice(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.visible(r, r.PathValue("id")); !ok || !s.Store.RemoveDevice(r.PathValue("id")) {
		writeErr(w, 404, fmt.Errorf("device not found"))
		return
	}
	s.Store.Audit(s.actor(r), "device.remove", r.PathValue("id"))
	writeJSON(w, 200, map[string]any{"ok": true, "revoked": 0})
}

func (s *Server) device(w http.ResponseWriter, r *http.Request) {
	d, ok := s.visible(r, r.PathValue("id"))
	if !ok {
		writeErr(w, 404, fmt.Errorf("device not found"))
		return
	}
	writeJSON(w, 200, d)
}

func (s *Server) series(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.visible(r, r.PathValue("id")); !ok {
		writeErr(w, 404, fmt.Errorf("device not found"))
		return
	}
	var pts []fleet.Point
	if s.History != nil {
		var err error
		if pts, err = s.History(r.Context(), r.PathValue("id"), r.PathValue("var")); err != nil {
			writeErr(w, http.StatusServiceUnavailable, err)
			return
		}
	} else {
		pts = s.Store.Series(r.PathValue("id"), r.PathValue("var"))
	}
	if pts == nil {
		pts = []fleet.Point{}
	}
	writeJSON(w, 200, pts)
}

func (s *Server) deviceEvents(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.visible(r, r.PathValue("id")); !ok {
		writeErr(w, 404, fmt.Errorf("device not found"))
		return
	}
	ev := s.Store.Events(r.PathValue("id"), limit(r, 100, 1000))
	if ev == nil {
		ev = []fleet.Event{}
	}
	writeJSON(w, 200, ev)
}

func (s *Server) callFunction(w http.ResponseWriter, r *http.Request) {
	id, fn := r.PathValue("id"), r.PathValue("fn")
	d, ok := s.visible(r, id)
	if !ok {
		writeErr(w, 404, fmt.Errorf("device not found"))
		return
	}
	allowed := false
	for _, f := range d.Functions {
		allowed = allowed || f == fn
	}
	if !allowed {
		writeErr(w, 400, fmt.Errorf("device has no function %q", fn))
		return
	}
	if !d.Online {
		writeErr(w, 409, fmt.Errorf("device is offline; the call was not sent"))
		return
	}
	var body struct {
		Arg string `json:"arg"`
	}
	if r.ContentLength > 0 {
		if err := decode(r, &body); err != nil {
			writeErr(w, 400, err)
			return
		}
	}
	if fn == "reboot" {
		s.Store.UpdateDevice(id, func(x *fleet.Device) { x.UptimeSec = 0 })
	}
	s.Store.Audit(s.actor(r), "device.function."+fn, id)
	e := s.Store.Emit(fleet.Event{DeviceID: id, Name: "function." + fn, Data: "called by " + s.actor(r) + argSuffix(body.Arg)})
	writeJSON(w, 200, map[string]any{"ok": true, "event": e})
}

func argSuffix(a string) string {
	if a == "" {
		return ""
	}
	return " with arg " + a
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	ev := s.Store.EventsFor("", s.scope(r), limit(r, 200, 5000))
	if ev == nil {
		ev = []fleet.Event{}
	}
	writeJSON(w, 200, ev)
}

func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, 500, fmt.Errorf("streaming unsupported"))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	ch, cancel := s.Store.Subscribe()
	defer cancel()
	sc := s.scope(r)
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	fmt.Fprint(w, ": connected\n\n")
	fl.Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
		case e := <-ch:
			if sc != "" && e.Customer != sc {
				continue
			}
			b, _ := json.Marshal(e)
			fmt.Fprintf(w, "id: %d\nevent: device\ndata: %s\n\n", e.ID, b)
			fl.Flush()
		}
	}
}

func (s *Server) firmware(w http.ResponseWriter, r *http.Request) {
	fw := s.Store.Firmware()
	if fw == nil {
		fw = []fleet.Firmware{}
	}
	writeJSON(w, 200, fw)
}

func (s *Server) addFirmware(w http.ResponseWriter, r *http.Request) {
	var f fleet.Firmware
	if err := decode(r, &f); err != nil {
		writeErr(w, 400, err)
		return
	}
	f.UploadedBy, f.UploadedAt = s.actor(r), time.Now()
	if err := s.Store.AddFirmware(f); err != nil {
		writeErr(w, 400, err)
		return
	}
	s.Store.Audit(s.actor(r), "firmware.upload", f.Group+" "+f.Version)
	s.Store.Emit(fleet.Event{Name: "firmware.uploaded", Data: f.Version + " for " + f.Group})
	writeJSON(w, 201, f)
}

func (s *Server) campaigns(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.Store.Campaigns())
}

func (s *Server) createCampaign(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Firmware       string  `json:"firmware"`
		Group          string  `json:"group"`
		CanaryPercent  int     `json:"canaryPercent"`
		WaveSize       int     `json:"waveSize"`
		MaxFailureRate float64 `json:"maxFailureRate"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err)
		return
	}
	if req.MaxFailureRate <= 0 {
		req.MaxFailureRate = 0.1
	}
	c, err := s.Store.CreateCampaign(req.Group, ota.Plan{
		FirmwareVersion: req.Firmware, CanaryPercent: req.CanaryPercent, WaveSize: req.WaveSize, MaxFailureRate: req.MaxFailureRate,
	}, s.actor(r))
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	s.Store.Audit(s.actor(r), "ota.campaign.create", c.ID)
	s.Store.Emit(fleet.Event{Name: "ota.campaign.created", Data: fmt.Sprintf("%s: %s to %d devices in %s", c.ID, c.Firmware, c.Total, c.Group)})
	writeJSON(w, 201, c)
}

func (s *Server) controlCampaign(w http.ResponseWriter, r *http.Request) {
	id, action := r.PathValue("id"), r.PathValue("action")
	if err := s.Store.CampaignControl(id, action); err != nil {
		writeErr(w, 400, err)
		return
	}
	s.Store.Audit(s.actor(r), "ota.campaign."+action, id)
	s.Store.Emit(fleet.Event{Name: "ota.campaign." + action, Data: id + " by " + s.actor(r)})
	c, _ := s.Store.Campaign(id)
	writeJSON(w, 200, c)
}

func (s *Server) integrations(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.Store.Integrations())
}

func (s *Server) addIntegration(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind, Name, Customer, URL, Events, Bucket, Org, Token string
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err)
		return
	}
	in, err := s.Store.AddIntegration(fleet.Integration{Kind: req.Kind, Name: req.Name, Customer: req.Customer,
		URL: req.URL, Events: req.Events, Bucket: req.Bucket, Org: req.Org, Token: req.Token})
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	s.Store.Audit(s.actor(r), "integration.create", in.ID+" "+in.Name)
	writeJSON(w, 201, in)
}

func (s *Server) toggleIntegration(w http.ResponseWriter, r *http.Request) {
	id, action := r.PathValue("id"), r.PathValue("action")
	if action != "enable" && action != "disable" {
		writeErr(w, 400, fmt.Errorf("action must be enable or disable"))
		return
	}
	if err := s.Store.SetIntegrationEnabled(id, action == "enable"); err != nil {
		writeErr(w, 404, err)
		return
	}
	s.Store.Audit(s.actor(r), "integration."+action, id)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// LicenseRow summarises activation status per device.
type LicenseRow struct {
	DeviceID string    `json:"deviceId"`
	Name     string    `json:"name"`
	Customer string    `json:"customer"`
	Expires  time.Time `json:"expires"`
	DaysLeft int       `json:"daysLeft"`
	Status   string    `json:"status"` // active | expiring | expired
}

func (s *Server) licenses(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	rows := []LicenseRow{}
	cust := r.URL.Query().Get("customer")
	if sc := s.scope(r); sc != "" {
		cust = sc
	}
	for _, d := range s.Store.Devices(fleet.Filter{Customer: cust}) {
		days := int(d.ActivationExpires.Sub(now).Hours() / 24)
		st := "active"
		switch {
		case days < 0:
			st = "expired"
		case days < 90:
			st = "expiring"
		}
		rows = append(rows, LicenseRow{d.ID, d.Name, d.Customer, d.ActivationExpires, days, st})
	}
	writeJSON(w, 200, rows)
}

func (s *Server) audit(w http.ResponseWriter, r *http.Request) {
	a := s.Store.AuditLog(limit(r, 200, 2000))
	if a == nil {
		a = []fleet.AuditEntry{}
	}
	writeJSON(w, 200, a)
}
