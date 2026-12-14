// Package gui serves frostroot's pages on a local address, for someone who
// has never opened a terminal: the HTTP server, its security, and the one
// job it runs at a time. It does nothing of its own. Every question, every
// recipe, every build and every failure is frostroot's, reached through
// Commands, which internal/cli implements with the commands' own bodies.
//
// It imports form and the standard library only. It never prints and never
// exits: it returns errors, and logs refusals to the writer it is given.
package gui

import (
	"context"

	"frostroot/internal/form"
)

// Commands is what the server asks of frostroot. internal/cli implements it
// by calling what its commands call, so that what a page does is what the
// command line does. A dir is an image folder: one Images lists, which the
// server checks before it passes one on, or one OpenFolder is asked to add.
type Commands interface {
	// Readiness checks what a build needs of this host, as build checks it
	// before it starts.
	Readiness(ctx context.Context) Readiness
	// Images lists the image folders the GUI knows: those it made and those
	// it was asked to open.
	Images() []Image
	// OpenFolder adds dir, a folder holding a frostroot.toml, to Images.
	OpenFolder(dir string) (Image, error)
	// Form returns the questions and the answers they start from: the
	// recipe's in dir, or a new image's when dir is "".
	Form(dir string) (Form, error)
	// CheckAnswers says what is wrong with answers and what the recipe they
	// make would say, without writing it.
	CheckAnswers(dir string, answers form.Values) (Check, error)
	// WriteAnswers writes the recipe the answers make into dir, or into a
	// new image folder named after the image when dir is "".
	WriteAnswers(ctx context.Context, dir string, answers form.Values) (Written, error)
	// Search looks names up in the package index a search field searches.
	Search(ctx context.Context, request SearchRequest) (SearchResult, error)
	// Build, Vendor, GuestFetch and Import are the jobs. Each tells report
	// what it does as it goes, from one goroutine at a time, and returns how
	// it ended. A done ctx interrupts it, as Ctrl-C interrupts the command.
	Build(ctx context.Context, request BuildRequest, report func(Event)) Outcome
	Vendor(ctx context.Context, request VendorRequest, report func(Event)) Outcome
	GuestFetch(ctx context.Context, request GuestFetchRequest, report func(Event)) Outcome
	Import(ctx context.Context, request ImportRequest, report func(Event)) Outcome
	// ShowInFolder opens the file manager at path, on the machine the server
	// runs on.
	ShowInFolder(path string) error
	// AddCertificate copies the certificate authority in file, PEM or DER,
	// into dir's certs/ folder as PEM, and returns the path, relative to dir,
	// that the recipe's certificates name it by. It changes no recipe.
	AddCertificate(dir, file string) (string, error)
	// CheckFolder says whether folder, an absolute path, can take a new
	// image, without changing anything.
	CheckFolder(folder string) FolderCheck
	// WriteNewImage writes the recipe the answers make into folder, which
	// CheckFolder accepts, as init does, and lists it as an opened folder;
	// with folder "" it is WriteAnswers of a new image, under the data
	// directory.
	WriteNewImage(ctx context.Context, folder string, answers form.Values) (Written, error)
	// CheckImportName says whether import would take name for a new WSL
	// distribution, by import's own check, without changing anything.
	CheckImportName(name string) NameCheck
	// StoreCertificate reads the certificates host presents and offers the
	// authority in this machine's own store that issued them, trusting
	// nothing; the server asks it only for the host the last job's failure
	// names.
	StoreCertificate(ctx context.Context, host string) (StoreCertificate, error)
	// SaveStoreCertificate writes the certificate StoreCertificate offered
	// with that SHA-256 to a file of its own, as PEM, and returns its path,
	// which is then used as a file the picker chose.
	SaveStoreCertificate(sha256 string) (string, error)
	// RemoveImage takes the image in dir off Images. A folder the GUI made
	// under its data directory goes to the Recycle Bin whole, where it can
	// be restored from; an Opened folder is only forgotten, and its files
	// stay where they are. Nothing is deleted outright.
	RemoveImage(dir string) (Removed, error)
}

