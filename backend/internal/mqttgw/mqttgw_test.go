package mqttgw

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/rzkhan8691/teloro/backend/internal/dedupe"
	"github.com/rzkhan8691/teloro/backend/internal/ingest"
	"github.com/rzkhan8691/teloro/backend/internal/telemetry"
)

// Minimal raw MQTT 3.1.1 client, the same wire format the firmware speaks.
type client struct {
	c net.Conn
	r *bufio.Reader
}

func str(s string) []byte { return append([]byte{byte(len(s) >> 8), byte(len(s))}, s...) }

func packet(typ byte, body []byte) []byte {
	out := []byte{typ}
	n := len(body)
	for {
		b := byte(n % 128)
		n /= 128
		if n > 0 {
			b |= 0x80
		}
		out = append(out, b)
		if n == 0 {
			break
		}
	}
	return append(out, body...)
}

func (c *client) read() (byte, []byte, error) {
	c.c.SetReadDeadline(time.Now().Add(3 * time.Second))
	t, err := c.r.ReadByte()
	if err != nil {
		return 0, nil, err
	}
	n, mul := 0, 1
	for {
		b, err := c.r.ReadByte()
		if err != nil {
			return 0, nil, err
		}
		n += int(b&0x7f) * mul
		mul *= 128
		if b&0x80 == 0 {
			break
		}
	}
	body := make([]byte, n)
	_, err = io.ReadFull(c.r, body)
	return t, body, err
}

func dial(t *testing.T, addr, user, pass string) (*client, byte) {
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	c := &client{c: conn, r: bufio.NewReader(conn)}
	body := append(str("MQTT"), 4, 0xC2, 0, 60) // v3.1.1, user+pass+clean, keepalive 60
	body = append(body, str(user)...)
	body = append(body, str(user)...)
	body = append(body, str(pass)...)
	conn.Write(packet(0x10, body))
	typ, b, err := c.read()
	if err != nil || typ != 0x20 {
		return c, 0xff
	}
	return c, b[1]
}

func (c *client) subscribe(t *testing.T, topic string) byte {
	body := append([]byte{0, 1}, str(topic)...)
	body = append(body, 0)
	c.c.Write(packet(0x82, body))
	typ, b, err := c.read()
	if err != nil || typ != 0x90 {
		t.Fatalf("suback: %x %v", typ, err)
	}
	return b[2]
}

func (c *client) publish(topic string, id uint16, payload string) {
	body := append(str(topic), byte(id>>8), byte(id))
	c.c.Write(packet(0x32, append(body, payload...)))
}

// next returns the next PUBLISH payload, skipping PUBACKs.
func (c *client) next() (string, bool) {
	for {
		typ, b, err := c.read()
		if err != nil {
			return "", false
		}
		if typ&0xf0 == 0x30 {
			tl := int(b[0])<<8 | int(b[1])
			return string(b[2+tl:]), true
		}
	}
}

type flaky struct {
	mu   sync.Mutex
	down bool
	n    map[string]int
}

func (f *flaky) Accept(_ context.Context, b telemetry.Batch) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return errors.New("db down")
	}
	f.n[fmt.Sprintf("%s/%d", b.DeviceID, b.Seq)]++
	return nil
}

var revoked sync.Map

