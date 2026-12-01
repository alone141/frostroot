//go:build unix

package builder

import "testing"

// requireUnix lets the test go on: this system has what needs names.
func requireUnix(t *testing.T, _ string) {
	t.Helper()
}
