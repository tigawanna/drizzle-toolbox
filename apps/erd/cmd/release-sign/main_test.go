package main

import (
	"bytes"
	"crypto"
	"crypto/ed25519"
	"crypto/sha512"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestKeygenAndSignProduceVerifiableSignatures(t *testing.T) {
	dir := t.TempDir()
	publicPath, privatePath := filepath.Join(dir, "pub.txt"), filepath.Join(dir, "key.txt")
	if err := run([]string{"keygen", publicPath, privatePath}); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(privatePath); info.Mode().Perm() != 0o600 {
		t.Fatalf("private key mode %v", info.Mode().Perm())
	}
	seed, _ := os.ReadFile(privatePath)
	t.Setenv("UPDATER_SIGNING_KEY", strings.TrimSpace(string(seed)))

	artifact := filepath.Join(dir, "assets-toolbox-linux-amd64")
	payload := bytes.Repeat([]byte("binary"), 1000)
	if err := os.WriteFile(artifact, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"sign", artifact}); err != nil {
		t.Fatal(err)
	}

	publicText, _ := os.ReadFile(publicPath)
	public, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(string(publicText)))
	sigText, _ := os.ReadFile(artifact + ".sig")
	signature, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sigText)))
	digest := sha512.Sum512(payload)
	if err := ed25519.VerifyWithOptions(public, digest[:], signature, &ed25519.Options{Hash: crypto.SHA512}); err != nil {
		t.Fatalf("signature does not verify: %v", err)
	}
}

func TestSignRequiresKey(t *testing.T) {
	t.Setenv("UPDATER_SIGNING_KEY", "")
	if err := run([]string{"sign", "x"}); err == nil {
		t.Fatal("sign without a key should fail")
	}
}
