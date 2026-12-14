package cli

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"frostroot/internal/pki"
)

// storeCertificate returns a self-signed certificate as a machine's store
// holds one, valid until notAfter, counted from the real clock because
// withWindowsRoots reads it.
func storeCertificate(t *testing.T, commonName string, isCA bool, notAfter time.Time) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: commonName},
		NotBefore:             notAfter.AddDate(-2, 0, 0),
		NotAfter:              notAfter,
		IsCA:                  isCA,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certificate, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return certificate
}

// guestBundleSubjects returns the subjects of the certificates the guest
// was sent as --ca-bundle's file, or nil when it was sent none.
func guestBundleSubjects(t *testing.T, build *windowsBuild) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(build.guest.dir, "trust", "ca-bundle.pem"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var subjects []string
	for rest := data; ; {
		var block *pem.Block
		if block, rest = pem.Decode(rest); block == nil {
			break
		}
		certificate, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		subjects = append(subjects, certificate.Subject.CommonName)
	}
	return subjects
}

// TestBuildOnWindowsHandsTheGuestThisPCsRoots: on a network that re-signs
// HTTPS with an authority Windows trusts, the guest's build trusts it too,
// with nothing exported by hand: the store's authorities cross as
// --ca-bundle's file would, an expired one and one that is no authority
// left out.
func TestBuildOnWindowsHandsTheGuestThisPCsRoots(t *testing.T) {
	build := newWindowsBuild(t, "valid.toml")
	later := time.Now().AddDate(1, 0, 0)
	build.app.windowsRoots = func() ([]*x509.Certificate, error) {
		return []*x509.Certificate{
			storeCertificate(t, "Inspection Root", true, later),
			storeCertificate(t, "Expired Root", true, time.Now().AddDate(-1, 0, 0)),
			storeCertificate(t, "Not An Authority", false, later),
		}, nil
	}
	if exitCode := build.app.Run([]string{"build"}); exitCode != exitSuccess {
		t.Fatalf("exit code = %d, stderr:\n%s", exitCode, build.stderr.String())
	}
	if got, want := guestBundleSubjects(t, build), []string{"Inspection Root"}; !slices.Equal(got, want) {
		t.Errorf("the guest trusts %q, want %q", got, want)
	}
	if !slices.Contains(build.guest.args, "--ca-bundle") {
		t.Errorf("the guest's build was not given --ca-bundle: %q", build.guest.args)
	}
	if want := "frostroot: the guest trusts this PC's 1 root certificates while it fetches"; !strings.Contains(build.stderr.String(), want) {
		t.Errorf("stderr lacks %q:\n%s", want, build.stderr.String())
	}
}

// TestBuildOnWindowsAddsTheRootsToCABundle: --ca-bundle's own
// certificates still cross, first, with the store's after them.
func TestBuildOnWindowsAddsTheRootsToCABundle(t *testing.T) {
	build := newWindowsBuild(t, "valid.toml")
	later := time.Now().AddDate(1, 0, 0)
	bundle := filepath.Join(t.TempDir(), "proxy.pem")
	if err := os.WriteFile(bundle, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: storeCertificate(t, "Bundle Root", true, later).Raw}), 0o644); err != nil {
		t.Fatal(err)
	}
	build.app.windowsRoots = func() ([]*x509.Certificate, error) {
		return []*x509.Certificate{storeCertificate(t, "Store Root", true, later)}, nil
	}
	if exitCode := build.app.Run([]string{"build", "--ca-bundle", bundle}); exitCode != exitSuccess {
		t.Fatalf("exit code = %d, stderr:\n%s", exitCode, build.stderr.String())
	}
	if got, want := guestBundleSubjects(t, build), []string{"Bundle Root", "Store Root"}; !slices.Equal(got, want) {
		t.Errorf("the guest trusts %q, want %q", got, want)
	}
}

// TestBuildOnWindowsWithoutTheStore: a store that cannot be read is a
// warning, and the build goes on with the guest's own roots; off Windows
// there is no store and nothing is said.
func TestBuildOnWindowsWithoutTheStore(t *testing.T) {
	for _, test := range []struct {
		name string
		err  error
		says string
	}{
		{"unreadable", errors.New("access denied"), "this PC's trusted root certificates could not be read, so the guest trusts only its own and --ca-bundle's: access denied"},
		{"no store", pki.ErrNoWindowsStore, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			build := newWindowsBuild(t, "valid.toml")
			build.app.windowsRoots = func() ([]*x509.Certificate, error) { return nil, test.err }
			if exitCode := build.app.Run([]string{"build"}); exitCode != exitSuccess {
				t.Fatalf("exit code = %d, stderr:\n%s", exitCode, build.stderr.String())
			}
			if got := guestBundleSubjects(t, build); got != nil {
				t.Errorf("the guest was sent %q", got)
			}
			if test.says != "" && !strings.Contains(build.stderr.String(), test.says) {
				t.Errorf("stderr lacks %q:\n%s", test.says, build.stderr.String())
			}
			if test.says == "" && strings.Contains(build.stderr.String(), "root certificates") {
				t.Errorf("stderr speaks of a store there is none of:\n%s", build.stderr.String())
			}
		})
	}
}

// TestBuildOnWindowsOfflineSendsNoRoots: an offline build fetches nothing,
// so the store does not cross.
func TestBuildOnWindowsOfflineSendsNoRoots(t *testing.T) {
	build := newOfflineWindowsBuild(t)
	read := false
	build.app.windowsRoots = func() ([]*x509.Certificate, error) {
		read = true
		return []*x509.Certificate{storeCertificate(t, "Store Root", true, time.Now().AddDate(1, 0, 0))}, nil
	}
	if exitCode := build.app.Run([]string{"build", "--offline"}); exitCode != exitSuccess {
		t.Fatalf("exit code = %d, stderr:\n%s", exitCode, build.stderr.String())
	}
	if read || bytes.Contains(build.stderr.Bytes(), []byte("root certificates")) {
		t.Errorf("an offline build read the store:\n%s", build.stderr.String())
	}
}
