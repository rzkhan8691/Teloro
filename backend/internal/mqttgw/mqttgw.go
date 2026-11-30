// Package mqttgw is Teloro's device gateway over MQTT 3.1.1 / 5, built on
// the embedded mochi-mqtt broker.
//
// Topics (per device, enforced by ACL):
//
//	teloro/v1/{id}/telemetry   device -> cloud   batch JSON (QoS 1)
//	teloro/v1/{id}/ack         cloud -> device   {"ack":N,"dup":true} once stored,
//	                                             {"ack":N,"err":"retry"|"rejected"} otherwise
//
// Credentials: username = device ID, password = activation token. The same
// store-and-forward contract as HTTP applies: the ack is published only
// after the batch is durably stored, and a device keeps a batch until then.
package mqttgw

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	mqtt "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/listeners"
	"github.com/mochi-mqtt/server/v2/packets"

	"github.com/rzkhan8691/teloro/backend/internal/ingest"
)

// Authenticate checks a device's credentials and returns its device ID.
type Authenticate func(username, password string) (deviceID string, ok bool)

// Gateway is an MQTT broker restricted to Teloro devices.
type Gateway struct {
	Server *mqtt.Server
}

type Config struct {
	Addr         string // e.g. ":1883" (TLS terminates at the load balancer, or set TLS on a listener)
	Auth         Authenticate
	Store        ingest.Storer
	StoreTimeout time.Duration // default 10s
	// Optional session callbacks (console online status).
	OnConnect    func(device string)
	OnDisconnect func(device string)
	Logger       *slog.Logger
}

const prefix = "teloro/v1/"

// New builds and configures the broker. Call Serve to start it.
func New(cfg Config) (*Gateway, error) {
	if cfg.StoreTimeout == 0 {
		cfg.StoreTimeout = 10 * time.Second
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(nopWriter{}, nil))
	}
	s := mqtt.New(&mqtt.Options{InlineClient: true, Logger: cfg.Logger})
	h := &hook{cfg: cfg, srv: s, tokens: map[*mqtt.Client]string{}}
	if err := s.AddHook(h, nil); err != nil {
		return nil, err
	}
	if err := s.AddListener(listeners.NewTCP(listeners.Config{ID: "devices", Address: cfg.Addr})); err != nil {
		return nil, err
	}
	return &Gateway{Server: s}, nil
}

// Serve starts accepting connections (non-blocking).
func (g *Gateway) Serve() error { return g.Server.Serve() }

// Close disconnects all clients and stops the listener.
func (g *Gateway) Close() error { return g.Server.Close() }

// Clients returns the number of connected devices.
func (g *Gateway) Clients() int { return g.Server.Clients.Len() - 1 } // minus the inline client

type nopWriter struct{}

func (nopWriter) Write(p []byte) (int, error) { return len(p), nil }

type hook struct {
	mqtt.HookBase
	cfg Config
	srv *mqtt.Server

	mu     sync.Mutex
	tokens map[*mqtt.Client]string // credentials, re-checked on every publish
}

func (h *hook) ID() string { return "teloro-devices" }

func (h *hook) Provides(b byte) bool {
	return bytes.Contains([]byte{mqtt.OnConnectAuthenticate, mqtt.OnACLCheck, mqtt.OnPublish,
		mqtt.OnSessionEstablished, mqtt.OnDisconnect}, []byte{b})
}

func (h *hook) OnConnectAuthenticate(cl *mqtt.Client, pk packets.Packet) bool {
	user := string(pk.Connect.Username)
	dev, ok := h.cfg.Auth(user, string(pk.Connect.Password))
	// The client ID must be the device ID, so a reconnect takes over the
	// device's previous session instead of running beside it.
	ok = ok && dev == user && user != "" && cl.ID == user && !strings.ContainsAny(user, "/+#")
	if ok {
		h.mu.Lock()
		h.tokens[cl] = string(pk.Connect.Password)
		h.mu.Unlock()
	}
	return ok
}

func (h *hook) OnSessionEstablished(cl *mqtt.Client, pk packets.Packet) {
	if h.cfg.OnConnect != nil && !cl.Net.Inline {
		h.cfg.OnConnect(string(cl.Properties.Username))
	}
}

func (h *hook) OnDisconnect(cl *mqtt.Client, err error, expire bool) {
	h.mu.Lock()
	delete(h.tokens, cl)
	h.mu.Unlock()
	if h.cfg.OnDisconnect == nil || cl.Net.Inline {
		return
	}
	// Skip when a newer session for the same device has already taken over.
	if cur, ok := h.srv.Clients.Get(cl.ID); ok && cur != cl && !cur.Closed() {
		return
	}
	h.cfg.OnDisconnect(string(cl.Properties.Username))
}

// A device may only publish and subscribe below its own topic prefix.
func (h *hook) OnACLCheck(cl *mqtt.Client, topic string, write bool) bool {
	dev := string(cl.Properties.Username)
	if write {
		return topic == prefix+dev+"/telemetry"
	}
	return topic == prefix+dev+"/ack"
}

type ackMsg struct {
	ingest.Ack
	Err string `json:"err,omitempty"`
}

func (h *hook) OnPublish(cl *mqtt.Client, pk packets.Packet) (packets.Packet, error) {
	if cl.Net.Inline {
		return pk, nil
	}
	dev := string(cl.Properties.Username)
	if pk.TopicName != prefix+dev+"/telemetry" {
		return pk, packets.ErrRejectPacket
	}
	// An activation can be revoked, or expire, while the session is open.
	h.mu.Lock()
	tok := h.tokens[cl]
	h.mu.Unlock()
	if d, ok := h.cfg.Auth(dev, tok); !ok || d != dev {
		h.srv.DisconnectClient(cl, packets.ErrNotAuthorized)
		return pk, packets.ErrRejectPacket
	}
	ctx, cancel := context.WithTimeout(context.Background(), h.cfg.StoreTimeout)
	defer cancel()
	ack, err := ingest.Process(ctx, h.cfg.Store, dev, pk.Payload)
	msg := ackMsg{Ack: ack}
	var bad ingest.BadBatchError
	switch {
	case err == nil:
	case errors.As(err, &bad), errors.Is(err, ingest.ErrForbidden):
		msg.Err = "rejected"
		msg.Seq = seqOf(pk.Payload)
	default:
		msg.Err = "retry"
		msg.Seq = seqOf(pk.Payload)
	}
	b, _ := json.Marshal(msg)
	h.srv.Publish(prefix+dev+"/ack", b, false, 0)
	if msg.Err == "retry" {
		// No PUBACK either, so standard MQTT clients also redeliver.
		return pk, packets.ErrRejectPacket
	}
	// PUBACK follows. The ACL lets no one subscribe to device telemetry, so
	// routing the packet onwards delivers it nowhere; never retain it.
	pk.FixedHeader.Retain = false
	return pk, nil
}

func seqOf(payload []byte) uint64 {
	var v struct {
		S uint64 `json:"s"`
	}
	json.Unmarshal(payload, &v)
	return v.S
}
