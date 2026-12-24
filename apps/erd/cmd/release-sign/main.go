// Command release-sign creates the updater signing key and signs release
// artifacts with Ed25519ph (SHA-512 prehash), the scheme the Wails updater
// verifies against the public key embedded in the app.
//
//	go run ./cmd/release-sign keygen <public-key-file> <private-key-file>
//	UPDATER_SIGNING_KEY=<base64 seed> go run ./cmd/release-sign sign <file>...
//
// sign writes <file>.sig next to each artifact: the base64 signature. The
// private key is the base64 32-byte seed; keep it in the
// UPDATER_SIGNING_KEY repository secret and nowhere in the repo.
package main

import (
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha512"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "release-sign:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: release-sign keygen <public> <private> | sign <file>...")
	}
	switch args[0] {
	case "keygen":
		if len(args) != 3 {
			return errors.New("usage: release-sign keygen <public-key-file> <private-key-file>")
		}
		return keygen(args[1], args[2])
	case "sign":
		seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(os.Getenv("UPDATER_SIGNING_KEY")))
		if err != nil || len(seed) != ed25519.SeedSize {
			return errors.New("UPDATER_SIGNING_KEY must be the base64 32-byte Ed25519 seed")
		}
		key := ed25519.NewKeyFromSeed(seed)
		for _, path := range args[1:] {
			if err := signFile(key, path); err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
		}
		return nil
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func keygen(publicPath, privatePath string) error {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	if err := os.WriteFile(privatePath, []byte(base64.StdEncoding.EncodeToString(private.Seed())+"\n"), 0o600); err != nil {
		return err
	}
	return os.WriteFile(publicPath, []byte(base64.StdEncoding.EncodeToString(public)+"\n"), 0o644)
}

// SignatureFor returns the Ed25519ph signature over the SHA-512 of r.
func SignatureFor(key ed25519.PrivateKey, r io.Reader) ([]byte, error) {
	hash := sha512.New()
	if _, err := io.Copy(hash, r); err != nil {
		return nil, err
	}
	return key.Sign(nil, hash.Sum(nil), &ed25519.Options{Hash: crypto.SHA512})
}

func signFile(key ed25519.PrivateKey, path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	signature, err := SignatureFor(key, file)
	if err != nil {
		return err
	}
	return os.WriteFile(path+".sig", []byte(base64.StdEncoding.EncodeToString(signature)+"\n"), 0o644)
}
