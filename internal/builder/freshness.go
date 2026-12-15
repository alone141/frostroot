package builder

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ErrStaleArchive means Ubuntu's archive answered with an -updates or
// -security index older than Ubuntu ever leaves one. Ubuntu republishes
// both pockets of every release it supports at least daily, and its
// Release files carry no Valid-Until, so apt takes a correctly signed one
// of any age: an old one is a replay, by someone on the path or by a cache
// in it, and would freeze the image, the lock and every offline rebuild at
// the packages of that day.
var ErrStaleArchive = errors.New("the archive's index is older than Ubuntu ever serves it")

// maxPocketAge is how old an -updates or -security index may be. Ubuntu's
// are a day old at most; a week leaves room for an outage and a clock
// that is a little off.
const maxPocketAge = 7 * 24 * time.Hour

// maxReleaseHeaderLines bounds how far into a Release file its Date is
// looked for: it is among the first fields, long before the checksums.
const maxReleaseHeaderLines = 64

// StalePocket is a pocket of a mirror whose index is older than Ubuntu's
// archive ever serves it: the image holds that pocket's packages as of
// Date. A zero Date means the mirror's Release file gave none.
type StalePocket struct {
	Suite string
	Date  time.Time
}

// pocketDate is the Date of a pocket's Release file as apt kept it.
type pocketDate struct {
	suite string
	date  time.Time
	found bool // a Release file was there
	dated bool // and it had a Date frostroot could read
}

// archivePocketDates reads, from the lists apt kept in listsDir, the Date
// of the Release file of each of the -updates and -security pockets among
// pockets, of the archive whose list files start with prefix. apt keeps
// InRelease, or Release when the archive served the two-file form.
func archivePocketDates(listsDir, prefix string, pockets []string) ([]pocketDate, error) {
	var dates []pocketDate
	for _, suite := range pockets {
		if !strings.HasSuffix(suite, "-updates") && !strings.HasSuffix(suite, "-security") {
			continue
		}
		pocket := pocketDate{suite: suite}
		for _, name := range []string{"InRelease", "Release"} {
			date, dated, err := readReleaseDate(filepath.Join(listsDir, prefix+"_dists_"+suite+"_"+name))
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			pocket.found, pocket.date, pocket.dated = true, date, dated
			break
		}
		dates = append(dates, pocket)
	}
	return dates, nil
}

// readReleaseDate reads the Date field of the Release file at path, signed
// or not; dated is false when it has none frostroot can read.
func readReleaseDate(path string) (date time.Time, dated bool, err error) {
	file, err := os.Open(path)
	if err != nil {
		return time.Time{}, false, err
	}
	defer func() { _ = file.Close() }() // read-only: closing cannot lose data
	reader := bufio.NewReader(io.LimitReader(file, 64<<10))
	for range maxReleaseHeaderLines {
		line, readErr := reader.ReadString('\n')
		if value, found := strings.CutPrefix(line, "Date:"); found {
			parsed, parseErr := parseReleaseDate(value)
			return parsed, parseErr == nil, nil
		}
		if readErr != nil {
			break
		}
	}
	return time.Time{}, false, nil
}

// releaseDateLayouts are the forms a Release file's Date takes once its
// spaces are made single: Ubuntu writes "Tue, 15 Dec 2026  3:53:29 UTC",
// Debian's tools "Tue, 15 Dec 2026 03:53:29 +0000".
var releaseDateLayouts = []string{"Mon, 2 Jan 2006 15:04:05 MST", "Mon, 2 Jan 2006 15:04:05 -0700"}

// parseReleaseDate parses a Release file's Date value.
func parseReleaseDate(value string) (time.Time, error) {
	normalized := strings.Join(strings.Fields(value), " ")
	var firstErr error
	for _, layout := range releaseDateLayouts {
		parsed, err := time.Parse(layout, normalized)
		if err == nil {
			return parsed, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	return time.Time{}, firstErr
}

// checkArchiveFresh refuses, for Ubuntu's own archive, an -updates or
// -security index older than maxPocketAge at now, or one whose Release file
// gives no Date, which Ubuntu's always does. A pocket whose Release file
// apt kept none of is not judged: apt verifies every index against one, so
// a successful build always leaves it. For a mirror, which may lag behind
// the archive on purpose, it refuses nothing and returns the pockets that
// are as old, for the build to say.
func checkArchiveFresh(dates []pocketDate, now time.Time, mirror bool) ([]StalePocket, error) {
	var stale []StalePocket
	var said []string
	for _, pocket := range dates {
		if !pocket.found {
			continue
		}
		switch {
		case !pocket.dated:
			stale = append(stale, StalePocket{Suite: pocket.suite})
			said = append(said, pocket.suite+"'s Release file gives no date")
		case now.Sub(pocket.date) > maxPocketAge:
			stale = append(stale, StalePocket{Suite: pocket.suite, Date: pocket.date})
			said = append(said, fmt.Sprintf("%s is dated %s, %d days ago", pocket.suite, pocket.date.UTC().Format(time.DateOnly), int(now.Sub(pocket.date).Hours()/24)))
		}
	}
	if len(said) == 0 || mirror {
		return stale, nil
	}
	return nil, fmt.Errorf("%w: %s, where Ubuntu republishes it every day. Someone between this machine and the archive, or a cache on the way, served an old copy; the build would freeze the packages of that day into the lock. Check this computer's clock, then build again on another network or with --mirror naming one you trust",
		ErrStaleArchive, strings.Join(said, "; "))
}
