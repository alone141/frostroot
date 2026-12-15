package cli

import (
	"strings"
	"testing"
	"time"

	"frostroot/internal/builder"
)

// TestStaleMirrorNote: a mirror that lags is said with the pocket and its
// date, as a warning, and one whose Release file has no date says so.
func TestStaleMirrorNote(t *testing.T) {
	dated := staleMirrorNote(builder.StalePocket{Suite: "jammy-security", Date: time.Date(2026, time.November, 15, 3, 0, 0, 0, time.UTC)})
	for _, want := range []string{"warning: ", "jammy-security", "2026-11-15"} {
		if !strings.Contains(dated, want) {
			t.Errorf("the note does not say %q: %q", want, dated)
		}
	}
	if undated := staleMirrorNote(builder.StalePocket{Suite: "jammy-updates"}); !strings.Contains(undated, "no date") || !strings.HasSuffix(undated, "\n") {
		t.Errorf("the note for a pocket without a date: %q", undated)
	}
}
