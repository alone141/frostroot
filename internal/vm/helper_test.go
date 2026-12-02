package vm

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// helperEnvironment, when set, makes the test binary act as one of the
// programs this package runs instead of running the tests, so that no test
// starts a real QEMU. Its value says which.
const helperEnvironment = "FROSTROOT_VM_TEST_HELPER"

// The programs the test binary can act as.
const (
	// helperPrintVersion prints what QEMU 11.1.0 prints for --version.
	helperPrintVersion = "print-version"
	// helperQEMU acts as qemu-system-x86_64 running a guest, as the
	// variables below tell it to.
	helperQEMU = "qemu"
)

// The variables that tell helperQEMU what to do.
const (
	// helperBusyPorts lists, comma-separated, the forwarded ports it says
	// it could not listen on, as QEMU says it.
	helperBusyPorts = "FROSTROOT_VM_TEST_BUSY_PORTS"
	// helperFailure is a message it writes before it exits 1 at once.
	helperFailure = "FROSTROOT_VM_TEST_FAILURE"
	// helperStopFile is a file whose appearance makes it exit 0, as a
	// guest that powers off ends QEMU.
	helperStopFile = "FROSTROOT_VM_TEST_STOP_FILE"
)

// helperLifetime bounds how long helperQEMU runs, so that a test that
// fails before ending it leaves nothing running for long.
const helperLifetime = 2 * time.Minute

// TestMain runs the tests, or acts as the program helperEnvironment names.
func TestMain(m *testing.M) {
	if helper := os.Getenv(helperEnvironment); helper != "" {
		os.Exit(actAsHelper(helper, os.Args[1:]))
	}
	os.Exit(m.Run())
}

// forwardedPort finds the forwarded port in QEMU's arguments.
var forwardedPort = regexp.MustCompile(`hostfwd=tcp:127\.0\.0\.1:(\d+)-:22`)

// actAsHelper acts as the program helper names, with args as its arguments,
// and returns its exit code.
func actAsHelper(helper string, args []string) int {
	switch helper {
	case helperPrintVersion:
		fmt.Print(version11)
		return 0
	case helperQEMU:
		netdev := ""
		if index := slices.Index(args, "-netdev"); index >= 0 && index+1 < len(args) {
			netdev = args[index+1]
		}
		match := forwardedPort.FindStringSubmatch(netdev)
		if match == nil {
			fmt.Fprintf(os.Stderr, "qemu-system-x86_64: no forwarded port in %q\n", args)
			return 1
		}
		if slices.Contains(strings.Split(os.Getenv(helperBusyPorts), ","), match[1]) {
			fmt.Fprintf(os.Stderr, "qemu-system-x86_64: -netdev %s: Could not set up host forwarding rule 'tcp:127.0.0.1:%s-:22'\n", netdev, match[1])
			return 1
		}
		if failure := os.Getenv(helperFailure); failure != "" {
			fmt.Fprintln(os.Stderr, "qemu-system-x86_64: warning: falling back to tcg")
			fmt.Fprintln(os.Stderr, failure)
			return 1
		}
		stopFile := os.Getenv(helperStopFile)
		for deadline := time.Now().Add(helperLifetime); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if _, err := os.Stat(stopFile); stopFile != "" && err == nil {
				return 0
			}
		}
		return 3
	default:
		fmt.Fprintf(os.Stderr, "unknown helper %q\n", helper)
		return 2
	}
}
