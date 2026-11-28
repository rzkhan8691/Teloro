// Package telemetry defines the device-to-cloud data model.
//
// A device sends a Batch: a device ID, a monotonically increasing batch
// sequence number and one or more Samples. Each Sample is a named variable
// (name = x) with a value (value = y) that may be a number, a boolean or text.
package telemetry

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"
)

// Kind is the type of a sample's value.
type Kind string

const (
	KindNumber Kind = "number"
	KindBool   Kind = "bool"
	KindText   Kind = "text"
)

// Sample is one variable reading.
type Sample struct {
	Name string    `json:"n"`
	Num  *float64  `json:"v,omitempty"`
	Bool *bool     `json:"vb,omitempty"`
	Text *string   `json:"vs,omitempty"`
	Time time.Time `json:"t"`
}

// Kind reports which value field is set.
func (s Sample) Kind() Kind {
	switch {
	case s.Num != nil:
		return KindNumber
	case s.Bool != nil:
		return KindBool
	default:
		return KindText
	}
}

// Batch is what a device publishes in one message.
type Batch struct {
	DeviceID string   `json:"d"`
	Seq      uint64   `json:"s"`
	Samples  []Sample `json:"m"`
}

var nameRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.\-]{0,63}$`)

const MaxSamplesPerBatch = 1000

// Validate checks a batch for structural errors.
func (b Batch) Validate() error {
	if b.DeviceID == "" {
		return errors.New("missing device id")
	}
	if b.Seq == 0 {
		return errors.New("sequence must start at 1")
	}
	if len(b.Samples) == 0 {
		return errors.New("batch has no samples")
	}
	if len(b.Samples) > MaxSamplesPerBatch {
		return fmt.Errorf("batch has %d samples, max %d", len(b.Samples), MaxSamplesPerBatch)
	}
	for i, s := range b.Samples {
		if !nameRe.MatchString(s.Name) {
			return fmt.Errorf("sample %d: invalid variable name %q", i, s.Name)
		}
		set := 0
		for _, ok := range []bool{s.Num != nil, s.Bool != nil, s.Text != nil} {
			if ok {
				set++
			}
		}
		if set != 1 {
			return fmt.Errorf("sample %d (%s): exactly one of v, vb, vs must be set", i, s.Name)
		}
		if s.Time.IsZero() {
			return fmt.Errorf("sample %d (%s): missing timestamp", i, s.Name)
		}
	}
	return nil
}

// Decode parses and validates a JSON batch.
func Decode(data []byte) (Batch, error) {
	var b Batch
	if err := json.Unmarshal(data, &b); err != nil {
		return Batch{}, fmt.Errorf("decode batch: %w", err)
	}
	return b, b.Validate()
}
