package cli

import (
	"bytes"
	"os"
	"reflect"
	"slices"
	"testing"

	"frostroot/internal/builder"
)

// recordingSink records what a body tells it, as another caller than the
// command line would receive it.
type recordingSink struct {
	events []builder.ProgressEvent
	starts []workStart
	steps  []guestStep
	notes  []string
	// results are the lines for standard output.
	results []string
}

func (s *recordingSink) Report(event builder.ProgressEvent) { s.events = append(s.events, event) }
func (s *recordingSink) Start(work workStart)               { s.starts = append(s.starts, work) }
func (s *recordingSink) GuestStep(step guestStep)           { s.steps = append(s.steps, step) }
func (s *recordingSink) Note(text string)                   { s.notes = append(s.notes, text) }
func (s *recordingSink) Result(text string)                 { s.results = append(s.results, text) }

// phasesAndKinds returns the phase and kind of each event, without the
// lines, which name each build's own work directory.
func phasesAndKinds(events []builder.ProgressEvent) [][2]int {
	var shapes [][2]int
	for _, event := range events {
		shapes = append(shapes, [2]int{int(event.Phase), int(event.Kind)})
	}
	return shapes
}

// TestBuildTwiceInOneProcess: build's body, which a process that stays up
// may run more than once, runs a second time with the same App and does
// what it did the first: it prints nothing, changes neither the working
// directory nor the environment, leaves no hold on the recipe directory,
// and tells the second build what it told the first.
func TestBuildTwiceInOneProcess(t *testing.T) {
	recipeDir := newRecipeDir(t, "valid.toml")
	var stdout, stderr bytes.Buffer
	app := newBuildApp(t, recipeDir, &fakeBootstrapper{}, &stdout, &stderr)
	app.withDefaults()
	workingDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	environment := os.Environ()
	var sinks [2]*recordingSink
	for build := range sinks {
		sinks[build] = &recordingSink{}
		outcome, err := app.build(t.Context(), buildOptions{}, sinks[build])
		if err != nil {
			t.Fatalf("build %d: %v", build+1, err)
		}
		if !outcome.started || outcome.result.TarballPath == "" {
			t.Fatalf("build %d: outcome = %+v, want a tarball", build+1, outcome)
		}
	}
	if stdout.Len() != 0 || stderr.Len() != 0 {
		t.Errorf("the body printed:\n%s%s", stdout.String(), stderr.String())
	}
	if got, err := os.Getwd(); err != nil || got != workingDir {
		t.Errorf("working directory = %q, %v; want %q", got, err, workingDir)
	}
	if !slices.Equal(os.Environ(), environment) {
		t.Error("the environment changed")
	}
	first, second := sinks[0], sinks[1]
	if len(first.starts) != 1 || !reflect.DeepEqual(first.starts, second.starts) {
		t.Errorf("starts = %+v, then %+v; want one, the same", first.starts, second.starts)
	}
	if !slices.Equal(first.notes, second.notes) || !slices.Equal(first.results, second.results) {
		t.Errorf("lines = %q %q, then %q %q; want the same", first.notes, first.results, second.notes, second.results)
	}
	if len(first.events) == 0 || !slices.Equal(phasesAndKinds(first.events), phasesAndKinds(second.events)) {
		t.Errorf("events = %v, then %v; want the same", phasesAndKinds(first.events), phasesAndKinds(second.events))
	}
	hold, err := builder.HoldRecipeDir(app.Getenv, app.holdRoot, recipeDir, "build")
	if err != nil {
		t.Fatalf("the recipe directory is still held: %v", err)
	}
	hold.Release()
}
