package cli

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"time"

	"frostroot/internal/pki"
)

// withWindowsRoots returns bundle, --ca-bundle's certificates, with the
// authorities this Windows machine trusts appended: what the guest of a
// build on Windows trusts while it fetches. frostroot.exe's own fetches
// verify against Windows' store already, as Go does on Windows; the guest
// is Linux and knows only its own roots, so on a network that re-signs
// HTTPS, a source the form had just read failed in the guest's build
// until its authority was exported by hand. The bundle, like
// --ca-bundle's, reaches neither the image nor the lock, so a build with
// it writes the bytes a build without it would.
//
// A store that cannot be read costs the guest those authorities and the
// build nothing: it is said, and bundle is returned as it was. A
// certificate that has expired, or that says it is no authority, is left
// out, as one no chain could end in.
func (a *App) withWindowsRoots(out sink, bundle []byte) []byte {
	read := a.windowsRoots
	if read == nil {
		read = pki.WindowsRootCertificates
	}
	certificates, err := read()
	if errors.Is(err, pki.ErrNoWindowsStore) {
		return bundle
	}
	if err != nil {
		out.Note(fmt.Sprintf("frostroot: this PC's trusted root certificates could not be read, so the guest trusts only its own and --ca-bundle's: %v\n", err))
		return bundle
	}
	now := time.Now()
	added := 0
	combined := append([]byte(nil), bundle...)
	for _, certificate := range certificates {
		if !isUsableAuthority(certificate, now) {
			continue
		}
		combined = append(combined, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificate.Raw})...)
		added++
	}
	if added == 0 {
		return bundle
	}
	out.Note(fmt.Sprintf("frostroot: the guest trusts this PC's %d root certificates while it fetches, as frostroot.exe does; none of them reaches the image or the lock\n", added))
	return combined
}

// isUsableAuthority reports whether a certificate of the store can end a
// chain at now: one that has not expired, and that is an authority or, as
// old roots written before basic constraints were, says nothing either way.
func isUsableAuthority(certificate *x509.Certificate, now time.Time) bool {
	if now.After(certificate.NotAfter) {
		return false
	}
	return certificate.IsCA || !certificate.BasicConstraintsValid
}
