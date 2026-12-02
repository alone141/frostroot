package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"frostroot/internal/transfer"
)

// newGuestApp returns an App that runs guest commands as the Linux guest
// would, reading stdin, with its work root under cacheDir.
func newGuestApp(stdin io.Reader, stdout, stderr *bytes.Buffer, cacheDir string) *App {
	return &App{
		Stdin:  stdin,
		Stdout: stdout,
		Stderr: stderr,
		GOOS:   "linux",
		Getenv: func(name string) string {
			if name == "XDG_CACHE_HOME" {
				return cacheDir
			}
			return ""
		},
	}
}

// guestReceiveInput is what the launcher writes to guest receive: the names
// to accept, an empty line, then a stream of the files sent, read from
// sourceDir.
func guestReceiveInput(t *testing.T, accepted []string, sourceDir string, sent []string) *bytes.Buffer {
	t.Helper()
	var input bytes.Buffer
	for _, name := range accepted {
		input.WriteString(name + "\n")
	}
	input.WriteString("\n")
	if _, err := transfer.Send(context.Background(), &input, sourceDir, sent); err != nil {
		t.Fatalf("Send: %v", err)
	}
	return &input
}

// writeGuestFiles writes each file, named slash-separated, under directory.
func writeGuestFiles(t *testing.T, directory string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(directory, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// receivedNames decodes a stream guest send wrote, accepting every name in
// accepted, into a new directory, and returns the names that landed and
// that directory.
func receivedNames(t *testing.T, stream []byte, accepted []string) ([]string, string) {
	t.Helper()
	directory := t.TempDir()
	landed, err := transfer.Receive(context.Background(), bytes.NewReader(stream), transfer.ReceiveOptions{
		Directory: directory, Names: accepted, MaxFileSize: 1 << 30, MaxTotalSize: 1 << 30,
	})
	if err != nil {
		t.Fatalf("Receive of what guest send wrote: %v", err)
	}
	names := make([]string, 0, len(landed))
	for _, file := range landed {
		names = append(names, file.Name)
	}
	return names, directory
}

// TestGuestSendThenReceiveCarriesAFinishedBuild: what a finished build left
// in one recipe directory, sent by guest send, lands byte for byte in
// another through guest receive, which makes the directory.
func TestGuestSendThenReceiveCarriesAFinishedBuild(t *testing.T) {
	var buildStdout, buildStderr bytes.Buffer
	recipeDir := newRecipeDir(t, "valid.toml")
	if exitCode := newBuildApp(t, recipeDir, &fakeBootstrapper{}, &buildStdout, &buildStderr).Run([]string{"build", "--plain"}); exitCode != exitSuccess {
		t.Fatalf("build exit code = %d; stderr:\n%s", exitCode, buildStderr.String())
	}
	outputs := []string{"frostroot.lock", "dist/cpp-lab-ubuntu-22.04-amd64.tar.gz"}

	var stream, sendStderr bytes.Buffer
	if exitCode := newGuestApp(nil, &stream, &sendStderr, t.TempDir()).Run([]string{"guest", "send", recipeDir}); exitCode != exitSuccess {
		t.Fatalf("guest send exit code = %d; stderr:\n%s", exitCode, sendStderr.String())
	}
	input := bytes.NewBufferString(strings.Join(outputs, "\n") + "\n\n")
	input.Write(stream.Bytes())
	destination := filepath.Join(t.TempDir(), "received")
	var receiveStdout, receiveStderr bytes.Buffer
	if exitCode := newGuestApp(input, &receiveStdout, &receiveStderr, t.TempDir()).Run([]string{"guest", "receive", destination}); exitCode != exitSuccess {
		t.Fatalf("guest receive exit code = %d; stderr:\n%s", exitCode, receiveStderr.String())
	}
	for _, name := range outputs {
		sent, err := os.ReadFile(filepath.Join(recipeDir, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		received, err := os.ReadFile(filepath.Join(destination, filepath.FromSlash(name)))
		if err != nil {
			t.Errorf("%s did not land: %v", name, err)
			continue
		}
		if !bytes.Equal(received, sent) {
			t.Errorf("%s landed as %q, want %q", name, received, sent)
		}
	}
	if receiveStdout.Len() != 0 {
		t.Errorf("guest receive wrote to stdout: %q", receiveStdout.String())
	}
}

// TestGuestSendNamesTheOutputOfEachTarget: a disk recipe's output is its
// .img, a Fedora recipe's tarball is named for Fedora, and the lock comes
// first.
func TestGuestSendNamesTheOutputOfEachTarget(t *testing.T) {
	for _, test := range []struct {
		fixture string
		output  string
	}{
		{"valid.toml", "dist/cpp-lab-ubuntu-22.04-amd64.tar.gz"},
		{"fedora.toml", "dist/fedora-lab-fedora-44-amd64.tar.gz"},
		{"disk.toml", "dist/pc-lab-ubuntu-26.04-amd64.img"},
	} {
		t.Run(test.fixture, func(t *testing.T) {
			recipeDir := newRecipeDir(t, test.fixture)
			// The other target's output too, so that a send of the wrong one
			// would pass the check that it is there.
			writeGuestFiles(t, recipeDir, map[string]string{
				"dist/cpp-lab-ubuntu-22.04-amd64.img":   "not this",
				"dist/pc-lab-ubuntu-26.04-amd64.tar.gz": "not this",
				"dist/fedora-lab-fedora-44-amd64.img":   "not this",
			})
			writeGuestFiles(t, recipeDir, map[string]string{"frostroot.lock": "lock", test.output: "image"})
			var stream, stderr bytes.Buffer
			if exitCode := newGuestApp(nil, &stream, &stderr, t.TempDir()).Run([]string{"guest", "send", recipeDir}); exitCode != exitSuccess {
				t.Fatalf("exit code = %d; stderr:\n%s", exitCode, stderr.String())
			}
			names, _ := receivedNames(t, stream.Bytes(), []string{"frostroot.lock", test.output})
			if want := []string{"frostroot.lock", test.output}; strings.Join(names, " ") != strings.Join(want, " ") {
				t.Errorf("sent %q, want %q", names, want)
			}
		})
	}
}

// TestGuestSendRefusesAnUnfinishedBuild: without the output, or the
// recipe, send exits 1 and writes nothing to stdout, which the launcher
// would read as a stream.
func TestGuestSendRefusesAnUnfinishedBuild(t *testing.T) {
	for _, test := range []struct {
		name  string
		files map[string]string
	}{
		{"no output", map[string]string{"frostroot.lock": "lock"}},
		{"no lock", map[string]string{"dist/cpp-lab-ubuntu-22.04-amd64.tar.gz": "image"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			recipeDir := newRecipeDir(t, "valid.toml")
			writeGuestFiles(t, recipeDir, test.files)
			var stdout, stderr bytes.Buffer
			if exitCode := newGuestApp(nil, &stdout, &stderr, t.TempDir()).Run([]string{"guest", "send", recipeDir}); exitCode != exitUserError {
				t.Errorf("exit code = %d, want %d; stderr:\n%s", exitCode, exitUserError, stderr.String())
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout = %q, want nothing", stdout.String())
			}
			if !strings.Contains(stderr.String(), "no finished build") {
				t.Errorf("stderr does not say the build did not finish:\n%s", stderr.String())
			}
		})
	}
	t.Run("no recipe", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if exitCode := newGuestApp(nil, &stdout, &stderr, t.TempDir()).Run([]string{"guest", "send", t.TempDir()}); exitCode != exitUserError {
			t.Errorf("exit code = %d, want %d; stderr:\n%s", exitCode, exitUserError, stderr.String())
		}
		if stdout.Len() != 0 {
			t.Errorf("stdout = %q, want nothing", stdout.String())
		}
	})
}

// TestGuestSendLogsSendsTheFailedBuildsLogs: --logs sends the logs the one
// work directory holds, named relative to it, and nothing else in it.
func TestGuestSendLogsSendsTheFailedBuildsLogs(t *testing.T) {
	cacheDir := t.TempDir()
	buildDir := filepath.Join(cacheDir, "frostroot", "build-1234")
	writeGuestFiles(t, buildDir, map[string]string{
		"mmdebstrap.log":            "E: Unable to locate package nonexistent\n",
		"disk-tools/mmdebstrap.log": "I: disk tools\n",
		"disk-tools/stage/lists/x":  "not a log",
		"image.tar":                 "not a log",
	})
	var stream, stderr bytes.Buffer
	if exitCode := newGuestApp(nil, &stream, &stderr, cacheDir).Run([]string{"guest", "send", "--logs"}); exitCode != exitSuccess {
		t.Fatalf("exit code = %d; stderr:\n%s", exitCode, stderr.String())
	}
	names, received := receivedNames(t, stream.Bytes(), []string{"mmdebstrap.log", "mkosi.log", "disk-tools/mmdebstrap.log"})
	if want := []string{"mmdebstrap.log", "disk-tools/mmdebstrap.log"}; strings.Join(names, " ") != strings.Join(want, " ") {
		t.Errorf("sent %q, want %q", names, want)
	}
	if log, err := os.ReadFile(filepath.Join(received, "mmdebstrap.log")); err != nil || string(log) != "E: Unable to locate package nonexistent\n" {
		t.Errorf("mmdebstrap.log landed as %q, %v", log, err)
	}
}

// TestGuestSendLogsWithoutAWorkDirectorySendsNone: a build that failed
// before it made its work directory has no logs, and sending none is no
// failure.
func TestGuestSendLogsWithoutAWorkDirectorySendsNone(t *testing.T) {
	for _, test := range []struct {
		name  string
		setUp func(t *testing.T, cacheDir string)
	}{
		{"no work root", func(*testing.T, string) {}},
		{"empty work root", func(t *testing.T, cacheDir string) {
			t.Helper()
			if err := os.MkdirAll(filepath.Join(cacheDir, "frostroot"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		{"a work directory without logs", func(t *testing.T, cacheDir string) {
			t.Helper()
			if err := os.MkdirAll(filepath.Join(cacheDir, "frostroot", "build-1"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			cacheDir := t.TempDir()
			test.setUp(t, cacheDir)
			var stream, stderr bytes.Buffer
			if exitCode := newGuestApp(nil, &stream, &stderr, cacheDir).Run([]string{"guest", "send", "--logs"}); exitCode != exitSuccess {
				t.Fatalf("exit code = %d; stderr:\n%s", exitCode, stderr.String())
			}
			if names, _ := receivedNames(t, stream.Bytes(), []string{"mmdebstrap.log"}); len(names) != 0 {
				t.Errorf("sent %q, want nothing", names)
			}
		})
	}
}

// TestGuestSendLogsRefusesTwoWorkDirectories: the logs of which build
// would be a guess.
func TestGuestSendLogsRefusesTwoWorkDirectories(t *testing.T) {
	cacheDir := t.TempDir()
	for _, buildDir := range []string{"build-1", "build-2"} {
		writeGuestFiles(t, filepath.Join(cacheDir, "frostroot", buildDir), map[string]string{"mmdebstrap.log": buildDir})
	}
	var stdout, stderr bytes.Buffer
	if exitCode := newGuestApp(nil, &stdout, &stderr, cacheDir).Run([]string{"guest", "send", "--logs"}); exitCode != exitUserError {
		t.Errorf("exit code = %d, want %d; stderr:\n%s", exitCode, exitUserError, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want nothing", stdout.String())
	}
}

// TestGuestReceiveRefusesABadStream: every refusal of the stream exits 2,
// and leaves no file of the one refused.
func TestGuestReceiveRefusesABadStream(t *testing.T) {
	sourceDir := t.TempDir()
	writeGuestFiles(t, sourceDir, map[string]string{"frostroot.toml": "recipe", "keys/extra.gpg": "key"})
	for _, test := range []struct {
		name    string
		input   func(t *testing.T) io.Reader
		args    []string
		message string
	}{
		{"a name not listed", func(t *testing.T) io.Reader {
			t.Helper()
			return guestReceiveInput(t, []string{"frostroot.toml"}, sourceDir, []string{"keys/extra.gpg"})
		}, nil, "file not expected"},
		{"a file over the cap", func(t *testing.T) io.Reader {
			t.Helper()
			return guestReceiveInput(t, []string{"keys/extra.gpg"}, sourceDir, []string{"keys/extra.gpg"})
		}, []string{"--max-file-size", "2"}, "file too large"},
		{"a set over the cap", func(t *testing.T) io.Reader {
			t.Helper()
			return guestReceiveInput(t, []string{"frostroot.toml", "keys/extra.gpg"}, sourceDir, []string{"frostroot.toml", "keys/extra.gpg"})
		}, []string{"--max-total-size", "8"}, "file too large"},
		{"an unsafe name listed", func(t *testing.T) io.Reader {
			t.Helper()
			return guestReceiveInput(t, []string{"../keys/extra.gpg"}, sourceDir, nil)
		}, nil, "unsafe file name"},
		{"a stream cut short", func(t *testing.T) io.Reader {
			t.Helper()
			input := guestReceiveInput(t, []string{"keys/extra.gpg"}, sourceDir, []string{"keys/extra.gpg"})
			return bytes.NewReader(input.Bytes()[:input.Len()-10])
		}, nil, "malformed transfer stream"},
		{"no empty line after the names", func(*testing.T) io.Reader {
			return strings.NewReader("frostroot.toml\n")
		}, nil, "ends before the empty line"},
		{"a name longer than a name may be", func(*testing.T) io.Reader {
			return strings.NewReader(strings.Repeat("a", transfer.MaxNameLength+1) + "\n\n")
		}, nil, "malformed list of names"},
		{"a line longer than the buffer", func(*testing.T) io.Reader {
			return strings.NewReader(strings.Repeat("a", guestNamesBufferSize+1) + "\n\n")
		}, nil, "malformed list of names"},
	} {
		t.Run(test.name, func(t *testing.T) {
			destination := t.TempDir()
			var stdout, stderr bytes.Buffer
			args := append(append([]string{"guest", "receive"}, test.args...), destination)
			if exitCode := newGuestApp(test.input(t), &stdout, &stderr, t.TempDir()).Run(args); exitCode != exitBuildFailed {
				t.Errorf("exit code = %d, want %d; stderr:\n%s", exitCode, exitBuildFailed, stderr.String())
			}
			if !strings.Contains(stderr.String(), test.message) {
				t.Errorf("stderr does not say %q:\n%s", test.message, stderr.String())
			}
			if _, err := os.Stat(filepath.Join(destination, "keys", "extra.gpg")); err == nil {
				t.Error("the refused file landed")
			}
			if entries, err := os.ReadDir(filepath.Join(destination, "keys")); err == nil && len(entries) != 0 {
				t.Errorf("left in keys/: %v", entries)
			}
		})
	}
}

// TestGuestReceiveRefusesAFileForDir: DIR that is a file is the caller's
// to fix (exit 1), and nothing is read.
func TestGuestReceiveRefusesAFileForDir(t *testing.T) {
	notADirectory := filepath.Join(t.TempDir(), "file")
	writeGuestFiles(t, filepath.Dir(notADirectory), map[string]string{"file": "x"})
	var stdout, stderr bytes.Buffer
	if exitCode := newGuestApp(strings.NewReader(""), &stdout, &stderr, t.TempDir()).Run([]string{"guest", "receive", notADirectory}); exitCode != exitUserError {
		t.Errorf("exit code = %d, want %d; stderr:\n%s", exitCode, exitUserError, stderr.String())
	}
}

// TestGuestInterruptedExits130: an interrupt between files stops receive
// and send, as everywhere, with exit 130.
func TestGuestInterruptedExits130(t *testing.T) {
	interrupted, interrupt := context.WithCancel(context.Background())
	interrupt()
	notifyInterrupt := func() (context.Context, context.CancelFunc) { return interrupted, func() {} }

	sourceDir := t.TempDir()
	writeGuestFiles(t, sourceDir, map[string]string{"frostroot.toml": "recipe"})
	destination := t.TempDir()
	var stdout, stderr bytes.Buffer
	app := newGuestApp(guestReceiveInput(t, []string{"frostroot.toml"}, sourceDir, []string{"frostroot.toml"}), &stdout, &stderr, t.TempDir())
	app.interruptContext = notifyInterrupt
	if exitCode := app.Run([]string{"guest", "receive", destination}); exitCode != exitInterrupted {
		t.Errorf("receive exit code = %d, want %d; stderr:\n%s", exitCode, exitInterrupted, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(destination, "frostroot.toml")); err == nil {
		t.Error("a file landed after the interrupt")
	}

	recipeDir := newRecipeDir(t, "valid.toml")
	writeGuestFiles(t, recipeDir, map[string]string{"frostroot.lock": "lock", "dist/cpp-lab-ubuntu-22.04-amd64.tar.gz": "image"})
	stderr.Reset()
	app = newGuestApp(nil, &stdout, &stderr, t.TempDir())
	app.interruptContext = notifyInterrupt
	if exitCode := app.Run([]string{"guest", "send", recipeDir}); exitCode != exitInterrupted {
		t.Errorf("send exit code = %d, want %d; stderr:\n%s", exitCode, exitInterrupted, stderr.String())
	}
}

// TestGuestRefusesOffLinux: guest's commands run in the Linux guest only,
// and on Windows exit 1 before reading or writing anything.
func TestGuestRefusesOffLinux(t *testing.T) {
	recipeDir := newRecipeDir(t, "valid.toml")
	writeGuestFiles(t, recipeDir, map[string]string{"frostroot.lock": "lock", "dist/cpp-lab-ubuntu-22.04-amd64.tar.gz": "image"})
	destination := filepath.Join(t.TempDir(), "received")
	for _, args := range [][]string{
		{"guest", "receive", destination},
		{"guest", "send", recipeDir},
		{"guest", "send", "--logs"},
	} {
		var stdout, stderr bytes.Buffer
		app := newGuestApp(strings.NewReader("frostroot.toml\n\n"), &stdout, &stderr, t.TempDir())
		app.GOOS = "windows"
		if exitCode := app.Run(args); exitCode != exitUserError {
			t.Errorf("Run(%q) = %d, want %d", args, exitCode, exitUserError)
		}
		if !strings.Contains(stderr.String(), "Linux build guest") || stdout.Len() != 0 {
			t.Errorf("Run(%q): stdout %q, stderr %q", args, stdout.String(), stderr.String())
		}
	}
	if _, err := os.Stat(destination); err == nil {
		t.Error("receive made DIR on Windows")
	}
}

// TestGuestMisuseExits1: a missing or extra argument, an unknown command
// and a negative cap are the caller's to fix.
func TestGuestMisuseExits1(t *testing.T) {
	for _, args := range [][]string{
		{"guest"},
		{"guest", "frobnicate"},
		{"guest", "receive"},
		{"guest", "receive", "a", "b"},
		{"guest", "receive", "--max-file-size", "-1", "a"},
		{"guest", "send"},
		{"guest", "send", "--logs", "a"},
		{"guest", "send", "--bogus", "a"},
	} {
		var stdout, stderr bytes.Buffer
		if exitCode := newGuestApp(strings.NewReader(""), &stdout, &stderr, t.TempDir()).Run(args); exitCode != exitUserError {
			t.Errorf("Run(%q) = %d, want %d; stderr:\n%s", args, exitCode, exitUserError, stderr.String())
		}
		if stdout.Len() != 0 {
			t.Errorf("Run(%q) wrote to stdout: %q", args, stdout.String())
		}
	}
}

// TestUsageTextHidesGuestReceiveAndSend: receive and send are the
// launcher's, so neither the usage text, guest's own nor a misused
// command's, names them; guest fetch, which is a person's, is named.
func TestUsageTextHidesGuestReceiveAndSend(t *testing.T) {
	for _, args := range [][]string{{}, {"help"}, {"frobnicate"}, {"guest"}, {"guest", "help"}, {"guest", "frobnicate"}, {"guest", "fetch", "-h"}} {
		var stdout, stderr bytes.Buffer
		app := App{Stdout: &stdout, Stderr: &stderr, RecipeDir: t.TempDir()}
		app.Run(args)
		output := stdout.String() + stderr.String()
		if strings.Contains(output, "receive") || strings.Contains(output, "send") {
			t.Errorf("Run(%q) names receive or send:\n%s", args, output)
		}
		if !strings.Contains(output, "guest fetch") {
			t.Errorf("Run(%q) does not name guest fetch:\n%s", args, output)
		}
	}
}
