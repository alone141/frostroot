package gui

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"time"
)

// keepAliveInterval is how often the event stream says something when
// nothing happens, so that a page that went away is noticed.
const keepAliveInterval = 25 * time.Second

// jobNoun is how a refusal names a job.
var jobNoun = map[JobName]string{
	JobBuild:        "a build",
	JobOfflineBuild: "an offline build",
	JobVendor:       "vendor",
	JobGuestFetch:   "the guest image's fetch",
	JobImport:       "an import",
}

// knownImage returns the image Commands lists at dir. A page names an
// image by its folder, and only a folder the GUI knows is passed on.
func (s *Server) knownImage(dir string) (Image, bool) {
	if dir == "" || !filepath.IsAbs(dir) {
		return Image{}, false
	}
	for _, image := range s.options.Commands.Images() {
		if filepath.Clean(image.Dir) == filepath.Clean(dir) {
			return image, true
		}
	}
	return Image{}, false
}

// readKnownDir decodes a request whose dir must be an image the GUI knows,
// and answers the refusal itself: ok is false once it has.
func (s *Server) readKnownDir(w http.ResponseWriter, r *http.Request, value any, dir func() string) bool {
	if err := readJSON(w, r, value); err != nil {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return false
	}
	if _, known := s.knownImage(dir()); !known {
		s.writeError(w, http.StatusNotFound, "no image the GUI knows is in that folder")
		return false
	}
	return true
}

// startJob starts work as the one job and answers with it, or, when a job
// runs, refuses with the one that runs.
func (s *Server) startJob(w http.ResponseWriter, name JobName, dir string, work func(ctx context.Context, report func(Event)) Outcome) {
	// The server's context, not the request's: closing the page does not
	// stop a fifteen-minute build.
	started, running := s.jobs.start(context.Background(), name, dir, work)
	if started == nil && running == nil {
		s.writeError(w, http.StatusServiceUnavailable, "frostroot is stopping")
		return
	}
	if running != nil {
		message := fmt.Sprintf("%s is running; one job runs at a time", jobNoun[running.Name])
		if running.Dir != "" {
			message = fmt.Sprintf("%s of %s is running; one job runs at a time", jobNoun[running.Name], running.Dir)
		}
		s.writeJSON(w, http.StatusConflict, apiError{Error: message, Job: running})
		return
	}
	s.writeJSON(w, http.StatusAccepted, started)
}

// startBuild answers POST /api/jobs/build.
func (s *Server) startBuild(w http.ResponseWriter, r *http.Request) {
	var request BuildRequest
	if !s.readKnownDir(w, r, &request, func() string { return request.Dir }) {
		return
	}
	name := JobBuild
	if request.Offline {
		name = JobOfflineBuild
	}
	s.startJob(w, name, request.Dir, func(ctx context.Context, report func(Event)) Outcome {
		return s.options.Commands.Build(ctx, request, report)
	})
}

// startVendor answers POST /api/jobs/vendor.
func (s *Server) startVendor(w http.ResponseWriter, r *http.Request) {
	var request VendorRequest
	if !s.readKnownDir(w, r, &request, func() string { return request.Dir }) {
		return
	}
	s.startJob(w, JobVendor, request.Dir, func(ctx context.Context, report func(Event)) Outcome {
		return s.options.Commands.Vendor(ctx, request, report)
	})
}

// startGuestFetch answers POST /api/jobs/guest-fetch.
func (s *Server) startGuestFetch(w http.ResponseWriter, r *http.Request) {
	var request GuestFetchRequest
	if err := readJSON(w, r, &request); err != nil {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.startJob(w, JobGuestFetch, "", func(ctx context.Context, report func(Event)) Outcome {
		return s.options.Commands.GuestFetch(ctx, request, report)
	})
}

// startImport answers POST /api/jobs/import.
func (s *Server) startImport(w http.ResponseWriter, r *http.Request) {
	var request ImportRequest
	if !s.readKnownDir(w, r, &request, func() string { return request.Dir }) {
		return
	}
	s.startJob(w, JobImport, request.Dir, func(ctx context.Context, report func(Event)) Outcome {
		return s.options.Commands.Import(ctx, request, report)
	})
}

// cancelJob answers POST /api/jobs/cancel: it ends the running job's
// context, as one Ctrl-C does, or says truthfully why it cannot.
func (s *Server) cancelJob(w http.ResponseWriter, r *http.Request) {
	if err := readJSON(w, r, &struct{}{}); err != nil {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	job, ended := s.jobs.cancelRunning()
	switch {
	case job == nil:
		s.writeError(w, http.StatusConflict, "no job is running")
	case !ended:
		s.writeJSON(w, http.StatusConflict, apiError{Error: "the job can no longer be stopped: " + job.CannotCancel, Job: job})
	default:
		s.writeJSON(w, http.StatusAccepted, job)
	}
}

// currentJob answers GET /api/job: the job that runs, or the last one,
// with its outcome; null before the first.
func (s *Server) currentJob(w http.ResponseWriter, _ *http.Request) {
	s.writeJSON(w, http.StatusOK, s.jobs.snapshot())
}

// events answers GET /api/events, the stream EventSource reads: first the
// job as it stands, then the events of the job the page has not had, then
// each as it comes. A page that reconnects says, as EventSource does, the
// last event it had.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	flusher, canFlush := w.(http.Flusher)
	if !canFlush {
		s.writeError(w, http.StatusInternalServerError, "this connection cannot stream")
		return
	}
	lastID := r.Header.Get("Last-Event-ID")
	if lastID == "" {
		lastID = r.URL.Query().Get("lastEventId")
	}
	afterID, err := strconv.ParseUint(lastID, 10, 64)
	if lastID != "" && err != nil {
		s.writeError(w, http.StatusBadRequest, "Last-Event-ID is not an event's")
		return
	}
	page, job, missed := s.jobs.subscribe(afterID)
	defer s.jobs.unsubscribe(page)
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	// The job as it stands has no ID, so that it does not move the page's
	// place in the stream.
	if !s.writeEvent(w, Event{Kind: EventJob, Job: job}, false) {
		return
	}
	for _, event := range missed {
		if !s.writeEvent(w, event, true) {
			return
		}
	}
	flusher.Flush()
	keepAlive := time.NewTicker(keepAliveInterval)
	defer keepAlive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.stopping:
			return
		case <-page.dropped:
			return // it reconnects and is given what it missed
		case <-keepAlive.C:
			if _, err := fmt.Fprint(w, ": keep-alive\n\n"); err != nil {
				return
			}
		case event := <-page.events:
			if !s.writeEvent(w, event, true) {
				return
			}
		}
		flusher.Flush()
	}
}

// writeEvent writes one server-sent event, and reports whether it could.
func (s *Server) writeEvent(w http.ResponseWriter, event Event, withID bool) bool {
	data, err := json.Marshal(event)
	if err != nil {
		s.logger.Printf("encoding an event: %v", err)
		return false
	}
	if withID {
		if _, err := fmt.Fprintf(w, "id: %d\n", event.ID); err != nil {
			return false
		}
	}
	_, err = fmt.Fprintf(w, "data: %s\n\n", data)
	return err == nil
}
