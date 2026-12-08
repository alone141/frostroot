package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"frostroot/internal/gui"
	"frostroot/internal/pki"
)

// rootStore is the store of authorities this machine trusts, which a page
// offers one of after a certificate failure.
type rootStore interface {
	// RootCertificates returns the store's certificates.
	RootCertificates() ([]*x509.Certificate, error)
}

// windowsRootStore is rootStore answered by Windows' ROOT stores, the
// current user's and the local machine's.
type windowsRootStore struct{}

// RootCertificates implements rootStore.
func (windowsRootStore) RootCertificates() ([]*x509.Certificate, error) {
	return pki.WindowsRootCertificates()
}

// chainTimeout bounds the one connection that reads a host's chain.
const chainTimeout = 30 * time.Second

// certificateHostPattern is a host a chain is read from: a name or an
// address, and a port, which no shell or URL can be smuggled through.
var certificateHostPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,252}(:[0-9]{1,5})?$`)

// certificateHost returns the host, with its port, of the HTTPS address
// whose certificate err did not trust, or "" when err names none.
func certificateHost(err error) string {
	var urlErr *url.Error
	if !isCertificateFailure(err) || !errors.As(err, &urlErr) {
		return ""
	}
	parsed, parseErr := url.Parse(urlErr.URL)
	if parseErr != nil || parsed.Scheme != "https" {
		return ""
	}
	return hostWithPort(parsed.Host)
}

// hostWithPort returns host with 443 when it names no port, or "" when it
// is no host a chain is read from.
func hostWithPort(host string) string {
	if _, _, err := net.SplitHostPort(host); err != nil {
		host = net.JoinHostPort(host, "443")
	}
	if !certificateHostPattern.MatchString(host) {
		return ""
	}
	return host
}

// The words of a certificate that was not trusted, as apt and Go say them
// in a build's lines, and the HTTPS address a line names.
var (
	certificateFailureWords = regexp.MustCompile(`Certificate verification failed|x509: certificate|tls: failed to verify certificate`)
	httpsAddress            = regexp.MustCompile(`https://([A-Za-z0-9][A-Za-z0-9.-]*(?::[0-9]{1,5})?)[/\s]`)
)

// certificateWatch notes, in a build's lines, a certificate that was not
// trusted and the host it was presented by: the line that says so, or the
// one before it, which is where apt names the address it failed on. A build
// in the guest crosses only as lines and an exit code, so its lines are the
// only place to see it.
type certificateWatch struct {
	mutex    sync.Mutex
	lastHost string
	host     string
}

// watching returns report, which shows the watch every line it tells.
func (w *certificateWatch) watching(report func(gui.Event)) func(gui.Event) {
	return func(event gui.Event) {
		if event.Text != "" {
			for line := range strings.SplitSeq(event.Text, "\n") {
				w.see(line)
			}
		}
		report(event)
	}
}

// failedHost returns the host whose certificate a line said was not
// trusted, or "".
func (w *certificateWatch) failedHost() string {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	return w.host
}

// see reads one line.
func (w *certificateWatch) see(line string) {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	found := httpsAddress.FindStringSubmatch(line + " ")
	if certificateFailureWords.MatchString(line) && w.host == "" {
		if found != nil {
			w.host = hostWithPort(found[1])
		} else {
			w.host = w.lastHost
		}
	}
	if found != nil {
		w.lastHost = hostWithPort(found[1])
	}
}

// issuingRoot returns the certificate of store that issued the top of
// chain, the last certificate a server presented: one whose subject is that
// certificate's issuer and whose key verifies its signature, a name alone
// being anyone's to copy. Of several, the one valid at now that lasts the
// longest. nil when the store holds none.
func issuingRoot(chain, store []*x509.Certificate, now time.Time) *x509.Certificate {
	if len(chain) == 0 {
		return nil
	}
	top := chain[len(chain)-1]
	var found *x509.Certificate
	for _, candidate := range store {
		if !bytes.Equal(candidate.RawSubject, top.RawIssuer) || top.CheckSignatureFrom(candidate) != nil {
			continue
		}
		if now.Before(candidate.NotBefore) || now.After(candidate.NotAfter) {
			continue
		}
		if found == nil || candidate.NotAfter.After(found.NotAfter) {
			found = candidate
		}
	}
	return found
}

