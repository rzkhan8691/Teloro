package license

import (
	"crypto/ed25519"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestIssueVerify(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	start := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	tok, err := Issue(priv, FiveYearDevice("dev-42", "acme", "standard", "t1", start))
	if err != nil {
		t.Fatal(err)
	}
	c, err := Verify(pub, tok, start.AddDate(4, 11, 0), 0)
	if err != nil || c.Subject != "dev-42" {
		t.Fatalf("valid token rejected: %v", err)
	}
	if _, err := Verify(pub, tok, start.AddDate(5, 0, 1), 0); !errors.Is(err, ErrExpired) {
		t.Fatalf("want ErrExpired after 5 years, got %v", err)
	}
	if _, err := Verify(pub, tok, start.AddDate(5, 0, 1), 30*24*time.Hour); err != nil {
		t.Fatalf("grace period not honoured: %v", err)
	}
	if _, err := Verify(pub, tok, start.AddDate(0, 0, -1), 0); !errors.Is(err, ErrNotYet) {
		t.Fatalf("want ErrNotYet, got %v", err)
	}
}

func TestTamperRejected(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	tok, _ := Issue(priv, FiveYearDevice("dev-1", "acme", "standard", "t1", time.Now()))
	parts := strings.Split(tok, ".")
	forged := parts[0][:len(parts[0])-2] + "AA." + parts[1]
	if _, err := Verify(pub, forged, time.Now(), 0); err == nil {
		t.Fatal("tampered token accepted")
	}
	otherPub, _, _ := ed25519.GenerateKey(nil)
	if _, err := Verify(otherPub, tok, time.Now(), 0); !errors.Is(err, ErrSignature) {
		t.Fatalf("token from another key accepted: %v", err)
	}
}