// Removed is what RemoveImage did.
type Removed struct {
	// Recycled is true when the folder went to the Recycle Bin, and false
	// when it was only taken off the list.
	Recycled bool `json:"recycled"`
}

// StoreCertificate is the certificate authority this machine's store
// holds that signed what a host presented, said as text.
type StoreCertificate struct {
	Host string `json:"host"`
	// Found is false when there is none; Problem then says why.
	Found   bool   `json:"found"`
	Problem string `json:"problem,omitempty"`
	Subject string `json:"subject,omitempty"`
	Issuer  string `json:"issuer,omitempty"`
	// NotBefore and NotAfter are its validity, in RFC 3339.
	NotBefore string `json:"notBefore,omitempty"`
	NotAfter  string `json:"notAfter,omitempty"`
	// SHA256 is its fingerprint, the SHA-256 of its DER, in hex.
	SHA256 string `json:"sha256,omitempty"`
}

// FolderCheck is what CheckFolder says of a folder for a new image.
type FolderCheck struct {
	Folder string `json:"folder"`
	// Usable is true when the folder is new, empty, or holds only what
	// frostroot writes beside a recipe; Problem says why not otherwise.
	Usable  bool   `json:"usable"`
	Problem string `json:"problem,omitempty"`
	// HasImage is true when the folder holds a frostroot.toml already: it
	// is opened, never written over.
	HasImage bool `json:"hasImage,omitempty"`
}

// NameCheck is what CheckImportName says of a name for a WSL distribution.
type NameCheck struct {
	Name string `json:"name"`
	// Offered is false where import is not offered: off Windows. Problem
	// then says so in import's words.
	Offered bool `json:"offered"`
	// Free is true when import would take the name; Problem says why not
	// otherwise, in import's words.
	Free    bool   `json:"free"`
	Problem string `json:"problem,omitempty"`
	// Suggestion is a free name like it, offered when Name is taken.
	Suggestion string `json:"suggestion,omitempty"`
}

// Readiness is what a build needs of this host and whether it has it.
type Readiness struct {
	Ready bool `json:"ready"`
	// InGuest is true where a build runs in the Linux guest under QEMU: on
	// Windows.
	InGuest bool `json:"inGuest"`
	// Missing is the first thing missing, as build says it, and nil when
	// nothing is. It is one: the check stops at the first, as build does, so
	// a page shows the next piece once this one is in place.
	Missing *Failure `json:"missing,omitempty"`
	// Mmdebstrap is the mmdebstrap a build on Linux runs.
	Mmdebstrap string `json:"mmdebstrap,omitempty"`
	// LinuxBinary is where the Linux frostroot goes, GuestDir where guest
	// fetch puts the guest image, and WorkRoot where the guest's overlay goes.
	LinuxBinary string `json:"linuxBinary,omitempty"`
	GuestDir    string `json:"guestDir,omitempty"`
	WorkRoot    string `json:"workRoot,omitempty"`
	// GuestDownloadBytes and GuestDiskBytes are the pinned guest image's
	// sizes, compressed and on disk, where a build runs in the guest.
	GuestDownloadBytes int64 `json:"guestDownloadBytes,omitempty"`
	GuestDiskBytes     int64 `json:"guestDiskBytes,omitempty"`
}

