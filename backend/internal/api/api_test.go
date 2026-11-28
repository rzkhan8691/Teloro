package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rzkhan8691/teloro/backend/internal/fleet"
	"github.com/rzkhan8691/teloro/backend/internal/sim"
)

func setup(t *testing.T) (*httptest.Server, *sim.Sim) {
	st := fleet.NewStore()
	sm := sim.New(st, 60, 1)
	srv := httptest.NewServer((&Server{Store: st}).Handler())
	t.Cleanup(srv.Close)
	return srv, sm
}

func getJSON(t *testing.T, url string, v any) int {
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	json.NewDecoder(resp.Body).Decode(v)
	return resp.StatusCode
}

func postJSON(t *testing.T, url string, body any, v any) int {
	b, _ := json.Marshal(body)
	resp, err := http.Post(url, "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if v != nil {
		json.NewDecoder(resp.Body).Decode(v)
	}
	return resp.StatusCode
}

func TestOverviewAndDevices(t *testing.T) {
	srv, _ := setup(t)
	var o fleet.Overview
	if getJSON(t, srv.URL+"/api/overview", &o) != 200 || o.Devices != 60 || len(o.Groups) != 3 {
		t.Fatalf("overview %+v", o)
	}
	var ds []fleet.Device
	getJSON(t, srv.URL+"/api/devices?group=Cold+rooms", &ds)
	if len(ds) != 20 {
		t.Fatalf("cold rooms=%d, want 20", len(ds))
	}
	var pts []fleet.Point
	getJSON(t, srv.URL+"/api/devices/"+ds[0].ID+"/series/temperature", &pts)
	if len(pts) < 60 {
		t.Fatalf("series has %d points, want backfilled history", len(pts))
	}
}

func TestCampaignLifecycle(t *testing.T) {
	srv, sm := setup(t)
	if c := postJSON(t, srv.URL+"/api/firmware", map[string]any{"version": "2.4.0", "group": "Pump controllers", "notes": "faster flow sampling"}, nil); c != 201 {
		t.Fatalf("upload firmware HTTP %d", c)
	}
	var c fleet.CampaignInfo
	if code := postJSON(t, srv.URL+"/api/campaigns", map[string]any{"firmware": "2.4.0", "group": "Pump controllers", "canaryPercent": 10}, &c); code != 201 {
		t.Fatalf("create campaign HTTP %d", code)
	}
	if c.Total != 20 || c.Waves != 2 {
		t.Fatalf("campaign %+v", c)
	}
	for i := 0; i < 200; i++ {
		// Keep every target online so the run is deterministic.
		for _, d := range sm.Store.Devices(fleet.Filter{Group: "Pump controllers"}) {
			sm.Store.UpdateDevice(d.ID, func(x *fleet.Device) { x.Online = true })
		}
		sm.Tick(time.Now())
	}
	getJSON(t, srv.URL+"/api/campaigns", &[]fleet.CampaignInfo{})
	got, _ := sm.Store.Campaign(c.ID)
	done := got.Progress["installed"] + got.Progress["rolled_back"] + got.Progress["failed"]
	if done != 20 {
		t.Fatalf("progress %v after 200 ticks, want all 20 finished (state %s)", got.Progress, got.State)
	}
}

func TestFunctionCallAndAudit(t *testing.T) {
	srv, sm := setup(t)
	d := sm.Store.Devices(fleet.Filter{})[0]
	sm.Store.UpdateDevice(d.ID, func(x *fleet.Device) { x.Online = true })
	if code := postJSON(t, srv.URL+"/api/devices/"+d.ID+"/functions/identify", nil, nil); code != 200 {
		t.Fatalf("function call HTTP %d", code)
	}
	if code := postJSON(t, srv.URL+"/api/devices/"+d.ID+"/functions/format_disk", nil, nil); code != 400 {
		t.Fatalf("unknown function HTTP %d, want 400", code)
	}
	var a []fleet.AuditEntry
	getJSON(t, srv.URL+"/api/audit", &a)
	if len(a) != 1 || a[0].Action != "device.function.identify" {
		t.Fatalf("audit %+v", a)
	}
}

func TestIntegrationValidation(t *testing.T) {
	srv, _ := setup(t)
	if code := postJSON(t, srv.URL+"/api/integrations", map[string]any{"kind": "influxdb", "name": "x", "url": "https://i.example"}, nil); code != 400 {
		t.Fatalf("influx without bucket HTTP %d, want 400", code)
	}
	var in fleet.Integration
	if code := postJSON(t, srv.URL+"/api/integrations", map[string]any{"kind": "webhook", "name": "Ops", "url": "https://hooks.example/x", "events": "alarm.*"}, &in); code != 201 || in.ID == "" {
		t.Fatalf("create webhook HTTP %d %+v", code, in)
	}
}
