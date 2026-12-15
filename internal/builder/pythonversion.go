package builder

import (
	"regexp"
	"strings"
)

// pythonVersionPattern is a PEP 440 version, lowercased, in every spelling
// the packaging library accepts: an epoch, a release, a pre-, post- and
// development release, each with its alternative names and separators, and
// a local version.
var pythonVersionPattern = regexp.MustCompile(`^\s*v?` +
	`(?:(?P<epoch>[0-9]+)!)?` +
	`(?P<release>[0-9]+(?:\.[0-9]+)*)` +
	`(?:[-_.]?(?P<preLabel>alpha|a|beta|b|preview|pre|c|rc)[-_.]?(?P<preNumber>[0-9]+)?)?` +
	`(?:-(?P<implicitPost>[0-9]+)|[-_.]?(?P<postLabel>post|rev|r)[-_.]?(?P<postNumber>[0-9]+)?)?` +
	`(?:[-_.]?(?P<devLabel>dev)[-_.]?(?P<devNumber>[0-9]+)?)?` +
	`(?:\+(?P<local>[a-z0-9]+(?:[-_.][a-z0-9]+)*))?` +
	`\s*$`)

// pythonPreReleaseLabels maps every pre-release spelling PEP 440 accepts to
// its normal one.
var pythonPreReleaseLabels = map[string]string{
	"a": "a", "alpha": "a",
	"b": "b", "beta": "b",
	"rc": "rc", "c": "rc", "pre": "rc", "preview": "rc",
}

// pythonLocalSeparators are the separators of a local version's segments.
var pythonLocalSeparators = regexp.MustCompile(`[-_.]`)

// normalizePythonVersion returns version in PEP 440's normal form, the one
// pip list prints: lowercase, no leading "v" or zeros, pre-, post- and
// development releases in one spelling each, and a local version's
// segments separated by dots. A wheel's METADATA may spell its version any
// way PEP 440 accepts, and pip's report, which the lock is written from,
// keeps that spelling. A version that is not PEP 440 is returned as it is.
func normalizePythonVersion(version string) string {
	match := pythonVersionPattern.FindStringSubmatch(strings.ToLower(version))
	if match == nil {
		return version
	}
	group := func(name string) string {
		return match[pythonVersionPattern.SubexpIndex(name)]
	}
	var normalized strings.Builder
	if epoch := group("epoch"); epoch != "" && pythonNumber(epoch) != "0" {
		normalized.WriteString(pythonNumber(epoch) + "!")
	}
	releaseSegments := strings.Split(group("release"), ".")
	for index, segment := range releaseSegments {
		releaseSegments[index] = pythonNumber(segment)
	}
	normalized.WriteString(strings.Join(releaseSegments, "."))
	if label := group("preLabel"); label != "" {
		normalized.WriteString(pythonPreReleaseLabels[label] + pythonNumber(group("preNumber")))
	}
	switch {
	case group("implicitPost") != "":
		normalized.WriteString(".post" + pythonNumber(group("implicitPost")))
	case group("postLabel") != "":
		normalized.WriteString(".post" + pythonNumber(group("postNumber")))
	}
	if group("devLabel") != "" {
		normalized.WriteString(".dev" + pythonNumber(group("devNumber")))
	}
	if local := group("local"); local != "" {
		localSegments := pythonLocalSeparators.Split(local, -1)
		for index, segment := range localSegments {
			if strings.Trim(segment, "0123456789") == "" {
				localSegments[index] = pythonNumber(segment)
			}
		}
		normalized.WriteString("+" + strings.Join(localSegments, "."))
	}
	return normalized.String()
}

// pythonNumber returns a version's number without its leading zeros, and
// "0" for none at all, which is what PEP 440 makes of a label without one.
// It works on the digits rather than parsing them, so that a number too
// large for an int keeps its value.
func pythonNumber(digits string) string {
	trimmed := strings.TrimLeft(digits, "0")
	if trimmed == "" {
		return "0"
	}
	return trimmed
}