// Image is an image folder: its recipe, and what has been made from it.
type Image struct {
	Dir string `json:"dir"`
	// Opened is true for a folder the GUI was asked to open, or a new
	// image written into a folder of the person's choosing: one it did not
	// make under its data directory, whose files are the person's.
	Opened bool `json:"opened,omitempty"`
	// Problem is why the recipe cannot be read, and the rest is empty.
	Problem string `json:"problem,omitempty"`
	Name    string `json:"name,omitempty"`
	Distro  string `json:"distro,omitempty"`
	Release string `json:"release,omitempty"`
	Target  string `json:"target,omitempty"`
	// Locked is true when frostroot.lock is there; LockedAt is when it was
	// written, in RFC 3339.
	Locked   bool   `json:"locked"`
	LockedAt string `json:"lockedAt,omitempty"`
	// Output is the tarball or the disk image the recipe builds, relative to
	// Dir, whether it is there or not; Built says it is, and OutputSize is
	// its size.
	Output     string `json:"output,omitempty"`
	Built      bool   `json:"built"`
	OutputSize int64  `json:"outputSize,omitempty"`
	// Vendored is true when every file the lock names is in vendor/ with
	// the size the lock records: what an offline build reads. It is not a
	// check of the checksums, which build --offline makes.
	Vendored bool `json:"vendored"`
	// VendoredBytes is the sum of the sizes the lock records for the files
	// it names, once Vendored, and 0 when the lock leaves a size out.
	VendoredBytes int64 `json:"vendoredBytes,omitempty"`
	// Changed is true when the recipe changed since the lock was written,
	// in a way build --offline refuses; ChangedBecause is what it says.
	Changed        bool   `json:"changed,omitempty"`
	ChangedBecause string `json:"changedBecause,omitempty"`
}

// Form is the questions of the recipe form and the answers they start from.
type Form struct {
	// Fields are every family's and every target's questions, in the order
	// they are asked; each says which family and target asks it.
	Fields []form.Field
	// Values are the answers, by field key.
	Values form.Values
}

// Check is what CheckAnswers says of answers.
type Check struct {
	// Problems are what keeps the answers from being written, one each.
	Problems []string `json:"problems"`
	// Heading, Text and Warning are the form's last page: what the recipe
	// will say, or how it changes, and the names no index has.
	Heading   string `json:"heading"`
	Text      string `json:"text"`
	Warning   string `json:"warning,omitempty"`
	Unchanged bool   `json:"unchanged"`
}

// Written is what WriteAnswers did.
type Written struct {
	// Wrote is true once the recipe was written, which it can be with
	// problems: a signing key that could not be fetched.
	Wrote bool   `json:"wrote"`
	Image *Image `json:"image,omitempty"`
	// Problems are why nothing was written, or what is missing although it
	// was.
	Problems []string `json:"problems,omitempty"`
	// Lines are what init or edit would have said, in their words.
	Lines []string `json:"lines,omitempty"`
}

// SearchRequest asks a search field's index for names.
type SearchRequest struct {
	// Dir is the image whose answers these are, or "" for a new one.
	Dir string
	// Answers are the answers so far, which choose the index: the release,
	// and the sources whose packages it covers.
	Answers form.Values
	// Field is the key of the search field: form.KeyOtherPackages or
	// form.KeyPythonPackages.
	Field   string
	Query   string
	Section string
	Limit   int
}

// SearchResult is what an index found.
type SearchResult struct {
	Matches  []Match   `json:"matches"`
	Total    int       `json:"total"`
	Sections []Section `json:"sections,omitempty"`
	// Index says what was searched, in a few words, and Unread the
	// repositories that could not be read and are left out.
	Index  string   `json:"index"`
	Unread []string `json:"unread,omitempty"`
}

// Match is one package an index offers.
type Match struct {
	Name        string `json:"name"`
	Version     string `json:"version,omitempty"`
	Component   string `json:"component,omitempty"`
	Section     string `json:"section,omitempty"`
	Description string `json:"description,omitempty"`
	Origin      string `json:"origin,omitempty"`
}

