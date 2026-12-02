package vm

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// creatableDirectory is hostileDirectory without the double quotes, which
// Windows does not allow in a file name.
const creatableDirectory = `Şükrü's work, ğüş 日本`

// countingReader is a Preparer.Random that yields 0, 1, 2, … so that the
// keys it makes are known: the client's from the seed 0…31, the host's
// from 32…63, and the host key file's check number from 64…67. It fails
// once failAt bytes are read, when failAt is positive, and calls
// afterRead, when set, with the count read so far.
type countingReader struct {
	read      int
	failAt    int
	afterRead func(read int)
}

func (c *countingReader) Read(buffer []byte) (int, error) {
	for i := range buffer {
		if c.failAt > 0 && c.read == c.failAt {
			return i, errors.New("no more randomness")
		}
		buffer[i] = byte(c.read)
		c.read++
	}
	if c.afterRead != nil {
		c.afterRead(c.read)
	}
	return len(buffer), nil
}

// knownKey returns the ed25519 key made from the seed first, first+1, …,
// first+31.
func knownKey(first byte) ed25519.PrivateKey {
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = first + byte(i)
	}
	return ed25519.NewKeyFromSeed(seed)
}

// readTestdata returns the content of a file under testdata.
func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return content
}

// The files under testdata were written by privateKeyFile and
// authorizedKeyLine for the key of the seed 32…63 and the check number
// 0x40414243, and then read by OpenSSH 9.6p1 in Ubuntu 24.04 on
// 2026-12-02: `ssh-keygen -y -f host_ed25519_key` printed exactly
// host_ed25519_key.pub, `ssh-keygen -l` gave both files the fingerprint
// SHA256:ICWTIMFqIa1seHwfScxOpzmnnS/35sGRnuqEN5d9eOM, and `sshd -t -h
// host_ed25519_key` loaded it and exited 0. The key is a test vector, made
// from a seed anyone can read here, and guards nothing.
func TestOpenSSHKeyFilesMatchWhatSSHKeygenRead(t *testing.T) {
	key := knownKey(32)
	public, _ := key.Public().(ed25519.PublicKey)
	if got, want := privateKeyFile(key, "frostroot-guest", 0x40414243), readTestdata(t, "host_ed25519_key"); !bytes.Equal(got, want) {
		t.Errorf("privateKeyFile() =\n%s\nwant\n%s", got, want)
	}
	if got, want := authorizedKeyLine(public, "frostroot-guest"), readTestdata(t, "host_ed25519_key.pub"); !bytes.Equal(got, want) {
		t.Errorf("authorizedKeyLine() = %q, want %q", got, want)
	}
}

// installedQEMU returns a QEMU whose firmware variable store is a real
// file holding content, under a new temporary directory.
func installedQEMU(t *testing.T, content string) QEMU {
	t.Helper()
	directory := filepath.Join(t.TempDir(), "qemu")
	if err := os.MkdirAll(filepath.Join(directory, "share"), 0o755); err != nil {
		t.Fatal(err)
	}
	qemu := QEMU{
		System:            filepath.Join(directory, "qemu-system-x86_64.exe"),
		Image:             filepath.Join(directory, "qemu-img.exe"),
		FirmwareCode:      filepath.Join(directory, "share", "edk2-x86_64-code.fd"),
		FirmwareVariables: filepath.Join(directory, "share", "edk2-i386-vars.fd"),
	}
	if err := os.WriteFile(qemu.FirmwareVariables, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return qemu
}

// commandRecorder is a Preparer.RunCommand that records each command line
// and returns err.
type commandRecorder struct {
	ran [][]string
	err error
}

func (c *commandRecorder) run(_ context.Context, program string, args ...string) error {
	c.ran = append(c.ran, append([]string{program}, args...))
	return c.err
}

// decodeCredentialFile returns the name and the value of the credential in
// a file Prepare wrote.
func decodeCredentialFile(t *testing.T, path string) (string, []byte) {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	rest, found := strings.CutPrefix(string(content), "io.systemd.credential.binary:")
	if !found {
		t.Fatalf("%s = %q, which does not begin with io.systemd.credential.binary:", path, content)
	}
	name, encoded, found := strings.Cut(rest, "=")
	if !found {
		t.Fatalf("%s = %q, which has no NAME=", path, content)
	}
	value, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("%s: the value of %s is not base64: %v", path, name, err)
	}
	return name, value
}

