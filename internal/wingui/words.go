package wingui

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"frostroot/internal/gui"
)

// formatBytes says a size as a person reads it: "118 MB", "1.4 GB".
func formatBytes(bytes int64) string {
	units := []string{"bytes", "KB", "MB", "GB", "TB"}
	value := float64(bytes)
	unit := 0
	for value >= 1024 && unit < len(units)-1 {
		value /= 1024
		unit++
	}
	switch {
	case unit == 0:
		return fmt.Sprintf("%d %s", bytes, units[unit])
	case value < 10:
		return fmt.Sprintf("%.1f %s", value, units[unit])
	}
	return fmt.Sprintf("%.0f %s", value, units[unit])
}

// formatWhen says an RFC 3339 instant in location, to the minute; text
// that is no instant is returned as it is.
func formatWhen(text string, location *time.Location) string {
	when, err := time.Parse(time.RFC3339, text)
	if err != nil {
		return text
	}
	return when.In(location).Format("2006-01-02 15:04")
}

// familyName is a family as it is written: "Ubuntu".
func familyName(family string) string {
	switch family {
	case "ubuntu":
		return "Ubuntu"
	case "fedora":
		return "Fedora"
	}
	return family
}

// describeImage says what an image is in a few words.
func describeImage(image gui.Image) string {
	what := ", for WSL"
	if image.Target == "disk" {
		what = ", a disk image"
	}
	return familyName(image.Distro) + " " + image.Release + what
}

// shortLabel is an option's label before the description the form puts
// after two spaces, and restOfLabel that description.
func shortLabel(label string) string {
	short, _, _ := strings.Cut(label, "  ")
	return short
}

func restOfLabel(label string) string {
	_, rest, _ := strings.Cut(label, "  ")
	return strings.TrimSpace(rest)
}

// frostrootPrefix is the start of a line frostroot prints: "frostroot: ",
// "frostroot guest fetch: ".
var frostrootPrefix = regexp.MustCompile(`^frostroot( [a-z]+)*: `)

// stripped is a line of frostroot's without its "frostroot: " and its line
// break.
func stripped(text string) string {
	return frostrootPrefix.ReplaceAllString(strings.TrimRight(text, " \t\r\n"), "")
}

// splitNames splits names on commas and white space, as the form does.
func splitNames(text string) []string {
	return strings.FieldsFunc(text, func(character rune) bool {
		return character == ',' || character == ' ' || character == '\t' || character == '\n' || character == '\r'
	})
}

// baseName is the last element of a path, whichever separator it uses: a
// path of Windows' is read on Linux in the tests.
func baseName(path string) string {
	trimmed := strings.TrimRight(path, `\/`)
	if at := strings.LastIndexAny(trimmed, `\/`); at >= 0 {
		return trimmed[at+1:]
	}
	if trimmed == "" {
		return path
	}
	return trimmed
}

// joinPath names name inside dir, with dir's own separator.
func joinPath(dir, name string) string {
	separator := "/"
	if strings.Contains(dir, `\`) {
		separator = `\`
	}
	return strings.TrimRight(dir, `\/`) + separator + name
}

// actionID makes a button's ID from its label: its letters and digits in
// lower case, joined by dashes. "&Build" is "build", "Change…" is
// "change".
func actionID(label string) string {
	var id strings.Builder
	pendingDash := false
	for _, character := range strings.ToLower(label) {
		switch {
		case character >= 'a' && character <= 'z', character >= '0' && character <= '9':
			if pendingDash && id.Len() > 0 {
				id.WriteByte('-')
			}
			pendingDash = false
			id.WriteRune(character)
		case character == '&', character == '\'':
		default:
			pendingDash = true
		}
	}
	return id.String()
}

// plural says count things: "1 package", "3 packages".
func plural(count int, one, many string) string {
	if count == 1 {
		return fmt.Sprintf("%d %s", count, one)
	}
	return fmt.Sprintf("%d %s", count, many)
}
