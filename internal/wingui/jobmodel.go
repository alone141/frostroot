package wingui

import (
	"regexp"
	"strconv"
	"strings"

	"frostroot/internal/gui"
)

// maxLogLines bounds the lines of a job the window keeps: a build's log is
// thousands of lines, and the whole of it goes to the file frostroot names.
const maxLogLines = 20000

// guestStepCount is how many steps a build in the guest has before it is
// done, which the bar divides by.
const guestStepCount = 7

// rowState is where a step or a phase of a job is.
type rowState int

const (
	rowWaiting rowState = iota
	rowRunning
	rowDone
)

// jobRow is a line of a job's checklist: a step of a build in the guest,
// or a phase.
type jobRow struct {
	title string
	state rowState
	// nested is true for a phase of the build that runs inside the guest,
	// which is shown under that step.
	nested bool
}

// jobModel is what a job has told so far, as the running page shows it:
// the checklist, how far the bar is, the line under it, and the log.
type jobModel struct {
	name gui.JobName
	rows []jobRow
	// phaseRows is the row of each phase, by its title, and phaseOrder the
	// phases in the order they were told.
	phaseRows  map[string]int
	phaseOrder []string
	finished   map[string]bool
	// currentPhase is the phase that runs, and fraction how far it is.
	currentPhase string
	fraction     float64
	// steps counts the steps of a build in the guest that have begun, and
	// lastStep is the row of the last; -1 before the first. inBuildStep is
	// true while that step is the build itself.
	steps       int
	lastStep    int
	inBuildStep bool
	// percent is guest fetch's own progress, -1 until it has told one.
	percent int
	// label is the line under the bar.
	label string
	// logFile is the sentence that names the file the whole log goes to.
	logFile string
	log     []string
	// guestNotes are the lines the guest's frostroot said, which a build
	// that stopped on something to fix is explained by.
	guestNotes []string
}

// newJobModel returns the model of a job that has told nothing yet.
func newJobModel(name gui.JobName) *jobModel {
	return &jobModel{name: name, phaseRows: map[string]int{}, finished: map[string]bool{}, lastStep: -1, percent: -1, label: "Starting"}
}

// fetchPercent finds guest fetch's progress in the note it prints at every
// tenth.
var fetchPercent = regexp.MustCompile(`(\d{1,3})% of `)

// apply takes one event in. It returns the text the event adds to the log,
// with its line break, and whether the checklist changed.
func (m *jobModel) apply(event gui.Event) (logged string, rowsChanged bool) {
	switch event.Kind {
	case gui.EventStarted:
		for _, phase := range event.Phases {
			m.addPhase(phase)
		}
		return m.addLog(event.Text), len(event.Phases) > 0
	case gui.EventStep:
		if m.lastStep >= 0 {
			m.rows[m.lastStep].state = rowDone
		}
		m.rows = append(m.rows, jobRow{title: stripped(event.Text), state: rowRunning})
		m.lastStep = len(m.rows) - 1
		m.inBuildStep = event.Step == "build"
		m.steps++
		m.label = stripped(event.Text)
		return m.addLog(event.Text), true
	case gui.EventPhaseStarted:
		if m.currentPhase != "" && m.currentPhase != event.Phase && !m.finished[m.currentPhase] {
			m.markPhase(m.currentPhase, rowDone)
		}
		m.currentPhase, m.fraction = event.Phase, 0
		m.markPhase(event.Phase, rowRunning)
		m.label = event.Phase
		return "", true
	case gui.EventPhaseFinished:
		m.finished[event.Phase] = true
		m.markPhase(event.Phase, rowDone)
		return "", true
	case gui.EventProgress:
		m.fraction = 0
		if event.Total > 0 {
			m.fraction = float64(event.Done) / float64(event.Total)
		}
		m.label = event.Phase
		if event.Summary != "" {
			m.label += ": " + event.Summary
		}
		return "", false
	case gui.EventLogFile:
		m.logFile = "The whole log goes to " + stripped(event.Text) + "."
		return m.addLog(event.Text), false
	case gui.EventNote:
		if m.name == gui.JobGuestFetch {
			if found := fetchPercent.FindStringSubmatch(event.Text); found != nil {
				if percent, err := strconv.Atoi(found[1]); err == nil {
					m.percent = percent
				}
			}
		}
		if m.inBuildStep {
			m.guestNotes = append(m.guestNotes, strings.TrimSuffix(event.Text, "\n"))
		}
		if said := stripped(event.Text); said != "" {
			m.label = said
		}
		return m.addLog(event.Text), false
	case gui.EventCannotCancel, gui.EventJob:
		return "", false
	}
	return m.addLog(event.Text), false
}

// addPhase adds a phase's row, once.
func (m *jobModel) addPhase(phase string) int {
	if row, known := m.phaseRows[phase]; known {
		return row
	}
	m.rows = append(m.rows, jobRow{title: phase, nested: m.inBuildStep})
	m.phaseRows[phase] = len(m.rows) - 1
	m.phaseOrder = append(m.phaseOrder, phase)
	return len(m.rows) - 1
}

func (m *jobModel) markPhase(phase string, state rowState) {
	m.rows[m.addPhase(phase)].state = state
}

// addLog keeps text as a line of the log and returns it as the log shows
// it: with one line break.
func (m *jobModel) addLog(text string) string {
	if text == "" {
		return ""
	}
	line := strings.TrimSuffix(text, "\n")
	if len(m.log) >= maxLogLines {
		m.log = m.log[1:]
	}
	m.log = append(m.log, line)
	return line + "\r\n"
}

// permille is how far the bar is, of 1000: by phases when the job told
// its phases, by the steps of a build in the guest otherwise, and by guest
// fetch's own percent.
func (m *jobModel) permille() int {
	fraction := 0.0
	switch {
	case len(m.phaseOrder) > 0:
		done := 0
		for _, phase := range m.phaseOrder {
			if m.finished[phase] {
				done++
			}
		}
		partial := 0.0
		if m.currentPhase != "" && !m.finished[m.currentPhase] {
			partial = m.fraction
		}
		fraction = (float64(done) + partial) / float64(len(m.phaseOrder))
	case m.steps > 0:
		fraction = float64(m.steps-1) / guestStepCount
	case m.percent >= 0:
		fraction = float64(m.percent) / 100
	}
	return max(0, min(1000, int(fraction*1000+0.5)))
}

// rowStateNames are what the checklist says of a row.
var rowStateNames = map[rowState]string{rowWaiting: "", rowRunning: "now", rowDone: "done"}

// checklist returns the rows as a list shows them.
func (m *jobModel) checklist() []Option {
	options := make([]Option, 0, len(m.rows))
	for index, row := range m.rows {
		title := row.title
		if row.nested {
			title = "    " + title
		}
		options = append(options, Option{Value: strconv.Itoa(index), Label: title, Detail: rowStateNames[row.state]})
	}
	return options
}

// currentRow returns the Value of the row that runs, the innermost when a
// phase runs inside a step, or "" when none does: the list shows it chosen
// and keeps it in sight.
func (m *jobModel) currentRow() string {
	for index := len(m.rows) - 1; index >= 0; index-- {
		if m.rows[index].state == rowRunning {
			return strconv.Itoa(index)
		}
	}
	return ""
}

// logText returns the log as the window shows it.
func (m *jobModel) logText() string {
	if len(m.log) == 0 {
		return ""
	}
	return strings.Join(m.log, "\r\n") + "\r\n"
}
