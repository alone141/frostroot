//go:build windows

package pki

import (
	"crypto/x509"
	"fmt"
	"syscall"
	"unsafe"
)

// The arguments of crypt32's CertOpenStore for the local machine's ROOT
// store: the system store provider, the local machine's location, and that
// the store is opened to be read, and only if it is there.
const (
	certStoreProvSystemW        = 10
	certSystemStoreLocalMachine = 2 << 16
	certStoreReadOnlyFlag       = 0x00008000
	certStoreOpenExistingFlag   = 0x00004000
)

// rootStoreName is the system store of trusted root authorities.
const rootStoreName = "ROOT"

// maxStoreCertificates bounds how many certificates one store is read for:
// a machine's ROOT store holds tens.
const maxStoreCertificates = 100000

// WindowsRootCertificates returns the certificates in Windows' ROOT stores,
// the current user's and the local machine's, once each, in the order the
// stores list them: the authorities this machine trusts, those Group Policy
// put there among them. A certificate Go cannot parse is left out. It reads
// the stores and decides nothing about what they hold.
//
// It calls crypt32's CertOpenSystemStoreW, CertOpenStore,
// CertEnumCertificatesInStore and CertCloseStore through the standard
// library's syscall package, which loads crypt32.dll from the system
// directory alone, as crypto/x509 does to verify on Windows.
func WindowsRootCertificates() ([]*x509.Certificate, error) {
	storeName, err := syscall.UTF16PtrFromString(rootStoreName)
	if err != nil {
		return nil, err
	}
	userStore, err := syscall.CertOpenSystemStore(0, storeName)
	if err != nil {
		return nil, fmt.Errorf("opening the current user's ROOT store: %w", err)
	}
	defer func() { _ = syscall.CertCloseStore(userStore, 0) }() // read-only: closing cannot lose data
	machineStore, err := syscall.CertOpenStore(certStoreProvSystemW, 0, 0, certSystemStoreLocalMachine|certStoreReadOnlyFlag|certStoreOpenExistingFlag, uintptr(unsafe.Pointer(storeName)))
	if err != nil {
		return nil, fmt.Errorf("opening the local machine's ROOT store: %w", err)
	}
	defer func() { _ = syscall.CertCloseStore(machineStore, 0) }() // read-only: closing cannot lose data
	var certificates []*x509.Certificate
	seen := map[string]bool{}
	for _, store := range []syscall.Handle{userStore, machineStore} {
		var context *syscall.CertContext
		for range maxStoreCertificates {
			// Each call frees the context it is given and returns the next,
			// or nil and CRYPT_E_NOT_FOUND past the last, which is the end
			// of the store and no failure.
			context, _ = syscall.CertEnumCertificatesInStore(store, context)
			if context == nil {
				break
			}
			encoded := append([]byte(nil), unsafe.Slice(context.EncodedCert, context.Length)...)
			if seen[string(encoded)] {
				continue
			}
			seen[string(encoded)] = true
			certificate, parseErr := x509.ParseCertificate(encoded)
			if parseErr != nil {
				continue // one Go does not read is one frostroot cannot offer
			}
			certificates = append(certificates, certificate)
		}
		if context != nil {
			// The bound was reached: free the context the loop holds.
			_, _ = syscall.CertEnumCertificatesInStore(store, context)
		}
	}
	return certificates, nil
}
