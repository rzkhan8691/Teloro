// Package license issues and verifies Teloro activation tokens.
//
// A token is base64url(payload JSON) + "." + base64url(Ed25519 signature).
// Devices and on-prem servers embed only the public key, so they can check a
// token offline; only the Teloro license service holds the private key.
package license

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Kind distinguishes a device activation from an on-prem server license.
type Kind string

const (
	KindDevice   Kind = "device"
	KindPlatform Kind = "platform"
)

// Claims are the signed contents of a token.
type Claims struct {
	Kind       Kind      `json:"k"`
	Subject    string    `json:"sub"` // device ID or installation ID
	Customer   string    `json:"cus"`
	Plan       string    `json:"plan"`
	MaxDevices int       `json:"max,omitempty"` // platform licenses only
	IssuedAt   time.Time `json:"iat"`
	NotBefore  time.Time `json:"nbf"`
	ExpiresAt  time.Time `json:"exp"`
	TokenID    string    `json:"jti"`
}

var (
	ErrMalformed = errors.New("license: malformed token")
	ErrSignature = errors.New("license: bad signature")
	ErrExpired   = errors.New("license: expired")
	ErrNotYet    = errors.New("license: not yet valid")
)

var enc = base64.RawURLEncoding

// Issue signs claims with the private key.
func Issue(priv ed25519.PrivateKey, c Claims) (string, error) {
	if c.Subject == "" || c.Customer == "" || c.ExpiresAt.IsZero() {
		return "", errors.New("license: subject, customer and expiry are required")
	}
	if !c.ExpiresAt.After(c.NotBefore) {
		return "", errors.New("license: expiry must be after not-before")
	}
	p, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	sig := ed25519.Sign(priv, p)
	return enc.EncodeToString(p) + "." + enc.EncodeToString(sig), nil
}

// Verify checks the signature and validity window. grace lets an on-prem
// server keep working briefly after expiry while renewal is arranged.
func Verify(pub ed25519.PublicKey, token string, now time.Time, grace time.Duration) (Claims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return Claims{}, ErrMalformed
	}
	p, err1 := enc.DecodeString(parts[0])
	sig, err2 := enc.DecodeString(parts[1])
	if err1 != nil || err2 != nil {
		return Claims{}, ErrMalformed
	}
	if !ed25519.Verify(pub, p, sig) {
		return Claims{}, ErrSignature
	}
	var c Claims
	if err := json.Unmarshal(p, &c); err != nil {
		return Claims{}, fmt.Errorf("%w: %v", ErrMalformed, err)
	}
	if now.Before(c.NotBefore) {
		return c, ErrNotYet
	}
	if now.After(c.ExpiresAt.Add(grace)) {
		return c, ErrExpired
	}
	return c, nil
}

// FiveYearDevice is the standard prepaid activation: 5 years from start.
func FiveYearDevice(deviceID, customer, plan, tokenID string, start time.Time) Claims {
	return Claims{
		Kind: KindDevice, Subject: deviceID, Customer: customer, Plan: plan,
		IssuedAt: start, NotBefore: start, ExpiresAt: start.AddDate(5, 0, 0), TokenID: tokenID,
	}
}