func TestPrepareWritesTheCredentials(t *testing.T) {
	parent := filepath.Join(t.TempDir(), creatableDirectory)
	if err := os.Mkdir(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	qemu := installedQEMU(t, "the firmware's variables")
	image := filepath.Join(t.TempDir(), "guest, 24.04.img")
	recorder := &commandRecorder{}
	workspace, err := Preparer{Random: &countingReader{}, RunCommand: recorder.run}.Prepare(context.Background(), qemu, image, parent)
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if filepath.Dir(workspace.Directory) != parent {
		t.Errorf("Prepare() made %s, want a directory in %s", workspace.Directory, parent)
	}

	clientKey, hostKey := knownKey(0), knownKey(32)
	clientPublic, _ := clientKey.Public().(ed25519.PublicKey)
	if !workspace.ClientKey.Equal(clientKey) {
		t.Error("Prepare().ClientKey is not the key of the seed 0…31")
	}
	if !workspace.HostKey.Equal(hostKey.Public()) {
		t.Error("Prepare().HostKey is not the public half of the key of the seed 32…63")
	}

	if len(workspace.Credentials) != 2 {
		t.Fatalf("Prepare().Credentials = %q, want two files", workspace.Credentials)
	}
	values := map[string][]byte{}
	for _, path := range workspace.Credentials {
		if filepath.Dir(path) != workspace.Directory {
			t.Errorf("credential file %s is outside %s", path, workspace.Directory)
		}
		name, value := decodeCredentialFile(t, path)
		if filepath.Base(path) != name+".credential" {
			t.Errorf("credential %s is in %s, want a file named after it", name, path)
		}
		values[name] = value
	}
	if got, want := string(values["ssh.authorized_keys.root"]), "ssh-ed25519 "+base64.StdEncoding.EncodeToString(publicKeyBlob(clientPublic))+" frostroot-client\n"; got != want {
		t.Errorf("ssh.authorized_keys.root = %q, want %q", got, want)
	}

	// tmpfiles.extra: two f~ lines, whose last field decodes to the host
	// key's files that OpenSSH read back to the same key.
	lines := strings.SplitAfter(string(values["tmpfiles.extra"]), "\n")
	if len(lines) != 3 || lines[2] != "" {
		t.Fatalf("tmpfiles.extra = %q, want two lines, each ending in a newline", values["tmpfiles.extra"])
	}
	wantLines := []struct {
		prefix  string
		content []byte
	}{
		{"f~ /etc/ssh/ssh_host_ed25519_key 0600 root root - ", readTestdata(t, "host_ed25519_key")},
		{"f~ /etc/ssh/ssh_host_ed25519_key.pub 0644 root root - ", readTestdata(t, "host_ed25519_key.pub")},
	}
	for i, want := range wantLines {
		encoded, found := strings.CutPrefix(strings.TrimSuffix(lines[i], "\n"), want.prefix)
		if !found {
			t.Errorf("tmpfiles.extra line %d = %q, want it to begin %q", i+1, lines[i], want.prefix)
			continue
		}
		content, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			t.Errorf("tmpfiles.extra line %d: the content is not base64: %v", i+1, err)
			continue
		}
		if !bytes.Equal(content, want.content) {
			t.Errorf("tmpfiles.extra line %d writes\n%s\nwant\n%s", i+1, content, want.content)
		}
	}

	variables, err := os.ReadFile(workspace.FirmwareVariables)
	if err != nil || string(variables) != "the firmware's variables" {
		t.Errorf("the firmware variables copy holds %q (%v), want a copy of QEMU's", variables, err)
	}
	wantRan := [][]string{{qemu.Image, "create", "-q", "-f", "qcow2", "-F", "raw", "-b", image, filepath.Join(workspace.Directory, "overlay.qcow2"), "40G"}}
	if !slices.EqualFunc(recorder.ran, wantRan, slices.Equal) {
		t.Errorf("Prepare() ran %q, want %q", recorder.ran, wantRan)
	}

	if err := workspace.Remove(); err != nil {
		t.Fatalf("Remove() error = %v", err)
	}
	if _, err := os.Stat(workspace.Directory); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("after Remove(), stat %s: %v, want it gone", workspace.Directory, err)
	}
}

