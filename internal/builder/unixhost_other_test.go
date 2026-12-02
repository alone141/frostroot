//go:build !unix

package builder

import "testing"

// requireUnix skips the test, from the point where it would use needs,
// something every Unix has and this system lacks: a Linux build host's
// paths, permission bits, file owners or file names. Builds run on Linux
// alone; what Windows runs of this package is tested without it.
func requireUnix(t *testing.T, needs string) {
	t.Helper()
	t.Skipf("needs %s; this system lacks it", needs)
}
