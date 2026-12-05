package cli

import "errors"

// fixableError is a failure the person can fix that no sentinel of its own
// names: a flag the recipe cannot take, a certificate file that is not one.
// It says what its error says.
type fixableError struct {
	err error
}

func (e *fixableError) Error() string { return e.err.Error() }

func (e *fixableError) Unwrap() error { return e.err }

// fixable marks err as the person's to fix.
func fixable(err error) error {
	return &fixableError{err: err}
}

// errCABundle is wrapped by a --ca-bundle file that cannot be read or holds
// no certificate.
var errCABundle = errors.New("--ca-bundle")

// errFedoraMirror is --mirror given for a Fedora recipe.
var errFedoraMirror = errors.New("--mirror replaces Ubuntu's archive; a Fedora build finds Fedora's mirrors through its metalinks")

// errBuildNeedsLinux is build on a system that cannot build.
var errBuildNeedsLinux = errors.New("build requires Linux, or Windows with QEMU")

// mirrorError is the mirror a recipe names, which did not answer the
// question build asks it first, or lacks the release.
type mirrorError struct {
	err error
}

func (e *mirrorError) Error() string { return e.err.Error() }

func (e *mirrorError) Unwrap() error { return e.err }
