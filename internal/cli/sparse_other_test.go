//go:build !windows

package cli

import "os"

// makeSparse does nothing: growing a file with Truncate leaves a hole here
// as it is.
func makeSparse(*os.File) error { return nil }