// fingerprint is a certificate's SHA-256, as hex.
func fingerprint(certificate *x509.Certificate) string {
	digest := sha256.Sum256(certificate.Raw)
	return hex.EncodeToString(digest[:])
}

// StoreCertificate implements gui.Commands: the chain host presents is read,
// with one connection that verifies nothing and sends nothing, and the
// authority in this machine's store that issued it is offered. Nothing is
// trusted for it: the certificate offered is one the machine trusts
// already, and it is used only once the person chooses it.
func (c *guiCommands) StoreCertificate(ctx context.Context, host string) (gui.StoreCertificate, error) {
	offer := gui.StoreCertificate{Host: host}
	if c.app.GOOS != "windows" {
		offer.Problem = "only Windows has a certificate store frostroot reads"
		return offer, nil
	}
	if hostWithPort(host) != host {
		return offer, fmt.Errorf("%q is no host a certificate is read from", host)
	}
	chainCtx, cancel := context.WithTimeout(ctx, chainTimeout)
	defer cancel()
	chain, err := c.presentedChain(chainCtx, host)
	if err != nil {
		offer.Problem = fmt.Sprintf("could not read the certificates %s presents: %v", host, err)
		return offer, nil
	}
	store := c.rootStore
	if store == nil {
		store = windowsRootStore{}
	}
	roots, err := store.RootCertificates()
	if err != nil {
		offer.Problem = fmt.Sprintf("could not read this PC's certificate store: %v", err)
		return offer, nil
	}
	root := issuingRoot(chain, roots, c.now())
	if root == nil {
		offer.Problem = fmt.Sprintf("this PC's certificate store holds no authority that issued what %s presents", host)
		return offer, nil
	}
	offer.Found = true
	offer.Subject, offer.Issuer = root.Subject.String(), root.Issuer.String()
	offer.NotBefore, offer.NotAfter = root.NotBefore.UTC().Format(time.RFC3339), root.NotAfter.UTC().Format(time.RFC3339)
	offer.SHA256 = fingerprint(root)
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.storeOffers[offer.SHA256] = root
	return offer, nil
}

// storeCertificatesDirName is the folder under the data directory a
// certificate taken from the store is written to as PEM, for the page to
// use as it uses a file the person chose.
const storeCertificatesDirName = "certificates"

// SaveStoreCertificate implements gui.Commands: the certificate
// StoreCertificate offered with this fingerprint is written as PEM under the
// data directory, and its path is returned, which the page then uses as it
// uses a file chosen with the picker. It changes no recipe.
func (c *guiCommands) SaveStoreCertificate(sha256Hex string) (string, error) {
	c.mutex.Lock()
	root := c.storeOffers[sha256Hex]
	c.mutex.Unlock()
	if root == nil {
		return "", errors.New("that certificate was not offered from this PC's store")
	}
	if c.dataDir == "" {
		return "", errors.New("there is nowhere to write the certificate: neither LOCALAPPDATA, XDG_DATA_HOME nor HOME is an absolute path")
	}
	dir := filepath.Join(c.dataDir, storeCertificatesDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "store-"+sha256Hex[:16]+".pem")
	content := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: root.Raw}))
	if err := writeFileAtomically(path, content); err != nil {
		return "", err
	}
	return path, nil
}

// presentedChain reads the chain host presents: the guiCommands' own, a
// test's, or pki's.
func (c *guiCommands) presentedChain(ctx context.Context, host string) ([]*x509.Certificate, error) {
	if c.readChain != nil {
		return c.readChain(ctx, host)
	}
	return pki.PresentedChain(ctx, host)
}

// now is the guiCommands' clock.
func (c *guiCommands) now() time.Time {
	if c.clock != nil {
		return c.clock()
	}
	return time.Now()
}