// Section is an archive section and how many matches it holds.
type Section struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// BuildRequest asks for a build of the image in Dir.
type BuildRequest struct {
	Dir string `json:"dir"`
	// Offline rebuilds from frostroot.lock and vendor/: build --offline.
	Offline bool `json:"offline"`
	// CABundle is a file of certificate authorities to trust while
	// fetching: --ca-bundle.
	CABundle string `json:"caBundle,omitempty"`
}

// VendorRequest asks vendor to fetch what the lock in Dir names.
type VendorRequest struct {
	Dir      string `json:"dir"`
	Prune    bool   `json:"prune"`
	CABundle string `json:"caBundle,omitempty"`
}

// GuestFetchRequest asks for the guest image.
type GuestFetchRequest struct {
	// From is the compressed image as a file, guest fetch --from, or "" to
	// download it.
	From     string `json:"from,omitempty"`
	CABundle string `json:"caBundle,omitempty"`
	// Insecure skips certificate verification of the download: guest
	// fetch --insecure. The image is checked against its pin either way.
	Insecure bool `json:"insecure,omitempty"`
}

// ImportRequest asks for the tarball the image in Dir built to be
// registered as the WSL distribution Name.
type ImportRequest struct {
	Dir  string `json:"dir"`
	Name string `json:"name"`
	// InstallDir is where the distribution's files go, import's
	// INSTALL-DIR, or "" for a folder of its own under the data directory.
	InstallDir string `json:"installDir,omitempty"`
}

// Outcome is how a job ended: with a result, or with a failure.
type Outcome struct {
	Result  *Result  `json:"result,omitempty"`
	Failure *Failure `json:"failure,omitempty"`
}

// Result is what a job made.
type Result struct {
	// Output is what it made: the tarball, the disk image, the guest image.
	Output string `json:"output,omitempty"`
	// Noun names it: "tarball", "image" or "guest image".
	Noun     string `json:"noun,omitempty"`
	LockPath string `json:"lockPath,omitempty"`
	// Packages and PythonPackages are how many the image holds, or vendor
	// put in place.
	Packages       int  `json:"packages,omitempty"`
	PythonPackages int  `json:"pythonPackages,omitempty"`
	Offline        bool `json:"offline,omitempty"`
	// Reproducible is an offline build of a lock with an instant: every
	// offline build of it makes this, byte for byte.
	Reproducible bool `json:"reproducible,omitempty"`
	// FrozenAt is the instant the image is frozen at, in UTC.
	FrozenAt string `json:"frozenAt,omitempty"`
	// Downloaded and Present are vendor's: files fetched, and files that
	// were there already. Pruned are the files it removed.
	Downloaded int      `json:"downloaded,omitempty"`
	Present    int      `json:"present,omitempty"`
	Pruned     []string `json:"pruned,omitempty"`
	// AlreadyThere is a guest image that was in place with its pin.
	AlreadyThere bool `json:"alreadyThere,omitempty"`
	// Name is the distribution an import registered.
	Name string `json:"name,omitempty"`
	// KeptWorkDir and KeptOverlay are kept for the person to look at.
	KeptWorkDir string `json:"keptWorkDir,omitempty"`
	KeptOverlay string `json:"keptOverlay,omitempty"`
	// Warnings are what the command line says on standard error of a job
	// that succeeded.
	Warnings []string `json:"warnings,omitempty"`
}

// Failure is why something did not happen, with its kind.
type Failure struct {
	Kind FailureKind `json:"kind"`
	// ExitCode is what the command line exits with for it: 1 for what the
	// person can fix, 2 for work that failed, 130 for an interrupt.
	ExitCode int `json:"exitCode"`
	// Message is frostroot's own words.
	Message string `json:"message"`
	// Explanation is what the command line says after apt's words: which
	// repositories lack the packages, or which archive was not reached.
	Explanation string `json:"explanation,omitempty"`
	// Missing are the packages no repository has.
	Missing []string `json:"missing,omitempty"`
	// KeptWorkDir is the work directory a failed build kept, with its log,
	// and LogsDir where a build in the guest brought its logs back.
	KeptWorkDir string `json:"keptWorkDir,omitempty"`
	LogsDir     string `json:"logsDir,omitempty"`
	// Host is the host and port whose certificate was not trusted, when
	// the failure names one.
	Host string `json:"host,omitempty"`
}

