package vm

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestQEMUPinIsWellFormed checks the shape of the pin that
// scripts/qemu-build.sh downloads and checks against, and of the hint
// Find's error gives.
func TestQEMUPinIsWellFormed(t *testing.T) {
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(qemuReleaseSourceSHA256) {
		t.Errorf("qemuReleaseSourceSHA256 = %q, want 64 lower-case hex digits", qemuReleaseSourceSHA256)
	}
	if want := "https://download.qemu.org/qemu-" + qemuVersion + ".tar.xz"; qemuReleaseSourceURL != want {
		t.Errorf("qemuReleaseSourceURL = %q, want %q, the release of the pinned version", qemuReleaseSourceURL, want)
	}
	installer := regexp.MustCompile(`^https://qemu\.weilnetz\.de/w64/[0-9]{4}/qemu-w64-setup-[0-9]{8}\.exe$`)
	if !installer.MatchString(qemuInstallerURL) {
		t.Errorf("qemuInstallerURL = %q, want an installer under https://qemu.weilnetz.de/w64/", qemuInstallerURL)
	}
}

// TestMeasuredQEMUHoldsThePin fails when the QEMU the release zip carries
// is one Find would refuse.
func TestMeasuredQEMUHoldsThePin(t *testing.T) {
	if got := pinnedQEMU.String(); got != qemuVersion {
		t.Errorf("pinnedQEMU = %s, want qemuVersion %s", got, qemuVersion)
	}
	if pinnedQEMU.compare(measuredQEMU[0]) < 0 || pinnedQEMU.compare(measuredQEMU[1]) > 0 {
		t.Errorf("the pinned QEMU %s is outside measuredQEMU, %s", pinnedQEMU, measuredRange())
	}
}

// TestQEMUPinIsReadableBySed holds qemupin.go to the form
// scripts/qemu-build.sh reads with sed: each value a string literal on a
// line of its own, `const NAME = "VALUE"`.
func TestQEMUPinIsReadableBySed(t *testing.T) {
	source, err := os.ReadFile("qemupin.go")
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{
		"qemuVersion":             qemuVersion,
		"qemuReleaseSourceURL":    qemuReleaseSourceURL,
		"qemuReleaseSourceSHA256": qemuReleaseSourceSHA256,
	} {
		line := "\nconst " + name + ` = "` + value + "\"\n"
		if strings.Count(strings.ReplaceAll(string(source), "\r\n", "\n"), line) != 1 {
			t.Errorf("qemupin.go does not hold the line %q once", strings.TrimSpace(line))
		}
	}
}
