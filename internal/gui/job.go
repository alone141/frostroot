package gui

import (
	"context"
	"sync"
	"time"
)

// maxKeptEvents bounds the events of a job the server keeps for a page that
// connects late: a build's log is thousands of lines. A run of progress
// events of one phase is kept as its last, so what fills it is lines.
const maxKeptEvents = 20000

// subscriberBuffer is how many events may wait for a slow page before the
// server lets it go; it reconnects and is given what it missed.
const subscriberBuffer = 1024

// jobs is the server's one job, the pages that follow it, and when the
// server was last used.
type jobs struct {
	now   func() time.Time
	mutex sync.Mutex
	// lastID is the ID of the last event, of any job.
	lastID uint64
	// current is the job that runs, or the last one that ran; nil before
	// the first. kept are its events, oldest first, and cancel ends its
	// context.
	current *Job
	kept    []Event
	cancel  context.CancelFunc
	// done is closed when the current job has returned.
	done chan struct{}
	// closed is true once the server stops: no job starts after it.
	closed      bool
	subscribers map[*subscriber]struct{}
	// pageSeen is true once a page has followed the events.
	pageSeen bool
	// lastActive is when a request last came, a page last left, or a job
	// last ended.
	lastActive time.Time
}

// subscriber is a page that follows the events.
type subscriber struct {
	events chan Event
	// dropped is closed when the page fell behind and was let go.
	dropped chan struct{}
}

// newJobs returns no job, last active now.
func newJobs(now func() time.Time) *jobs {
	return &jobs{now: now, lastActive: now(), subscribers: map[*subscriber]struct{}{}}
}

// touch records that a page used the server.
func (j *jobs) touch() {
	j.mutex.Lock()
	defer j.mutex.Unlock()
	j.lastActive = j.now()
}

// runningLocked returns the job that runs, or nil. The caller holds the
// mutex.
func (j *jobs) runningLocked() *Job {
	if j.current == nil || (j.current.State != JobRunning && j.current.State != JobStopping) {
		return nil
	}
	return j.current
}

// runningJob returns a copy of the job that runs, or nil.
func (j *jobs) runningJob() *Job {
	j.mutex.Lock()
	defer j.mutex.Unlock()
	return copyJob(j.runningLocked())
}

// snapshot returns a copy of the current job, or nil before the first.
func (j *jobs) snapshot() *Job {
	j.mutex.Lock()
	defer j.mutex.Unlock()
	return copyJob(j.current)
}

// copyJob returns a copy of job that shares nothing with it a later change
// writes to.
func copyJob(job *Job) *Job {
	if job == nil {
		return nil
	}
	copied := *job
	return &copied
}

// start runs work as the one job, in its own goroutine, under ctx, which
// is the server's and not a request's: closing the page does not stop it.
// When a job already runs, it starts nothing and returns that job; once the
// server stops, it starts nothing and returns neither.
func (j *jobs) start(ctx context.Context, name JobName, dir string, work func(ctx context.Context, report func(Event)) Outcome) (started *Job, running *Job) {
	j.mutex.Lock()
	if j.closed {
		j.mutex.Unlock()
		return nil, nil
	}
	if running := j.runningLocked(); running != nil {
		defer j.mutex.Unlock()
		return nil, copyJob(running)
	}
	jobCtx, cancel := context.WithCancel(ctx)
	j.current = &Job{Name: name, State: JobRunning, Dir: dir, Started: j.now().UTC().Format(time.RFC3339), Cancellable: true}
	j.kept = nil
	j.cancel = cancel
	done := make(chan struct{})
	j.done = done
	j.publishJobLocked()
	started = copyJob(j.current)
	j.mutex.Unlock()
	go func() {
		defer close(done)
		defer cancel()
		outcome := work(jobCtx, j.report)
		j.finish(outcome)
	}()
	return started, nil
}

// finish records how the job ended and tells every page.
func (j *jobs) finish(outcome Outcome) {
	j.mutex.Lock()
	defer j.mutex.Unlock()
	j.current.State = JobSucceeded
	if outcome.Failure != nil || outcome.Result == nil {
		j.current.State = JobFailed
	}
	if outcome.Failure == nil && outcome.Result == nil {
		outcome.Failure = &Failure{Kind: FailureFailed, ExitCode: 2, Message: "the job returned no outcome"}
	}
	j.current.Outcome = &outcome
	j.current.Ended = j.now().UTC().Format(time.RFC3339)
	j.current.Cancellable = false
	j.lastActive = j.now()
	j.publishJobLocked()
}

