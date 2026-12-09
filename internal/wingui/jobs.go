package wingui

import (
	"context"
	"time"

	"frostroot/internal/gui"
)

// startJob runs work as the one job and shows it. When a job already runs
// it starts nothing, says which, and returns false: gui.Commands' jobs are
// not safe to run two at a time.
func (c *Controller) startJob(name gui.JobName, dir string, work func(ctx context.Context, report func(gui.Event)) gui.Outcome) bool {
	if c.jobRunning() {
		c.setNotice(ToneWarn, "One thing at a time.", jobSentence(c.job.job, c.imageName(c.job.job.Dir))+" is running. It is shown under Images.")
		c.render()
		return false
	}
	ctx, cancelJob := context.WithCancel(c.ctx)
	run := &runningJob{
		job:    gui.Job{Name: name, State: gui.JobRunning, Dir: dir, Started: c.now().UTC().Format(time.RFC3339), Cancellable: true},
		model:  newJobModel(name),
		cancel: cancelJob,
	}
	c.job = run
	c.offer, c.offerAsked, c.status, c.mirrorAsked, c.mirror, c.logShown = nil, false, "", false, "", false
	c.navigate(route{name: routeJob})
	c.spawn(func() {
		outcome := work(ctx, func(event gui.Event) { c.report(run, event) })
		cancelJob()
		c.host.Post(func() {
			c.takeEvents()
			c.finish(run, outcome)
		})
	})
	return true
}

// report is what a job tells its events through, from its own goroutine:
// they are queued, and the window's thread is woken once for all that
// wait, so that a build that prints thousands of lines does not flood it.
func (c *Controller) report(run *runningJob, event gui.Event) {
	c.mutex.Lock()
	c.queue = append(c.queue, queuedEvent{run: run, event: event})
	wake := !c.queuedPost
	c.queuedPost = true
	c.mutex.Unlock()
	if wake {
		c.host.Post(c.takeEvents)
	}
}

// takeEvents takes in the events that wait and shows what they change, in
// one go.
func (c *Controller) takeEvents() {
	c.mutex.Lock()
	queued := c.queue
	c.queue, c.queuedPost = nil, false
	c.mutex.Unlock()
	logged, rowsChanged, redraw := "", false, false
	for _, told := range queued {
		if told.run != c.job {
			continue // an earlier job's, told late
		}
		if told.event.Kind == gui.EventCannotCancel && told.run.job.Cancellable {
			told.run.job.Cancellable, told.run.job.CannotCancel = false, told.event.Text
			redraw = true
			continue
		}
		added, changed := told.run.model.apply(told.event)
		logged += added
		rowsChanged = rowsChanged || changed
	}
	if c.route.name != routeJob || !c.jobRunning() {
		return
	}
	if redraw {
		c.render()
		return
	}
	model := c.job.model
	if logged != "" {
		c.host.AppendText("log", logged)
	}
	c.host.SetProgress("bar", model.permille())
	c.host.SetText("label", model.label)
	c.host.SetText("log-file", model.logFile)
	if rowsChanged {
		c.host.SetOptions("steps", model.checklist(), model.currentRow())
	}
}

// finish records how the job ended and shows it.
func (c *Controller) finish(run *runningJob, outcome gui.Outcome) {
	run.job.State = gui.JobSucceeded
	if outcome.Failure != nil || outcome.Result == nil {
		run.job.State = gui.JobFailed
	}
	if outcome.Failure == nil && outcome.Result == nil {
		outcome.Failure = &gui.Failure{Kind: gui.FailureFailed, ExitCode: 2, Message: "the job returned no outcome"}
	}
	run.job.Outcome = &outcome
	run.job.Ended = c.now().UTC().Format(time.RFC3339)
	run.job.Cancellable = false
	if c.closing {
		c.stop()
		c.host.Close()
		return
	}
	if c.hidden {
		c.hidden = false
	}
	c.host.Attention()
	if c.route.name != routeJob && c.route.name != routeHome {
		return // a form is being filled in: home says it when it is next shown
	}
	c.generation++
	c.reloadImages(c.render)
}

// cancelJob ends the context of the job that runs, which is then stopping
// until it has cleaned up.
func (c *Controller) cancelJob() {
	if !c.jobRunning() {
		return
	}
	job := &c.job.job
	if !job.Cancellable {
		c.setNotice(ToneWarn, "It cannot be stopped now.", cannotCancelSentence(*job))
		c.render()
		return
	}
	if job.State == gui.JobRunning {
		job.State = gui.JobStopping
		c.job.cancel()
	}
	if c.route.name == routeJob {
		c.render()
	}
}

// cannotCancelSentence says why a job can no longer be stopped.
func cannotCancelSentence(job gui.Job) string {
	if job.CannotCancel != "" {
		return stripped(job.CannotCancel) + "."
	}
	return "It can no longer be stopped."
}

// startBuild builds the image in dir, or rebuilds it exactly when offline.
func (c *Controller) startBuild(dir string, offline bool) bool {
	return c.startBuildWith(gui.BuildRequest{Dir: dir, Offline: offline})
}

func (c *Controller) startBuildWith(request gui.BuildRequest) bool {
	name := gui.JobBuild
	if request.Offline {
		name = gui.JobOfflineBuild
	}
	return c.startJob(name, request.Dir, func(ctx context.Context, report func(gui.Event)) gui.Outcome {
		return c.commands.Build(ctx, request, report)
	})
}

// startVendor makes the image in dir rebuildable offline.
func (c *Controller) startVendor(dir string) bool {
	return c.startVendorWith(gui.VendorRequest{Dir: dir})
}

func (c *Controller) startVendorWith(request gui.VendorRequest) bool {
	return c.startJob(gui.JobVendor, request.Dir, func(ctx context.Context, report func(gui.Event)) gui.Outcome {
		return c.commands.Vendor(ctx, request, report)
	})
}

// startGuestFetch gets the guest image.
func (c *Controller) startGuestFetch(request gui.GuestFetchRequest) bool {
	return c.startJob(gui.JobGuestFetch, "", func(ctx context.Context, report func(gui.Event)) gui.Outcome {
		return c.commands.GuestFetch(ctx, request, report)
	})
}

// startImport registers the image in dir as a WSL distribution.
func (c *Controller) startImport(request gui.ImportRequest) bool {
	return c.startJob(gui.JobImport, request.Dir, func(ctx context.Context, report func(gui.Event)) gui.Outcome {
		return c.commands.Import(ctx, request, report)
	})
}

// retryJob starts the job that ended again, as it was asked.
func (c *Controller) retryJob(job gui.Job) {
	switch job.Name {
	case gui.JobBuild, gui.JobOfflineBuild:
		c.startBuild(job.Dir, job.Name == gui.JobOfflineBuild)
	case gui.JobVendor:
		c.startVendor(job.Dir)
	case gui.JobGuestFetch:
		c.navigate(route{name: routeGuest})
	case gui.JobImport:
		c.navigate(route{name: routeImport, dir: job.Dir})
	}
}
