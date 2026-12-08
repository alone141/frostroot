package cli

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"frostroot/internal/gui"
)

// testNow is the instant the test certificates are judged at.
var testNow = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

// issued is a certificate made in a test, with its key.
type issued struct {
	certificate *x509.Certificate
	key         *ecdsa.PrivateKey
}

// issue makes a certificate for commonName, signed by parent, or by itself
// when parent is nil, valid a year either side of testNow.
func issue(t *testing.T, commonName string, isCA bool, parent *issued) issued {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: commonName, Organization: []string{"Test"}},
		NotBefore:             testNow.AddDate(-1, 0, 0),
		NotAfter:              testNow.AddDate(1, 0, 0),
		IsCA:                  isCA,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature,
	}
	if isCA {
		template.KeyUsage |= x509.KeyUsageCertSign
	} else {
		template.DNSNames = []string{commonName}
	}
	signer, signerKey := template, key
	if parent != nil {
		signer, signerKey = parent.certificate, parent.key
	}
	der, err := x509.CreateCertificate(rand.Reader, template, signer, &key.PublicKey, signerKey)
	if err != nil {
		t.Fatal(err)
	}
	certificate, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return issued{certificate: certificate, key: key}
}

// TestIssuingRoot: the root in the store that issued the top of a chain
// is found by its subject and by its signature; an unrelated store gives
// nothing, and of two roots with one subject the one whose key signed it.
func TestIssuingRoot(t *testing.T) {
	root := issue(t, "Proxy Root", true, nil)
	intermediate := issue(t, "Proxy Intermediate", true, &root)
	leaf := issue(t, "archive.ubuntu.com", false, &intermediate)
	impostor := issue(t, "Proxy Root", true, nil) // the same subject, another key
	unrelated := []*x509.Certificate{issue(t, "Public Root A", true, nil).certificate, issue(t, "Public Root B", true, nil).certificate}
	chain := []*x509.Certificate{leaf.certificate, intermediate.certificate}
	for _, test := range []struct {
		name  string
		chain []*x509.Certificate
		store []*x509.Certificate
		want  *x509.Certificate
	}{
		{"the root among others", chain, append([]*x509.Certificate{unrelated[0], root.certificate}, unrelated[1]), root.certificate},
		{"a root not in the store", chain, unrelated, nil},
		{"two roots of one subject", chain, []*x509.Certificate{impostor.certificate, root.certificate}, root.certificate},
		{"only the impostor", chain, []*x509.Certificate{impostor.certificate}, nil},
		{"a chain that ends in its root", append(chain, root.certificate), []*x509.Certificate{root.certificate}, root.certificate},
		{"no chain", nil, []*x509.Certificate{root.certificate}, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := issuingRoot(test.chain, test.store, testNow)
			if (got == nil) != (test.want == nil) || (got != nil && !got.Equal(test.want)) {
				t.Errorf("issuingRoot = %v, want %v", subjectOf(got), subjectOf(test.want))
			}
		})
	}
	if got := issuingRoot(chain, []*x509.Certificate{root.certificate}, testNow.AddDate(2, 0, 0)); got != nil {
		t.Errorf("issuingRoot of an expired root = %v, want none", subjectOf(got))
	}
}

// subjectOf names a certificate in a failure message.
func subjectOf(certificate *x509.Certificate) string {
	if certificate == nil {
		return "none"
	}
	return certificate.Subject.String()
}

// fakeRootStore is rootStore holding certificates made in the test.
type fakeRootStore struct {
	certificates []*x509.Certificate
	err          error
}

func (f fakeRootStore) RootCertificates() ([]*x509.Certificate, error) {
	return f.certificates, f.err
}