// FailureKind is what a failure is, which decides the screen that explains
// it: the kinds of internal/cli's classifier, and the job's own.
type FailureKind string

// The kinds of failure. Every one but FailureFailed and FailureInterrupted
// is the person's to fix.
const (
	// FailureFailed is work that failed: a build, a download.
	FailureFailed      FailureKind = "failed"
	FailureInterrupted FailureKind = "interrupted"
	// FailurePackageMissing is a package no repository has, in apt's words,
	// and FailureArchiveUnreachable an archive apt could not reach.
	FailurePackageMissing     FailureKind = "package-missing"
	FailureArchiveUnreachable FailureKind = "archive-unreachable"
	// FailureMirrorUnreachable is the mirror the recipe names, which did not
	// answer or lacks the release.
	FailureMirrorUnreachable FailureKind = "mirror-unreachable"
	// FailureRecipe is a recipe that is missing, does not load, or has
	// problems.
	FailureRecipe FailureKind = "recipe"
	// FailureFixable is something else the person can fix, said as it is.
	FailureFixable              FailureKind = "fixable"
	FailureCertificate          FailureKind = "certificate"
	FailureCannotMount          FailureKind = "cannot-mount"
	FailureDiskTooSmall         FailureKind = "disk-too-small"
	FailurePackageCacheConflict FailureKind = "package-cache-conflict"
	FailureNotLinux             FailureKind = "not-linux"
	FailureNoMmdebstrap         FailureKind = "no-mmdebstrap"
	FailureNoMount              FailureKind = "no-mount"
	FailureNoFedoraTool         FailureKind = "no-fedora-tool"
	FailureMkosiVersion         FailureKind = "mkosi-version"
	FailureFedoraOption         FailureKind = "fedora-option"
	FailureUserNamespacesOff    FailureKind = "user-namespaces-restricted"
	FailureNoUserNamespaces     FailureKind = "no-user-namespaces"
	FailureWSL1                 FailureKind = "wsl1"
	FailureNoDiskTool           FailureKind = "no-disk-tool"
	FailureNoKeyring            FailureKind = "no-keyring"
	FailureBadWorkRoot          FailureKind = "bad-work-root"
	FailureUnwritableOutput     FailureKind = "unwritable-output"
	FailureNoLock               FailureKind = "no-lock"
	FailureRecipeDirBusy        FailureKind = "recipe-dir-busy"
	FailureLockMismatch         FailureKind = "lock-mismatch"
	FailurePoolIncomplete       FailureKind = "pool-incomplete"
	FailureSourceKey            FailureKind = "source-key"
	FailureBadSourceDateEpoch   FailureKind = "bad-source-date-epoch"
	FailureNoChecksums          FailureKind = "no-checksums"
	FailureBadLock              FailureKind = "bad-lock"
	FailurePoolRead             FailureKind = "pool-read"
	FailureNoQEMU               FailureKind = "no-qemu"
	FailureQEMUVersion          FailureKind = "qemu-version"
	FailureNoGuest              FailureKind = "no-guest"
	FailureNoLinuxBinary        FailureKind = "no-linux-binary"
	FailureNoRoom               FailureKind = "no-room"
	FailureVMSetting            FailureKind = "vm-setting"
	FailureProxyValue           FailureKind = "proxy-value"
	FailureOutputInTheWay       FailureKind = "output-in-the-way"
	FailureMissingInput         FailureKind = "missing-input"
	// FailureInGuest is a build in the guest whose frostroot exited 1
	// without telling a kind the launcher could take: the person can fix
	// it, and the guest's lines, relayed as notes, say what it is. When the
	// guest tells its kind, the failure is of that kind instead.
	FailureInGuest FailureKind = "in-guest"
)

