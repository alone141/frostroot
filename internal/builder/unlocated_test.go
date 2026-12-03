package builder

import (
	"slices"
	"strings"
	"testing"
)

// spikeUnlocatedOutput is the end of mmdebstrap's output for a package no
// repository has: the "Unable to locate package" line is the one the
// mirrors spec's spike 3 recorded with apt 2.8.3, and the lines around it
// are mmdebstrap's usual ones.
const spikeUnlocatedOutput = `I: running apt-get update...
done
I: downloading packages with apt...
done
I: extracting archives...
done
I: installing essential packages...
done
I: installing remaining packages inside the chroot...
Reading package lists...
Building dependency tree...
E: Unable to locate package frostroot-spike-absent
E: apt-get --yes -oApt::Get::Download-Only=false install failed
W: hooklistener errored out: E: received eof on socket
E: mmdebstrap failed to run
`

func TestUnlocatedPackages(t *testing.T) {
	testCases := []struct {
		name string
		log  string
		want []string
	}{
		{name: "the spike's one", log: spikeUnlocatedOutput, want: []string{"frostroot-spike-absent"}},
		{name: "several, once each, in order", log: "E: Unable to locate package foo\nE: Unable to locate package bar\r\nE: Unable to locate package foo\n", want: []string{"foo", "bar"}},
		{name: "none", log: "E: Failed to fetch http://archive.ubuntu.com/ubuntu/dists/noble/InRelease\n"},
		{name: "not a package name", log: "E: Unable to locate package foo; rm -rf /\nE: Unable to locate package \x1b]0;title\x07\n"},
		{name: "a line too long to be apt's", log: "E: Unable to locate package " + strings.Repeat("a", maxExplanationLineBytes) + "\nE: Unable to locate package after\n", want: []string{"after"}},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := UnlocatedPackages(strings.NewReader(testCase.log)); !slices.Equal(got, testCase.want) {
				t.Errorf("UnlocatedPackages = %q, want %q", got, testCase.want)
			}
		})
	}
	var many strings.Builder
	for index := range 2 * maxUnlocatedPackages {
		many.WriteString("E: Unable to locate package name" + strings.Repeat("x", index) + "\n")
	}
	if got := UnlocatedPackages(strings.NewReader(many.String())); len(got) != maxUnlocatedPackages {
		t.Errorf("UnlocatedPackages returned %d names, want at most %d", len(got), maxUnlocatedPackages)
	}
}
