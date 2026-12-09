// Package pki reads the PEM certificate files a recipe names. It splits a
// file into one certificate each, because Debian's update-ca-certificates
// hashes the first certificate of a file and ignores the rest, and it
// re-encodes what it parsed so that what the image trusts is what frostroot
// understood. It also reads Windows' ROOT stores and the certificates a
// host presents, for a caller to compare. It verifies no chains and knows
// no policy.
package pki

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"time"
)

// Certificate is one certificate read from a recipe's file.
type Certificate struct {
	PEM      []byte    // the certificate re-encoded, one block, newline-terminated
	Subject  string    // as x509 renders it, for messages
	NotAfter time.Time // when it stops being valid
	IsCA     bool      // whether it is a certificate authority
}

// Errors of certificate reading. Compare with errors.Is.
var (
	// ErrNoCertificate means the file holds no PEM CERTIFICATE block.
	ErrNoCertificate = errors.New("no certificate in this file")
	// ErrInsecureRedirect means an https server answered with a redirect
	// to an address that is not https, which CheckRedirect refuses.
	ErrInsecureRedirect = errors.New("refusing a redirect from https to an address that is not https")
	// ErrPrivateKey means the file holds a private key. Saying so is worth
	// more than "no certificate": it is the mistake people make, and the
	// file should not have been handed out at all.
	ErrPrivateKey = errors.New("this is a private key, not a certificate")
	// ErrNoWindowsStore means WindowsRootCertificates was asked off
	// Windows.
	ErrNoWindowsStore = errors.New("only Windows has the certificate store frostroot reads")
	// errChainRead ends a handshake once the server's certificates are
	// read, before anything is sent over the connection.
	errChainRead = errors.New("the certificates are read")
)

// certificateBlockType is the PEM type of a certificate. "X509 CERTIFICATE"
// is an old spelling of the same thing and some tools still write it.
const (
	certificateBlockType    = "CERTIFICATE"
	oldCertificateBlockType = "X509 CERTIFICATE"
)

// ParseCertificates returns every certificate in a PEM file, in the order
// the file lists them. Anything that is not a certificate block is skipped,
// except a private key, which is an error: a file that holds one was not
// meant to be shared. A file with no certificate at all is ErrNoCertificate.
func ParseCertificates(data []byte) ([]Certificate, error) {
	var certificates []Certificate
	rest := data
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		switch block.Type {
		case certificateBlockType, oldCertificateBlockType:
			parsed, err := x509.ParseCertificate(block.Bytes)
			if err != nil {
				return nil, fmt.Errorf("certificate %d: %w", len(certificates)+1, err)
			}
			certificates = append(certificates, Certificate{
				// Re-encoded rather than copied out of the file, so that
				// trailing text, CRLF and an odd line width cannot change
				// what lands in the image.
				PEM:      pem.EncodeToMemory(&pem.Block{Type: certificateBlockType, Bytes: parsed.Raw}),
				Subject:  parsed.Subject.String(),
				NotAfter: parsed.NotAfter,
				IsCA:     parsed.IsCA,
			})
		default:
			if isPrivateKeyBlock(block.Type) {
				return nil, ErrPrivateKey
			}
		}
	}
	if len(certificates) == 0 {
		return nil, ErrNoCertificate
	}
	return certificates, nil
}

