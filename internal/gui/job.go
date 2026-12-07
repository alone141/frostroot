package gui

import (
	"sync"
	"time"
)

// jobs is the server's one job, the pages that follow it, and when the
// server was last used.
type jobs struct {
	now   func() time.Time
	mutex sync.Mutex
	// lastActive is when a request last came, a page last left, or a job
	// last ended.
	lastActive time.Time
}

// newJobs returns no job, last active now.
func newJobs(now func() time.Time) *jobs {
	return &jobs{now: now, lastActive: now()}
}

// touch records that a page used the server.
func (j *jobs) touch() {
	j.mutex.Lock()
	defer j.mutex.Unlock()
	j.lastActive = j.now()
}
