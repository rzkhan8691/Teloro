// Command teloro-license manages signing keys and issues activation tokens.
//
//	teloro-license keygen -out keys/            # writes license.key + license.pub
//	teloro-license device -key keys/license.key -device dev-1 -customer acme [-years 5]
//	teloro-license verify -pub keys/license.pub -token <token>
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rzkhan8691/teloro/backend/internal/license"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "keygen":
		err = keygen(os.Args[2:])
	case "device":
		err = device(os.Args[2:])
	case "fleet":
		err = fleet(os.Args[2:])
	case "verify":
		err = verify(os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: teloro-license keygen|device|fleet|verify [flags]")
	os.Exit(2)
}

func keygen(args []string) error {
	fs := flag.NewFlagSet("keygen", flag.ExitOnError)
	out := fs.String("out", ".", "output directory")
	fs.Parse(args)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(*out, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(*out, "license.key"), []byte(hex.EncodeToString(priv)+"\n"), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(*out, "license.pub"), []byte(hex.EncodeToString(pub)+"\n"), 0o644); err != nil {
		return err
	}
	fmt.Println("wrote", filepath.Join(*out, "license.key"), "and license.pub; keep license.key in a KMS/HSM in production")
	return nil
}

func readHexKey(path string, size int) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	k, err := hex.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(k) != size {
		return nil, fmt.Errorf("%s: not a valid key", path)
	}
	return k, nil
}

func device(args []string) error {
	fs := flag.NewFlagSet("device", flag.ExitOnError)
	keyPath := fs.String("key", "license.key", "private key file")
	dev := fs.String("device", "", "device ID")
	cus := fs.String("customer", "", "customer ID")
	plan := fs.String("plan", "standard", "plan name")
	years := fs.Int("years", 5, "activation length in years")
	fs.Parse(args)
	priv, err := readHexKey(*keyPath, ed25519.PrivateKeySize)
	if err != nil {
		return err
	}
	id := make([]byte, 8)
	rand.Read(id)
	c := license.FiveYearDevice(*dev, *cus, *plan, base64.RawURLEncoding.EncodeToString(id), time.Now().UTC())
	c.ExpiresAt = c.NotBefore.AddDate(*years, 0, 0)
	tok, err := license.Issue(priv, c)
	if err != nil {
		return err
	}
	fmt.Println(tok)
	return nil
}

// fleet issues tokens for n simulated devices as CSV lines "id,token".
func fleet(args []string) error {
	fs := flag.NewFlagSet("fleet", flag.ExitOnError)
	keyPath := fs.String("key", "license.key", "private key file")
	n := fs.Int("n", 500, "number of devices")
	prefix := fs.String("prefix", "SIM", "device ID prefix")
	cus := fs.String("customer", "simulation", "customer ID")
	fs.Parse(args)
	priv, err := readHexKey(*keyPath, ed25519.PrivateKeySize)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	for i := 1; i <= *n; i++ {
		id := fmt.Sprintf("%s-%04d", *prefix, i)
		tok, err := license.Issue(priv, license.FiveYearDevice(id, *cus, "standard", fmt.Sprintf("%s-t", id), now))
		if err != nil {
			return err
		}
		fmt.Printf("%s,%s\n", id, tok)
	}
	return nil
}

func verify(args []string) error {
	fs := flag.NewFlagSet("verify", flag.ExitOnError)
	pubPath := fs.String("pub", "license.pub", "public key file")
	tok := fs.String("token", "", "token to verify")
	fs.Parse(args)
	pub, err := readHexKey(*pubPath, ed25519.PublicKeySize)
	if err != nil {
		return err
	}
	c, err := license.Verify(pub, *tok, time.Now(), 0)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(c)
}
