//go:build !windows

package pki

import "crypto/x509"

// WindowsRootCertificates returns ErrNoWindowsStore: only Windows has the
// ROOT stores it reads.
func WindowsRootCertificates() ([]*x509.Certificate, error) {
	return nil, ErrNoWindowsStore
}