func TestPrepareRemovesItsDirectoryOnFailure(t *testing.T) {
	tests := []struct {
		name string
		// arrange returns the reader and the recorder for a workspace
		// made in parent, and may change qemu.
		arrange func(t *testing.T, parent string, qemu *QEMU) (io.Reader, *commandRecorder)
		wantIn  string
	}{
		{
			name: "the client's key",
			arrange: func(*testing.T, string, *QEMU) (io.Reader, *commandRecorder) {
				return &countingReader{failAt: 7}, &commandRecorder{}
			},
			wantIn: "client's key",
		},
		{
			name: "the host key",
			arrange: func(*testing.T, string, *QEMU) (io.Reader, *commandRecorder) {
				return &countingReader{failAt: 40}, &commandRecorder{}
			},
			wantIn: "host key",
		},
		{
			name: "the host key file's check number",
			arrange: func(*testing.T, string, *QEMU) (io.Reader, *commandRecorder) {
				return &countingReader{failAt: 66}, &commandRecorder{}
			},
			wantIn: "host key",
		},
		{
			name: "a credential file",
			arrange: func(t *testing.T, parent string, _ *QEMU) (io.Reader, *commandRecorder) {
				t.Helper()
				// Once the keys are made, a directory takes the first
				// credential file's name.
				return &countingReader{afterRead: func(read int) {
					if read < 68 {
						return
					}
					entries, err := os.ReadDir(parent)
					if err != nil || len(entries) != 1 {
						t.Fatalf("reading %s: %v, %d entries, want the workspace alone", parent, err, len(entries))
					}
					if err := os.Mkdir(filepath.Join(parent, entries[0].Name(), "ssh.authorized_keys.root.credential"), 0o755); err != nil {
						t.Fatal(err)
					}
				}}, &commandRecorder{}
			},
			wantIn: "ssh.authorized_keys.root",
		},
		{
			name: "the firmware variables",
			arrange: func(_ *testing.T, _ string, qemu *QEMU) (io.Reader, *commandRecorder) {
				qemu.FirmwareVariables += ".missing"
				return &countingReader{}, &commandRecorder{}
			},
			wantIn: "variable store",
		},
		{
			name: "qemu-img",
			arrange: func(*testing.T, string, *QEMU) (io.Reader, *commandRecorder) {
				return &countingReader{}, &commandRecorder{err: errors.New("exit status 1: Could not open backing file")}
			},
			wantIn: "Could not open backing file",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			parent := t.TempDir()
			qemu := installedQEMU(t, "variables")
			random, recorder := test.arrange(t, parent, &qemu)
			workspace, err := Preparer{Random: random, RunCommand: recorder.run}.Prepare(context.Background(), qemu, filepath.Join(parent, "..", "guest.img"), parent)
			if err == nil || !strings.Contains(err.Error(), test.wantIn) {
				t.Errorf("Prepare() error = %v, want one about %q", err, test.wantIn)
			}
			if workspace != nil {
				t.Errorf("Prepare() = %+v, want no workspace with its error", workspace)
			}
			if entries, err := os.ReadDir(parent); err != nil || len(entries) != 0 {
				t.Errorf("after the failure %s holds %d entries (%v), want none", parent, len(entries), err)
			}
		})
	}
}

func TestPrepareRefusesARelativeImage(t *testing.T) {
	parent := t.TempDir()
	recorder := &commandRecorder{}
	_, err := Preparer{Random: &countingReader{}, RunCommand: recorder.run}.Prepare(context.Background(), installedQEMU(t, "variables"), "guest.img", parent)
	if err == nil || !strings.Contains(err.Error(), "not an absolute path") {
		t.Errorf("Prepare() error = %v, want one saying the image is not an absolute path", err)
	}
	if entries, _ := os.ReadDir(parent); len(entries) != 0 || len(recorder.ran) != 0 {
		t.Errorf("Prepare() made %d entries and ran %q, want nothing", len(entries), recorder.ran)
	}
}

func TestArgumentsOfAWorkspaceCarryNoCredential(t *testing.T) {
	qemu := installedQEMU(t, "variables")
	workspace, err := Preparer{Random: &countingReader{}, RunCommand: (&commandRecorder{}).run}.Prepare(context.Background(), qemu, filepath.Join(t.TempDir(), "guest.img"), t.TempDir())
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	spec := workspace.Spec(qemu, 2048, 4)
	spec.Port = 2223
	arguments, err := Arguments(spec)
	if err != nil {
		t.Fatalf("Arguments() error = %v", err)
	}
	clientPublic, _ := workspace.ClientKey.Public().(ed25519.PublicKey)
	secrets := []string{
		base64.StdEncoding.EncodeToString(publicKeyBlob(clientPublic)),
		base64.StdEncoding.EncodeToString(publicKeyBlob(workspace.HostKey)),
		base64.StdEncoding.EncodeToString(workspace.ClientKey.Seed())[:16],
		"io.systemd.credential",
	}
	for _, path := range workspace.Credentials {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		_, encoded, _ := strings.Cut(string(content), "=")
		secrets = append(secrets, encoded[:32])
	}
	for _, argument := range arguments {
		for _, secret := range secrets {
			if strings.Contains(argument, secret) {
				t.Errorf("argument %q holds %q, part of a credential", argument, secret)
			}
		}
	}
	if !slices.Contains(arguments, "type=11,path="+strings.ReplaceAll(workspace.Credentials[0], ",", ",,")) {
		t.Errorf("Arguments() = %q, which does not name the credential file %s", arguments, workspace.Credentials[0])
	}
}
