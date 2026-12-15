package builder

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// freshReleaseDate is a Release file's Date of an hour ago, as Ubuntu
// writes it, with the hour padded by a space.
func freshReleaseDate() string {
	return releaseDate(time.Now().Add(-time.Hour))
}

// releaseDate writes instant as Ubuntu's Release files do.
func releaseDate(instant time.Time) string {
	instant = instant.UTC()
	return instant.Format("Mon, 02 Jan 2006 ") + padHour(instant)
}

// padHour writes instant's time of day with the hour padded by a space,
// as Launchpad does: " 3:53:29 UTC".
func padHour(instant time.Time) string {
	hour := instant.Format("15")
	if hour[0] == '0' {
		hour = " " + hour[1:]
	}
	return hour + instant.Format(":04:05 MST")
}

// listsWithDates writes the lists of a jammy build from archive.ubuntu.com
// whose -updates and -security Release files carry the given dates, ""
// writing the file without a Date.
func listsWithDates(t *testing.T, updates, security string) string {
	t.Helper()
	listsDir := t.TempDir()
	for suite, date := range map[string]string{"jammy-updates": updates, "jammy-security": security} {
		content := "-----BEGIN PGP SIGNED MESSAGE-----\nHash: SHA512\n\nOrigin: Ubuntu\nSuite: " + suite + "\n"
		if date != "" {
			content += "Date: " + date + "\n"
		}
		content += "SHA256:\n 0000 1 main/binary-amd64/Packages\n"
		if err := os.WriteFile(filepath.Join(listsDir, "archive.ubuntu.com_ubuntu_dists_"+suite+"_InRelease"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return listsDir
}

var jammyPockets = []string{"jammy", "jammy-updates", "jammy-security"}

// TestParseReleaseDate reads the Date as Ubuntu and as Debian's tools
// write it, the hour padded with a space or a zero.
func TestParseReleaseDate(t *testing.T) {
	want := time.Date(2026, time.December, 15, 3, 53, 29, 0, time.UTC)
	for _, value := range []string{" Tue, 15 Dec 2026  3:53:29 UTC", " Tue, 15 Dec 2026 03:53:29 UTC", "Tue, 15 Dec 2026 03:53:29 +0000"} {
		got, err := parseReleaseDate(value)
		if err != nil || !got.Equal(want) {
			t.Errorf("parseReleaseDate(%q) = %v, %v; want %v", value, got, err, want)
		}
	}
	if _, err := parseReleaseDate("yesterday"); err == nil {
		t.Error("parseReleaseDate took a date that is none")
	}
	if got := padHour(want); got != " 3:53:29 UTC" {
		t.Errorf("padHour = %q", got)
	}
}

// TestCheckArchiveFresh: Ubuntu's archive republishes -updates and
// -security every day, so a week-old one is refused, naming the pocket,
// its date and its age; a mirror's is said instead, never refused.
func TestCheckArchiveFresh(t *testing.T) {
	now := time.Date(2026, time.December, 15, 8, 0, 0, 0, time.UTC)
	old := now.Add(-30 * 24 * time.Hour)
	for _, test := range []struct {
		name              string
		updates, security string
		mirror            bool
		wantErr           bool
		wantStale         []string
		wantSaid          []string
	}{
		{name: "fresh", updates: releaseDate(now.Add(-5 * time.Hour)), security: releaseDate(now.Add(-4 * time.Hour))},
		{name: "six days, an outage", updates: releaseDate(now.Add(-6 * 24 * time.Hour)), security: releaseDate(now.Add(-time.Hour))},
		{name: "dated after now, a clock behind", updates: releaseDate(now.Add(48 * time.Hour)), security: releaseDate(now)},
		{name: "a replayed -security", updates: releaseDate(now), security: releaseDate(old), wantErr: true, wantSaid: []string{"jammy-security is dated 2026-11-15, 30 days ago", "--mirror"}},
		{name: "no date", updates: "", security: releaseDate(now), wantErr: true, wantSaid: []string{"jammy-updates's Release file gives no date"}},
		{name: "a mirror behind", updates: releaseDate(old), security: releaseDate(old), mirror: true, wantStale: []string{"jammy-updates", "jammy-security"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			dates, err := archivePocketDates(listsWithDates(t, test.updates, test.security), "archive.ubuntu.com_ubuntu", jammyPockets)
			if err != nil {
				t.Fatal(err)
			}
			stale, err := checkArchiveFresh(dates, now, test.mirror)
			if test.wantErr != (err != nil) || (err != nil && !errors.Is(err, ErrStaleArchive)) {
				t.Fatalf("checkArchiveFresh = %v, want an error: %v", err, test.wantErr)
			}
			for _, want := range test.wantSaid {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal does not say %q: %v", want, err)
				}
			}
			var suites []string
			for _, pocket := range stale {
				suites = append(suites, pocket.Suite)
			}
			if strings.Join(suites, " ") != strings.Join(test.wantStale, " ") {
				t.Errorf("stale pockets = %q, want %q", suites, test.wantStale)
			}
		})
	}
}

// TestArchivePocketDates: the release's own pocket is never republished
// and is not read; a pocket apt kept the two-file Release of is read from
// it; a pocket apt kept nothing of is not judged.
func TestArchivePocketDates(t *testing.T) {
	listsDir := t.TempDir()
	date := releaseDate(time.Now())
	files := map[string]string{
		"archive.ubuntu.com_ubuntu_dists_jammy_InRelease":       "Date: Thu, 21 Apr 2022 17:16:08 UTC\n",
		"archive.ubuntu.com_ubuntu_dists_jammy-updates_Release": "Origin: Ubuntu\nDate: " + date + "\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(listsDir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dates, err := archivePocketDates(listsDir, "archive.ubuntu.com_ubuntu", jammyPockets)
	if err != nil {
		t.Fatal(err)
	}
	if len(dates) != 2 || dates[0].suite != "jammy-updates" || !dates[0].found || !dates[0].dated || dates[1].suite != "jammy-security" || dates[1].found {
		t.Fatalf("dates = %+v", dates)
	}
	if _, err := checkArchiveFresh(dates, time.Now(), false); err != nil {
		t.Errorf("a pocket apt kept nothing of was judged: %v", err)
	}
}

// TestBuildRefusesAStaleArchive: a build whose apt was served a month-old
// -security by Ubuntu's archive writes no lock and no image; the same from
// a mirror is built, and the pocket is in the result for the build to say.
func TestBuildRefusesAStaleArchive(t *testing.T) {
	stale := func() map[string]string {
		lists := sampleAptLists()
		lists["archive.ubuntu.com_ubuntu_dists_jammy-security_InRelease"] = "Origin: Ubuntu\nDate: " + releaseDate(time.Now().Add(-30*24*time.Hour)) + "\n"
		return lists
	}

	options, _ := newTestOptions(t)
	result, err := buildWith(&fakeBootstrapper{aptLists: stale()}, options)
	if !errors.Is(err, ErrStaleArchive) {
		t.Fatalf("Build = %v, want ErrStaleArchive", err)
	}
	assertNoBuildOutput(t, options)
	if result.WorkDir == "" {
		t.Error("the refused build kept no work directory")
	}

	options, _ = newTestOptions(t)
	options.MirrorURL = "http://mirror.example.org/ubuntu"
	result, err = buildWith(&fakeBootstrapper{aptLists: stale()}, options)
	if err != nil {
		t.Fatalf("Build from a mirror: %v", err)
	}
	if len(result.StaleMirrorPockets) != 1 || result.StaleMirrorPockets[0].Suite != "jammy-security" {
		t.Errorf("StaleMirrorPockets = %+v, want jammy-security", result.StaleMirrorPockets)
	}

	options, _ = newTestOptions(t)
	if result, err = buildWith(&fakeBootstrapper{}, options); err != nil || len(result.StaleMirrorPockets) != 0 {
		t.Errorf("a fresh archive: %v, %+v", err, result.StaleMirrorPockets)
	}
}
