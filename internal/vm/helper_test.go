package vm

import (
	"fmt"
	"os"
	"testing"
)

// helperEnvironment, when set, makes the test binary act as one of the
// programs this package runs instead of running the tests, so that no test
// starts a real QEMU. Its value says which.
const helperEnvironment = "FROSTROOT_VM_TEST_HELPER"

// The programs the test binary can act as.
const (
	// helperPrintVersion prints what QEMU 11.1.0 prints for --version.
	helperPrintVersion = "print-version"
)

// TestMain runs the tests, or acts as the program helperEnvironment names.
func TestMain(m *testing.M) {
	if helper := os.Getenv(helperEnvironment); helper != "" {
		os.Exit(actAsHelper(helper, os.Args[1:]))
	}
	os.Exit(m.Run())
}

// actAsHelper acts as the program helper names, with args as its arguments,
// and returns its exit code.
func actAsHelper(helper string, _ []string) int {
	switch helper {
	case helperPrintVersion:
		fmt.Print(version11)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "unknown helper %q\n", helper)
		return 2
	}
}
