package cli

import (
	"context"
	"fmt"
	"io"

	"frostroot/internal/builder"
	"frostroot/internal/remote"
	"frostroot/internal/tui"
)

// sink is what the body of a command tells as it runs, in place of
// printing it: the command line prints each as the command always has,
// and another caller can show it its own way. A body calls it from one
// goroutine at a time.
type sink interface {
	// Report is a step of the phases of a build or a vendor run.
	Report(event builder.ProgressEvent)
	// Start says that the work the phases describe begins, and with what:
	// the screen the full-screen interface shows it on, and the line the
	// plain interface prints instead.
	Start(work workStart)
	// GuestStep says that a step of a build in the guest begins.
	GuestStep(step guestStep)
	// Note is information or a warning, in the command line's words and
	// with its line break, which the command line prints on standard error.
	Note(text string)
	// Result is part of what the command made, in the command line's words
	// and with its line break, which the command line prints on standard
	// output.
	Result(text string)
}

// workStart is what the work behind a progress screen is.
type workStart struct {
	screen tui.Screen
	// line is the plain interface's line for it: "frostroot: building ...".
	line string
}

// guestStep is a step of a build in the guest, with what its words name.
type guestStep struct {
	step       remote.Step
	inputCount int    // the files the build reads, which cross into the guest
	outputNoun string // "tarball" or "image"
}

// lineSink prints what a body tells as lines: a build's and a vendor run's
// progress as plainProgress words it, and everything else as it is. It is
// what a command shows without a terminal, in a log, or with --plain.
type lineSink struct {
	stdout, stderr io.Writer
	progress       *plainProgress
	// started is called once the work's line is printed, when set: build
	// arms its second Ctrl-C there.
	started func()
}

// lines returns the sink that prints on the App's own streams.
func (a *App) lines() *lineSink {
	return &lineSink{stdout: a.Stdout, stderr: a.Stderr, progress: newPlainProgress(a.Stderr)}
}

// Report implements sink.
func (s *lineSink) Report(event builder.ProgressEvent) { s.progress.Report(event) }

// Start implements sink.
func (s *lineSink) Start(work workStart) {
	s.Note(work.line)
	if s.started != nil {
		s.started()
	}
}

// GuestStep implements sink.
func (s *lineSink) GuestStep(step guestStep) { s.Note(guestStepLine(step)) }

// Note implements sink. A failed write to the terminal has nowhere better
// to be reported; see App.stdoutf.
func (s *lineSink) Note(text string) { _, _ = fmt.Fprint(s.stderr, text) }

// Result implements sink; see Note about the discarded error.
func (s *lineSink) Result(text string) { _, _ = fmt.Fprint(s.stdout, text) }

// screenSink hands the progress of a body to the full-screen interface,
// which shows the screen once the work starts; what the body says besides
// is printed as lineSink prints it, before the screen and after it.
type screenSink struct {
	*lineSink
	events chan<- builder.ProgressEvent
	// screens takes the screen when the work starts. It is not buffered,
	// so that Start returns only once the screen is taken.
	screens chan<- tui.Screen
}

// Report implements sink.
func (s *screenSink) Report(event builder.ProgressEvent) { s.events <- event }

// Start implements sink.
func (s *screenSink) Start(work workStart) { s.screens <- work.screen }

// runBehindScreen runs work, a command's body, behind the full-screen
// progress screen, which it shows from the work's Start until the work
// ends. In the raw terminal Ctrl-C is a key, not a signal: the screen
// cancels the work on the first press and stays up until it has cleaned
// up; a second press closes the screen and leaves the work to finish on
// its own. A signal still cancels it through ctx. shown is false when the
// work ended before it started, and then outcome carries its error alone.
// waitingNote is what is said when the screen fails and the work goes on
// without it.
func (a *App) runBehindScreen(ctx context.Context, work func(ctx context.Context, out sink) error, waitingNote string) (outcome tui.Outcome, shown bool) {
	workCtx, cancelWork := context.WithCancel(ctx)
	defer cancelWork()
	events := make(chan builder.ProgressEvent, progressEventBuffer)
	screens := make(chan tui.Screen)
	done := make(chan error, 1)
	ended := make(chan struct{})
	var workErr error
	go func() {
		defer close(ended)
		workErr = work(workCtx, &screenSink{lineSink: a.lines(), events: events, screens: screens})
		// Closing events is what publishes workErr to whoever drains the
		// channel; done is the screen's.
		close(events)
		done <- workErr
	}()
	var screen tui.Screen
	select {
	case screen = <-screens:
	case <-ended:
		// Start was never called: ended is closed only once the work has
		// returned, and a Start it made blocked until the screen was taken.
		return tui.Outcome{Err: <-done, Interrupted: ctx.Err() != nil}, false
	}
	outcome, err := tui.RunProgress(screen, events, done, cancelWork, a.Stdin, a.Stdout)
	if err != nil {
		// The screen failed; the work did not. Follow it as the plain
		// interface would. Not by reading done: a screen that failed leaves
		// its own goroutine waiting on done, which takes the one result the
		// work sends.
		a.stderrf("frostroot: %v; %s\n", err, waitingNote)
		a.followWithoutScreen(events)
		outcome = tui.Outcome{Err: workErr, Interrupted: ctx.Err() != nil}
	}
	return outcome, true
}

// followWithoutScreen stands in for a progress screen that failed: it
// prints the events the work goes on sending as plain lines, the way
// --plain would, until the work closes the channel, which it does once its
// result is written. Waiting for the result alone hung frostroot for good:
// the work filled the channel's buffer, blocked in its progress callback,
// never reached its result, and never saw a signal, so only SIGKILL ended
// it, with mmdebstrap still running.
func (a *App) followWithoutScreen(events <-chan builder.ProgressEvent) {
	plain := newPlainProgress(a.Stderr)
	for event := range events {
		plain.Report(event)
	}
}