// Event is one thing a job tells as it goes, or a change of the job itself.
// Kind says which of the other fields it fills.
type Event struct {
	// ID orders the events: each is greater than the one before, across
	// jobs. The server sets it.
	ID   uint64    `json:"id"`
	Kind EventKind `json:"kind"`
	// Title and Phases are EventStarted's: what the work is, and the phases
	// it goes through, in order, by their titles.
	Title  string   `json:"title,omitempty"`
	Phases []string `json:"phases,omitempty"`
	// Phase is the title of the phase a phase, progress or log event is of.
	Phase string `json:"phase,omitempty"`
	// Done and Total are EventProgress's, in Unit: "bytes", "files",
	// "steps" or "". Total is 0 while unknown. Summary says it in words.
	Done    int64  `json:"done,omitempty"`
	Total   int64  `json:"total,omitempty"`
	Unit    string `json:"unit,omitempty"`
	Summary string `json:"summary,omitempty"`
	// Step is EventStep's: a step of a build in the guest, such as
	// "start-guest".
	Step string `json:"step,omitempty"`
	// Text is the line itself, in the command line's words and with its
	// line break: a note, a result, a log line, a step's line.
	Text string `json:"text,omitempty"`
	// Job is EventJob's: the job as it now stands.
	Job *Job `json:"job,omitempty"`
}

// EventKind is what an Event tells.
type EventKind string

// The kinds of event.
const (
	// EventStarted says that the work the phases describe begins.
	EventStarted       EventKind = "started"
	EventPhaseStarted  EventKind = "phase-started"
	EventProgress      EventKind = "progress"
	EventLog           EventKind = "log"
	EventPhaseFinished EventKind = "phase-finished"
	// EventLogFile names, in Text, the file the build's whole output goes
	// to.
	EventLogFile EventKind = "log-file"
	// EventStep says that a step of a build in the guest begins.
	EventStep EventKind = "step"
	// EventNote is information or a warning, which the command line prints
	// on standard error; EventResult part of what the job made, which it
	// prints on standard output.
	EventNote   EventKind = "note"
	EventResult EventKind = "result"
	// EventCannotCancel says that from here on cancel cannot stop the job,
	// and Text says why: import's second stage, once Windows registers.
	EventCannotCancel EventKind = "cannot-cancel"
	// EventJob is the server's: the job began, is stopping, or ended.
	EventJob EventKind = "job"
)

// JobName names a job.
type JobName string

// The jobs.
const (
	JobBuild        JobName = "build"
	JobOfflineBuild JobName = "offline-build"
	JobVendor       JobName = "vendor"
	JobGuestFetch   JobName = "guest-fetch"
	JobImport       JobName = "import"
)

// JobState is where a job is.
type JobState string

// The states of a job.
const (
	JobRunning JobState = "running"
	// JobStopping is a job cancel ended the context of, which is cleaning
	// up: mmdebstrap's cleanup, the guest's.
	JobStopping  JobState = "stopping"
	JobSucceeded JobState = "succeeded"
	JobFailed    JobState = "failed"
)

// Job is the job the server runs, or the last one it ran.
type Job struct {
	Name  JobName  `json:"name"`
	State JobState `json:"state"`
	// Dir is the image folder the job works in, "" for guest fetch.
	Dir string `json:"dir,omitempty"`
	// Started and Ended are in RFC 3339.
	Started string `json:"started"`
	Ended   string `json:"ended,omitempty"`
	// Cancellable says whether cancel can still stop it, and CannotCancel
	// why not, once it cannot.
	Cancellable  bool   `json:"cancellable"`
	CannotCancel string `json:"cannotCancel,omitempty"`
	// Outcome is how it ended, once it has.
	Outcome *Outcome `json:"outcome,omitempty"`
}
