package remote

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"
)

// guestLockPath is the lock the pinned guest image was built from.
const guestLockPath = "../../guest/frostroot.lock"

// TestGuestPinMatchesGuestLock fails when guest/frostroot.lock changes and
// the pin does not: the pinned image was built from the old lock, and the
// release, which rebuilds the guest from the new one, could not publish
// it.
func TestGuestPinMatchesGuestLock(t *testing.T) {
	lock, err := os.ReadFile(guestLockPath)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(lock)
	if got := hex.EncodeToString(digest[:]); got != Guest.LockSHA256 {
		t.Errorf("SHA-256 of %s = %s, but Guest.LockSHA256 is %s; run scripts/guest-image.sh on Linux and put the values it prints into guestpin.go", guestLockPath, got, Guest.LockSHA256)
	}
}

// TestGuestPinIsWellFormed checks the pin's shape, which the release and
// guest fetch both rely on. The image's own values are either all unset,
// before scripts/guest-image.sh has measured them, or all well-formed.
func TestGuestPinIsWellFormed(t *testing.T) {
	lowerHex := regexp.MustCompile(`^[0-9a-f]{64}$`)
	if !lowerHex.MatchString(Guest.LockSHA256) {
		t.Errorf("Guest.LockSHA256 = %q, want 64 lower-case hex digits", Guest.LockSHA256)
	}
	measured := Guest.CompressedSize != 0 || Guest.Size != 0 || Guest.CompressedSHA256 != "" || Guest.SHA256 != ""
	if measured {
		for name, digest := range map[string]string{
			"CompressedSHA256": Guest.CompressedSHA256,
			"SHA256":           Guest.SHA256,
		} {
			if !lowerHex.MatchString(digest) {
				t.Errorf("Guest.%s = %q, want 64 lower-case hex digits", name, digest)
			}
		}
		if Guest.CompressedSize <= 0 || Guest.Size <= 0 {
			t.Errorf("Guest.CompressedSize = %d, Guest.Size = %d, want both positive", Guest.CompressedSize, Guest.Size)
		}
	}
	wantPrefix := "https://github.com/alone141/frostroot/releases/download/v"
	if !strings.HasPrefix(Guest.URL, wantPrefix) || !strings.HasSuffix(Guest.URL, "/"+Guest.FileName+".gz") {
		t.Errorf("Guest.URL = %q, want a release asset under %s named %s.gz", Guest.URL, wantPrefix, Guest.FileName)
	}
	if !strings.HasSuffix(Guest.FileName, ".img") || strings.ContainsAny(Guest.FileName, `/\`) {
		t.Errorf("Guest.FileName = %q, want a bare .img file name", Guest.FileName)
	}
}

// TestUnmeasuredGuestPinIsRefused: until the image is measured, the pin
// must not pass for one, so that guest fetch fetches nothing.
func TestUnmeasuredGuestPinIsRefused(t *testing.T) {
	if Guest.Size != 0 {
		t.Skip("the guest image is measured")
	}
	if err := Guest.check(); !errors.Is(err, ErrGuestUnpinned) {
		t.Errorf("Guest.check() = %v, want ErrGuestUnpinned", err)
	}
}