// ReadBundle reads a PEM file of certificate authorities and returns them
// re-encoded, one block each. It is what --ca-bundle names: a file the build
// trusts while it fetches, and nothing else. Failing here rather than at the
// first fetch is the point — a bundle that is a private key, or not a
// certificate at all, is worth saying before a build starts.
func ReadBundle(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	certificates, err := ParseCertificates(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return Concatenate(certificates), nil
}

// Concatenate joins certificates into one PEM file, in order.
func Concatenate(certificates []Certificate) []byte {
	var bundle []byte
	for _, certificate := range certificates {
		bundle = append(bundle, certificate.PEM...)
	}
	return bundle
}

// SystemPoolWith returns the host's root certificates with extra appended.
// Empty extra returns the system pool alone. The extra certificates are
// added to the public roots rather than used instead of them, so a network
// that inspects only some hosts still verifies the rest.
func SystemPoolWith(extraPEM []byte) (*x509.CertPool, error) {
	pool, err := x509.SystemCertPool()
	if err != nil {
		return nil, fmt.Errorf("reading the host's root certificates: %w", err)
	}
	if len(extraPEM) == 0 {
		return pool, nil
	}
	if !pool.AppendCertsFromPEM(extraPEM) {
		return nil, ErrNoCertificate
	}
	return pool, nil
}

// tlsHandshakeTimeout bounds one TLS handshake, verification included. The
// default transport's 10 seconds is too short on Windows: there Go asks
// Windows' own chain builder first, and for a certificate whose root Windows
// does not hold, Windows tries to fetch its root list from Windows Update.
// On a network that blocks Windows Update, as a teaching lab behind TLS
// inspection may, that wait was measured at 15 seconds on a Windows 10 1809
// machine, once per process; the first index or key fetch then timed out
// before Windows gave up, even for a certificate --ca-bundle names. Thirty
// seconds lets it give up and the verification finish, and still bounds the
// handshake; a caller's context cancels it sooner.
const tlsHandshakeTimeout = 30 * time.Second

// Transport returns a transport that verifies against pool, keeping
// everything else the default one does, the proxy environment above all,
// except that a handshake may take tlsHandshakeTimeout. A nil pool verifies
// against the host's roots.
//
// insecure verifies nothing: any certificate is accepted, from anyone, and
// pool is not consulted. It is what --insecure asks for, on a network whose
// authority the person does not have, and it is the whole of what the flag
// gives up: whoever is on the path can answer as any server.
func Transport(pool *x509.CertPool, insecure bool) *http.Transport {
	transport, isTransport := http.DefaultTransport.(*http.Transport)
	if !isTransport {
		return &http.Transport{Proxy: http.ProxyFromEnvironment, TLSClientConfig: tlsConfig(pool, insecure), TLSHandshakeTimeout: tlsHandshakeTimeout}
	}
	clone := transport.Clone()
	clone.TLSHandshakeTimeout = tlsHandshakeTimeout
	// Always frostroot's own configuration, with the host's roots too: the
	// TLS 1.2 floor is then the project's on every path, not Go's default.
	clone.TLSClientConfig = tlsConfig(pool, insecure)
	return clone
}

// maxRedirects is how many redirects a client follows, which is Go's own
// limit for a client without a CheckRedirect.
const maxRedirects = 10

// CheckRedirect is the CheckRedirect of every client frostroot makes. It
// follows redirects as Go does by default, up to maxRedirects, but never
// from https to anything else: a server, or whoever answers as one, that
// sends an https request on to http would hand the rest of the exchange to
// anyone on the path. The error wraps ErrInsecureRedirect and names the
// host only, since an address may carry credentials.
func CheckRedirect(request *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	if len(via) > 0 && via[len(via)-1].URL.Scheme == "https" && request.URL.Scheme != "https" {
		return fmt.Errorf("%w: %s sent the request on to %s://%s", ErrInsecureRedirect, via[len(via)-1].URL.Host, request.URL.Scheme, request.URL.Host)
	}
	return nil
}

// PresentedChain returns the certificates host, a host and port, presents
// on a TLS connection, in the order it presents them, without verifying
// them: what a network that re-signs HTTPS puts in place of the server's.
// It connects as Transport's clients do, through the proxy the environment
// names, and ends the handshake as soon as the certificates are read, before
// it completes, so that no request and nothing else is sent, and nothing
// the server says is trusted. It is for finding which authority a machine
// already trusts signed them; ctx bounds it.
func PresentedChain(ctx context.Context, host string) ([]*x509.Certificate, error) {
	var chain []*x509.Certificate
	transport := Transport(nil, true)
	transport.DisableKeepAlives = true
	config := transport.TLSClientConfig.Clone()
	config.VerifyConnection = func(state tls.ConnectionState) error {
		chain = state.PeerCertificates
		return errChainRead
	}
	transport.TLSClientConfig = config
	defer transport.CloseIdleConnections()
	request, err := http.NewRequestWithContext(ctx, http.MethodHead, (&url.URL{Scheme: "https", Host: host, Path: "/"}).String(), nil)
	if err != nil {
		return nil, err
	}
	response, err := transport.RoundTrip(request)
	if err == nil {
		// Unreachable: the handshake always ends before the request.
		_ = response.Body.Close() // a body nobody reads
		return nil, fmt.Errorf("%s answered before its certificates were read", host)
	}
	if len(chain) == 0 {
		return nil, err
	}
	return chain, nil
}

// tlsConfig is the client configuration for pool, or for no verification.
func tlsConfig(pool *x509.CertPool, insecure bool) *tls.Config {
	return &tls.Config{RootCAs: pool, InsecureSkipVerify: insecure, MinVersion: tls.VersionTLS12}
}

// isPrivateKeyBlock reports whether a PEM block type names a private key.
// The spellings are openssl's, across the formats it writes.
func isPrivateKeyBlock(blockType string) bool {
	switch blockType {
	case "PRIVATE KEY", "RSA PRIVATE KEY", "EC PRIVATE KEY", "DSA PRIVATE KEY", "ENCRYPTED PRIVATE KEY", "OPENSSH PRIVATE KEY":
		return true
	default:
		return false
	}
}
