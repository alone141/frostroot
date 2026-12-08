//go:build windows && e2e

package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"os"
	"strings"
	"testing"
)

// TestE2EStoreCertificateFindsTheIssuingRoot is the store check of
// scripts/e2e/windows-gui.sh, which runs it with "go test -tags e2e" or a
// test binary built so, as an administrator: it adds a root it made to the
// local machine's ROOT store, serves HTTPS on E2E_STORE_HOST with a leaf
// that root signed, and names the root's SHA-256 in E2E_STORE_ROOT_SHA256.
// What runs is the GUI's own code path, unfaked: pki.PresentedChain reads
// what the host presents and Windows' ROOT stores are read through
// crypt32, then the authority found is written as PEM as a page's "Use it"
// does. Without the variables it skips: nothing else sets up the store.
func TestE2EStoreCertificateFindsTheIssuingRoot(t *testing.T) {
	host := os.Getenv("E2E_STORE_HOST")
	want := strings.ToLower(os.Getenv("E2E_STORE_ROOT_SHA256"))
	if host == "" || want == "" {
		t.Skip("scripts/e2e/windows-gui.sh runs this, with E2E_STORE_HOST and E2E_STORE_ROOT_SHA256 set and its root in the store")
	}
	app := &App{GOOS: "windows", Getenv: os.Getenv}
	commands := newGuiCommands(app, nil)
	commands.dataDir = t.TempDir()

	offer, err := commands.StoreCertificate(context.Background(), host)
	if err != nil {
		t.Fatalf("StoreCertificate(%q): %v", host, err)
	}
	if !offer.Found {
		t.Fatalf("StoreCertificate(%q) found no authority: %s", host, offer.Problem)
	}
	if offer.SHA256 != want {
		t.Fatalf("StoreCertificate(%q) offered %s (%s), want the root the scenario added, %s", host, offer.SHA256, offer.Subject, want)
	}
	t.Logf("offered %s, issued by %s, %s to %s", offer.Subject, offer.Issuer, offer.NotBefore, offer.NotAfter)

	path, err := commands.SaveStoreCertificate(offer.SHA256)
	if err != nil {
		t.Fatalf("SaveStoreCertificate: %v", err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	block, rest := pem.Decode(content)
	if block == nil || block.Type != "CERTIFICATE" || len(strings.TrimSpace(string(rest))) != 0 {
		t.Fatalf("%s is not one PEM certificate:\n%s", path, content)
	}
	sum := sha256.Sum256(block.Bytes)
	if got := hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("%s holds %s, want %s", path, got, want)
	}
}