// cancelRunning ends the context of the job that runs, which is then
// stopping until it has cleaned up. It returns the job, and whether its
// context was ended: not when none runs, or when it can no longer be
// stopped.
func (j *jobs) cancelRunning() (*Job, bool) {
	j.mutex.Lock()
	defer j.mutex.Unlock()
	running := j.runningLocked()
	if running == nil || !running.Cancellable {
		return copyJob(running), false
	}
	if running.State == JobRunning {
		running.State = JobStopping
		j.cancel()
		j.publishJobLocked()
	}
	return copyJob(running), true
}

// stopAndWait ends the context of the job that runs, if any, and waits for
// it to return, however long its cleanup takes: the server does not leave
// mmdebstrap or a guest behind when it stops.
func (j *jobs) stopAndWait() {
	j.mutex.Lock()
	j.closed = true
	done := j.done
	if running := j.runningLocked(); running != nil && running.State == JobRunning {
		running.State = JobStopping
		j.cancel()
		j.publishJobLocked()
	}
	j.mutex.Unlock()
	if done != nil {
		<-done
	}
}

// report is what the job tells its events through.
func (j *jobs) report(event Event) {
	j.mutex.Lock()
	defer j.mutex.Unlock()
	if event.Kind == EventJob {
		return // the server's own
	}
	j.publishLocked(event)
	if event.Kind == EventCannotCancel && j.current.Cancellable {
		j.current.Cancellable = false
		j.current.CannotCancel = event.Text
		j.publishJobLocked()
	}
}

// publishJobLocked tells every page the job as it now stands.
func (j *jobs) publishJobLocked() {
	j.publishLocked(Event{Kind: EventJob, Job: copyJob(j.current)})
}

// publishLocked numbers event, keeps it, and sends it to every page. A page
// too slow to take it is let go. The caller holds the mutex.
func (j *jobs) publishLocked(event Event) {
	j.lastID++
	event.ID = j.lastID
	j.keepLocked(event)
	for page := range j.subscribers {
		select {
		case page.events <- event:
		default:
			delete(j.subscribers, page)
			close(page.dropped)
		}
	}
}

// keepLocked keeps event for a page that connects later, folding a run of
// progress of one phase into its last.
func (j *jobs) keepLocked(event Event) {
	if last := len(j.kept) - 1; last >= 0 && event.Kind == EventProgress && j.kept[last].Kind == EventProgress && j.kept[last].Phase == event.Phase {
		j.kept = j.kept[:last]
	}
	if len(j.kept) >= maxKeptEvents {
		j.kept = j.kept[1:]
	}
	j.kept = append(j.kept, event)
}

// subscribe adds a page that follows the events. It returns the job as it
// stands and the kept events after afterID, every one when afterID is not
// an ID this server gave, so that a page that reconnects misses nothing it
// can still be given.
func (j *jobs) subscribe(afterID uint64) (*subscriber, *Job, []Event) {
	j.mutex.Lock()
	defer j.mutex.Unlock()
	page := &subscriber{events: make(chan Event, subscriberBuffer), dropped: make(chan struct{})}
	j.subscribers[page] = struct{}{}
	j.pageSeen = true
	if afterID > j.lastID {
		afterID = 0
	}
	var missed []Event
	for _, event := range j.kept {
		if event.ID > afterID {
			missed = append(missed, event)
		}
	}
	return page, copyJob(j.current), missed
}

// unsubscribe removes a page that left.
func (j *jobs) unsubscribe(page *subscriber) {
	j.mutex.Lock()
	defer j.mutex.Unlock()
	delete(j.subscribers, page)
	j.lastActive = j.now()
}

// idleAt returns how long, at the instant at, the server has had no page,
// no job and no request, or 0 while it has any.
func (j *jobs) idleAt(at time.Time) time.Duration {
	j.mutex.Lock()
	defer j.mutex.Unlock()
	if len(j.subscribers) > 0 || j.runningLocked() != nil {
		return 0
	}
	return at.Sub(j.lastActive)
}

// pageEverFollowed reports whether a page has followed the events since
// the server started.
func (j *jobs) pageEverFollowed() bool {
	j.mutex.Lock()
	defer j.mutex.Unlock()
	return j.pageSeen
}
