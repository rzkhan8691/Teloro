// Package influx forwards samples to a customer's own InfluxDB using the
// line protocol over the v2 HTTP write API (also accepted by InfluxDB 3).
package influx

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/rzkhan8691/teloro/backend/internal/telemetry"
)

// Config is one customer's InfluxDB destination.
type Config struct {
	URL         string // e.g. https://influx.customer.example:8086
	Org         string
	Bucket      string
	Token       string
	Measurement string // default "teloro"
}

var (
	tagEsc   = strings.NewReplacer(",", `\,`, "=", `\=`, " ", `\ `)
	fieldEsc = strings.NewReplacer(`\`, `\\`, `"`, `\"`)
)

// Encode renders a batch as line protocol: one line per sample, the device
// and variable name as tags, the value in field "value".
func Encode(measurement string, b telemetry.Batch) []byte {
	if measurement == "" {
		measurement = "teloro"
	}
	var buf bytes.Buffer
	for _, s := range b.Samples {
		buf.WriteString(tagEsc.Replace(measurement))
		buf.WriteString(",device=")
		buf.WriteString(tagEsc.Replace(b.DeviceID))
		buf.WriteString(",variable=")
		buf.WriteString(tagEsc.Replace(s.Name))
		buf.WriteString(" value=")
		switch s.Kind() {
		case telemetry.KindNumber:
			buf.WriteString(strconv.FormatFloat(*s.Num, 'g', -1, 64))
		case telemetry.KindBool:
			buf.WriteString(strconv.FormatBool(*s.Bool))
		default:
			buf.WriteString(`"` + fieldEsc.Replace(*s.Text) + `"`)
		}
		buf.WriteByte(' ')
		buf.WriteString(strconv.FormatInt(s.Time.UnixNano(), 10))
		buf.WriteByte('\n')
	}
	return buf.Bytes()
}

// Writer sends line protocol to InfluxDB.
type Writer struct {
	Cfg    Config
	Client *http.Client
}

// Write posts one batch. Non-2xx responses are errors so the caller's
// outbox keeps the batch and retries it.
func (w *Writer) Write(ctx context.Context, b telemetry.Batch) error {
	q := url.Values{"org": {w.Cfg.Org}, "bucket": {w.Cfg.Bucket}, "precision": {"ns"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(w.Cfg.URL, "/")+"/api/v2/write?"+q.Encode(),
		bytes.NewReader(Encode(w.Cfg.Measurement, b)))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Token "+w.Cfg.Token)
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	c := w.Client
	if c == nil {
		c = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("influx write: HTTP %d", resp.StatusCode)
	}
	return nil
}