// TestGuiOffersTheStoresCertificate: on Windows, the authority in the
// store that issued what the failing host presents is offered with its
// subject, validity and fingerprint, and saved as PEM only once offered;
// elsewhere, and for a host that presents another chain, nothing is.
func TestGuiOffersTheStoresCertificate(t *testing.T) {
	root := issue(t, "Proxy Root", true, nil)
	leaf := issue(t, "archive.ubuntu.com", false, &root)
	app, commands := newGuiApp(t, &bytes.Buffer{}, &bytes.Buffer{})
	commands.clock = func() time.Time { return testNow }
	commands.rootStore = fakeRootStore{certificates: []*x509.Certificate{issue(t, "Public Root", true, nil).certificate, root.certificate}}
	asked := []string{}
	commands.readChain = func(_ context.Context, host string) ([]*x509.Certificate, error) {
		asked = append(asked, host)
		if host == "elsewhere.example:443" {
			return []*x509.Certificate{issue(t, "elsewhere.example", false, nil).certificate}, nil
		}
		return []*x509.Certificate{leaf.certificate}, nil
	}
	if offer, err := commands.StoreCertificate(t.Context(), "archive.ubuntu.com:443"); err != nil || offer.Found || offer.Problem == "" || len(asked) != 0 {
		t.Errorf("StoreCertificate on Linux = %+v, %v, asked %v; want nothing offered, no host asked", offer, err, asked)
	}
	app.GOOS = "windows"
	if _, err := commands.StoreCertificate(t.Context(), "archive.ubuntu.com/evil"); err == nil {
		t.Error("a host that is no host was asked")
	}
	if _, err := commands.SaveStoreCertificate(fingerprint(root.certificate)); err == nil {
		t.Error("a certificate never offered was saved")
	}
	offer, err := commands.StoreCertificate(t.Context(), "archive.ubuntu.com:443")
	if err != nil || !offer.Found || offer.Subject != root.certificate.Subject.String() || offer.SHA256 != fingerprint(root.certificate) || offer.NotAfter != root.certificate.NotAfter.UTC().Format(time.RFC3339) {
		t.Fatalf("StoreCertificate = %+v, %v; want the proxy's root", offer, err)
	}
	file, err := commands.SaveStoreCertificate(offer.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	block, rest := pem.Decode(content)
	if block == nil || block.Type != "CERTIFICATE" || !bytes.Equal(block.Bytes, root.certificate.Raw) || len(bytes.TrimSpace(rest)) != 0 {
		t.Errorf("%s holds %q, want the root alone, as PEM", file, content)
	}
	if offer, err := commands.StoreCertificate(t.Context(), "elsewhere.example:443"); err != nil || offer.Found || offer.Problem == "" {
		t.Errorf("StoreCertificate of a host the store did not sign for = %+v, %v; want nothing offered", offer, err)
	}
	commands.rootStore = fakeRootStore{err: errors.New("access denied")}
	if offer, err := commands.StoreCertificate(t.Context(), "archive.ubuntu.com:443"); err != nil || offer.Found || !strings.Contains(offer.Problem, "access denied") {
		t.Errorf("StoreCertificate with an unreadable store = %+v, %v; want it said", offer, err)
	}
}

// TestCertificateHost: the host a TLS failure names, from Go's error or
// from a build's lines as apt and Go print them, and none from anything
// else.
func TestCertificateHost(t *testing.T) {
	verification := &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}
	if got := certificateHost(&url.Error{Op: "Get", URL: "https://deb.example.org/dists/x/InRelease", Err: verification}); got != "deb.example.org:443" {
		t.Errorf("certificateHost of a fetch = %q, want deb.example.org:443", got)
	}
	if got := certificateHost(&url.Error{Op: "Get", URL: "https://mirror.example:8443/ubuntu", Err: verification}); got != "mirror.example:8443" {
		t.Errorf("certificateHost with a port = %q, want mirror.example:8443", got)
	}
	if got := certificateHost(&url.Error{Op: "Get", URL: "https://deb.example.org/", Err: errors.New("connection refused")}); got != "" {
		t.Errorf("certificateHost of another failure = %q, want none", got)
	}
	if got := certificateHost(fmt.Errorf("reading: %w", verification)); got != "" {
		t.Errorf("certificateHost without an address = %q, want none", got)
	}
	for _, test := range []struct {
		name  string
		lines []string
		want  string
	}{
		{"apt", []string{"Err:1 https://archive.ubuntu.com/ubuntu noble InRelease", "  Certificate verification failed: The certificate is NOT trusted. The certificate issuer is unknown.  Could not handshake: Error in the certificate verification. [IP: 1.2.3.4 443]"}, "archive.ubuntu.com:443"},
		{"go", []string{`frostroot: fetching https://pypi.org/simple/: Get "https://pypi.org/simple/": tls: failed to verify certificate: x509: certificate signed by unknown authority`}, "pypi.org:443"},
		{"no certificate", []string{"Err:1 https://archive.ubuntu.com/ubuntu noble InRelease", "  Could not resolve 'archive.ubuntu.com'"}, ""},
		{"a host that is no host", []string{"x509: certificate signed by unknown authority, https://exa`mple/"}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			watch := &certificateWatch{}
			report := watch.watching(func(gui.Event) {})
			for _, line := range test.lines {
				report(gui.Event{Kind: gui.EventNote, Text: line + "\n"})
			}
			if got := watch.failedHost(); got != test.want {
				t.Errorf("the host = %q, want %q", got, test.want)
			}
		})
	}
}
