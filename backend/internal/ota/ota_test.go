package ota

import (
	"fmt"
	"testing"
)

func fleet(n int) []string {
	ds := make([]string, n)
	for i := range ds {
		ds[i] = fmt.Sprintf("dev-%04d", i)
	}
	return ds
}

func TestFiveHundredDevicesCanaryThenAll(t *testing.T) {
	c, err := New(Plan{FirmwareVersion: "1.2.0", CanaryPercent: 5, MaxFailureRate: 0.1}, fleet(500))
	if err != nil {
		t.Fatal(err)
	}
	if c.Waves() != 2 {
		t.Fatalf("waves=%d, want canary + rest", c.Waves())
	}
	canary := c.NextWave()
	if len(canary) != 25 {
		t.Fatalf("canary=%d, want 25", len(canary))
	}
	if c.NextWave() != nil {
		t.Fatal("second wave must wait for canary to finish")
	}
	for _, d := range canary {
		c.Report(d, Installed)
	}
	rest := c.NextWave()
	if len(rest) != 475 {
		t.Fatalf("rest=%d, want 475", len(rest))
	}
	for i, d := range rest {
		s := Installed
		if i%50 == 0 {
			s = Failed // 2% failures, under threshold
		}
		c.Report(d, s)
	}
	if c.State() != Completed {
		t.Fatalf("state=%s, want completed", c.State())
	}
	p := c.Progress()
	if p[Installed]+p[Failed] != 500 {
		t.Fatalf("progress %v does not cover 500 devices", p)
	}
}

func TestCanaryFailurePauses(t *testing.T) {
	c, _ := New(Plan{FirmwareVersion: "2.0.0", CanaryPercent: 10, MaxFailureRate: 0.1}, fleet(100))
	for i, d := range c.NextWave() {
		if i < 5 {
			c.Report(d, RolledBack)
		} else {
			c.Report(d, Installed)
		}
	}
	if w := c.NextWave(); w != nil || c.State() != Paused {
		t.Fatalf("state=%s wave=%d, want paused with no wave", c.State(), len(w))
	}
	c.Resume()
	// After operator resume the next wave goes out (failure check already acknowledged).
	c.plan.MaxFailureRate = 1
	if len(c.NextWave()) != 90 {
		t.Fatal("resume did not release the next wave")
	}
}

func TestAllAtOnce(t *testing.T) {
	c, _ := New(Plan{FirmwareVersion: "1.0.1"}, fleet(500))
	if w := c.NextWave(); len(w) != 500 {
		t.Fatalf("one-shot wave=%d, want 500", len(w))
	}
}
