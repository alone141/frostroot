package cli

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"frostroot/internal/recipe"
	"frostroot/internal/remote"
)

// guestFailurePrefix begins the line guest build writes last on standard
// error after a failure, which the launcher reads instead of relaying: the
// rest of the line is a guestFailureReport in JSON.
const guestFailurePrefix = "frostroot guest build: failure "

// The bounds on a report the guest sends. The line is the prefix and a
// JSON object; maxReportedPackages is the most names
// builder.UnlocatedPackages reads out of apt's log, and an explanation is
// one sentence naming them and an archive URL.
const (
	maxGuestFailureLineBytes  = 16 << 10
	maxReportedPackages       = 20
	maxReportedExplanationLen = 8 << 10
)

// guestFailureReport is what guest build tells the launcher of a failure:
// its kind, by the name a page reads (guiFailureKinds), and for apt's
// failures the packages no repository has and what the command line says
// after apt's words.
type guestFailureReport struct {
	Kind        string   `json:"kind"`
	Missing     []string `json:"missing,omitempty"`
	Explanation string   `json:"explanation,omitempty"`
}

// hostOnlyKinds are the kinds a build in the guest cannot fail with: what
// the Windows host lacks, found before the guest starts, and an interrupt,
// which its exit status, 130, already says.
var hostOnlyKinds = []failureKind{
	failureInterrupted,
	failureNoQEMU,
	failureQEMUVersion,
	failureNoGuest,
	failureNoLinuxBinary,
	failureNoRoom,
	failureVMSetting,
	failureProxyValue,
	failureOutputInTheWay,
	failureMissingInput,
}

// guestFailureError is a build in the guest that exited with a failure
// whose kind the guest's frostroot told. It says what err, the launcher's
// error, says, and wraps it, so that the *remote.GuestExitError in it is
// still found.
type guestFailureError struct {
	err  error
	kind failureKind
}

func (e *guestFailureError) Error() string { return e.err.Error() }

func (e *guestFailureError) Unwrap() error { return e.err }

// reportGuestFailureKind writes the line that tells the launcher the kind
// of err, a build's failure, after the command line has said it. An
// interrupt tells nothing: the exit status says it.
func (a *App) reportGuestFailureKind(err error, interrupted bool) {
	kind := classifyFailure(err)
	name, named := guiFailureKinds[kind]
	if interrupted || !named || kind == failureInterrupted {
		return
	}
	report := guestFailureReport{Kind: string(name)}
	var explained *aptError
	if errors.As(err, &explained) && (kind == failurePackageMissing || kind == failureArchiveUnreachable) {
		report.Missing, report.Explanation = explained.missing, explained.explanation
	}
	encoded, marshalErr := json.Marshal(report)
	if marshalErr != nil { // a struct of strings always encodes
		return
	}
	a.stderrf("%s%s\n", guestFailurePrefix, encoded)
}

// withGuestFailureKind returns err, the error of a build in the guest, with
// the kind the guest told in line, the report line it wrote, when err is
// the guest build's own exit and the line holds a report the launcher can
// take; otherwise err as it was, whose kind is then not known. A package no
// repository has, or an archive apt could not reach, becomes the *aptError
// a build on Linux returns, with the guest's names and explanation.
func withGuestFailureKind(err error, line string) error {
	var exitErr *remote.GuestExitError
	if line == "" || !errors.As(err, &exitErr) {
		return err
	}
	report, kind, ok := parseGuestFailureReport(line, exitErr.Code)
	if !ok {
		return err
	}
	reported := &guestFailureError{err: err, kind: kind}
	if kind == failurePackageMissing || kind == failureArchiveUnreachable {
		return &aptError{err: reported, missing: report.Missing, explanation: report.Explanation}
	}
	return reported
}

// parseGuestFailureReport reads line, which the guest wrote and is hostile
// input, as a report of a build that exited with exitCode. It takes only a
// line within its bound that is the prefix and one JSON object of the
// report's fields and no others, whose kind is one the guest's build can
// fail with and exits with exitCode, and whose names and explanation, only
// for apt's failures, are within their bounds: package names, and one line
// of printable text. Anything else is refused, and ok is false.
func parseGuestFailureReport(line string, exitCode int) (report guestFailureReport, kind failureKind, ok bool) {
	if len(line) > maxGuestFailureLineBytes || !utf8.ValidString(line) {
		return guestFailureReport{}, 0, false
	}
	encoded, found := strings.CutPrefix(line, guestFailurePrefix)
	if !found {
		return guestFailureReport{}, 0, false
	}
	// Into a map first, since encoding/json matches a struct's field names
	// without regard to case: only the three names, as written, are taken.
	decoder := json.NewDecoder(strings.NewReader(encoded))
	var fields map[string]json.RawMessage
	if err := decoder.Decode(&fields); err != nil || fields == nil {
		return guestFailureReport{}, 0, false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return guestFailureReport{}, 0, false // something after the object
	}
	targets := map[string]any{"kind": &report.Kind, "missing": &report.Missing, "explanation": &report.Explanation}
	for name, value := range fields {
		target, known := targets[name]
		if !known || json.Unmarshal(value, target) != nil {
			return guestFailureReport{}, 0, false
		}
	}
	kind, known := failureKindNamed(report.Kind)
	if !known || kind.exitCode() != exitCode {
		return guestFailureReport{}, 0, false
	}
	aptKind := kind == failurePackageMissing || kind == failureArchiveUnreachable
	switch {
	case !aptKind && (report.Missing != nil || report.Explanation != ""):
		return guestFailureReport{}, 0, false
	case aptKind && !validExplanation(report.Explanation):
		return guestFailureReport{}, 0, false
	case kind == failurePackageMissing && !validPackageNames(report.Missing):
		return guestFailureReport{}, 0, false
	case kind == failureArchiveUnreachable && report.Missing != nil:
		return guestFailureReport{}, 0, false
	}
	return report, kind, true
}

// failureKindNamed returns the kind a page reads as name, when a build in
// the guest can fail with it.
func failureKindNamed(name string) (failureKind, bool) {
	for kind, pageName := range guiFailureKinds {
		if string(pageName) != name {
			continue
		}
		for _, hostOnly := range hostOnlyKinds {
			if kind == hostOnly {
				return 0, false
			}
		}
		return kind, true
	}
	return 0, false
}

// validPackageNames reports whether names are between one and
// maxReportedPackages package names.
func validPackageNames(names []string) bool {
	if len(names) == 0 || len(names) > maxReportedPackages {
		return false
	}
	for _, name := range names {
		if recipe.CheckPackageName(name) != nil {
			return false
		}
	}
	return true
}

// validExplanation reports whether text is one line of printable text
// within its bound, and not empty.
func validExplanation(text string) bool {
	if text == "" || len(text) > maxReportedExplanationLen {
		return false
	}
	for _, character := range text {
		if !unicode.IsPrint(character) {
			return false
		}
	}
	return true
}
