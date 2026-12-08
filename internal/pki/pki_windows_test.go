//go:build windows

package pki

import "testing"

// TestWindowsRootCertificatesReadsTheRealStore: on a real Windows the ROOT
// stores open and hold at least one authority. Nothing of what they hold is
// checked; that is the machine's.
func TestWindowsRootCertificatesReadsTheRealStore(t *testing.T) {
	certificates, err := WindowsRootCertificates()
	if err != nil {
		t.Fatalf("WindowsRootCertificates = %v", err)
	}
	if len(certificates) == 0 {
		t.Skip("this Windows' ROOT stores hold no certificate Go reads, which a real machine's do")
	}
	t.Logf("%d certificates in the ROOT stores", len(certificates))
}