func start(t *testing.T, sink *flaky) string {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	g, err := New(Config{
		Addr: addr,
		Auth: func(u, p string) (string, bool) {
			_, r := revoked.Load(u)
			return u, p == "token-"+u && !r
		},
		Store: ingest.MemStorer{Dedup: dedupe.NewTracker(), Sink: sink},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Serve(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.Close() })
	time.Sleep(50 * time.Millisecond)
	return addr
}

func batchJSON(dev string, seq int) string {
	return fmt.Sprintf(`{"d":%q,"s":%d,"m":[{"n":"flow","v":1.5,"t":"2026-11-28T10:00:00Z"}]}`, dev, seq)
}

func TestBadTokenRefused(t *testing.T) {
	addr := start(t, &flaky{n: map[string]int{}})
	if _, rc := dial(t, addr, "dev-1", "wrong"); rc == 0 {
		t.Fatal("connection accepted with a bad token")
	}
}

func TestAckAfterStoreAndDedupe(t *testing.T) {
	sink := &flaky{n: map[string]int{}}
	addr := start(t, sink)
	c, rc := dial(t, addr, "dev-1", "token-dev-1")
	if rc != 0 {
		t.Fatalf("connack %d", rc)
	}
	if q := c.subscribe(t, "teloro/v1/dev-1/ack"); q == 0x80 {
		t.Fatal("own ack topic refused")
	}
	if q := c.subscribe(t, "teloro/v1/dev-2/ack"); q != 0x80 {
		t.Fatal("another device's topic allowed")
	}
	var a struct {
		Ack uint64 `json:"ack"`
		Dup bool   `json:"dup"`
		Err string `json:"err"`
	}
	for i, wantDup := range []bool{false, true} {
		c.publish("teloro/v1/dev-1/telemetry", uint16(i+1), batchJSON("dev-1", 7))
		p, ok := c.next()
		if !ok {
			t.Fatal("no ack")
		}
		a.Err, a.Dup = "", false
		json.Unmarshal([]byte(p), &a)
		if a.Ack != 7 || a.Dup != wantDup || a.Err != "" {
			t.Fatalf("ack %s", p)
		}
	}
	if sink.n["dev-1/7"] != 1 {
		t.Fatalf("stored %d times", sink.n["dev-1/7"])
	}
	// A spoofed batch for another device is rejected, not stored.
	c.publish("teloro/v1/dev-1/telemetry", 3, batchJSON("dev-2", 1))
	p, _ := c.next()
	a.Err, a.Dup = "", false
	json.Unmarshal([]byte(p), &a)
	if a.Err != "rejected" || sink.n["dev-2/1"] != 0 {
		t.Fatalf("spoof: %s", p)
	}
	// Storage outage: retry, then success once it is back.
	sink.mu.Lock()
	sink.down = true
	sink.mu.Unlock()
	c.publish("teloro/v1/dev-1/telemetry", 4, batchJSON("dev-1", 8))
	p, _ = c.next()
	a.Err, a.Dup = "", false
	json.Unmarshal([]byte(p), &a)
	if a.Err != "retry" {
		t.Fatalf("outage: %s", p)
	}
	sink.mu.Lock()
	sink.down = false
	sink.mu.Unlock()
	c.publish("teloro/v1/dev-1/telemetry", 5, batchJSON("dev-1", 8))
	p, _ = c.next()
	a.Err, a.Dup = "", false
	json.Unmarshal([]byte(p), &a)
	if a.Err != "" || a.Ack != 8 || sink.n["dev-1/8"] != 1 {
		t.Fatalf("after outage: %s", p)
	}
}

func TestPublishToOtherDeviceDisconnects(t *testing.T) {
	sink := &flaky{n: map[string]int{}}
	addr := start(t, sink)
	c, _ := dial(t, addr, "dev-1", "token-dev-1")
	c.publish("teloro/v1/dev-2/telemetry", 1, batchJSON("dev-2", 1))
	time.Sleep(100 * time.Millisecond)
	if len(sink.n) != 0 {
		t.Fatal("cross-device publish stored")
	}
}

func TestRevokedWhileConnected(t *testing.T) {
	sink := &flaky{n: map[string]int{}}
	addr := start(t, sink)
	c, _ := dial(t, addr, "dev-9", "token-dev-9")
	c.subscribe(t, "teloro/v1/dev-9/ack")
	c.publish("teloro/v1/dev-9/telemetry", 1, batchJSON("dev-9", 1))
	if _, ok := c.next(); !ok {
		t.Fatal("no ack before revocation")
	}
	revoked.Store("dev-9", true)
	defer revoked.Delete("dev-9")
	c.publish("teloro/v1/dev-9/telemetry", 2, batchJSON("dev-9", 2))
	if p, ok := c.next(); ok {
		t.Fatalf("revoked device got %s", p)
	}
	if sink.n["dev-9/2"] != 0 {
		t.Fatal("revoked device's batch stored")
	}
	if _, rc := dial(t, addr, "dev-9", "token-dev-9"); rc == 0 {
		t.Fatal("revoked device reconnected")
	}
}
