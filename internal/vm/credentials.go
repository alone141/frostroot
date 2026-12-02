package vm

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// overlaySize is the overlay's virtual size. It costs nothing until the
// guest writes; the disk image's first boot grows its root into it, and
// spike 5 built every target in a guest of this size.
const overlaySize = "40G"

// The names of the files in a workspace that are not credentials.
const (
	overlayFileName   = "overlay.qcow2"
	variablesFileName = "vars.fd"
	serialLogFileName = "serial.log"
)

// credentialSuffix ends the file name of each credential's file, which
// begins with the credential's name.
const credentialSuffix = ".credential"

// The comments of the two keys, which say whose they are to anyone
// reading the guest's files.
const (
	clientKeyComment = "frostroot-client"
	hostKeyComment   = "frostroot-guest"
)

// The guest's host key, where tmpfiles writes it before sshd starts.
const (
	hostKeyPath       = "/etc/ssh/ssh_host_ed25519_key"
	hostPublicKeyPath = "/etc/ssh/ssh_host_ed25519_key.pub"
)

// Workspace is one boot's files, all in one directory that Remove
// deletes: the overlay, the firmware's variable store, the serial log
// once QEMU writes it, and the credential files, which hold the
// guest's private host key. The keys themselves are kept for the
// session.
type Workspace struct {
	// Directory holds every file below, and nothing else.
	Directory string
	// Overlay is the qcow2 overlay whose backing file is the guest image.
	Overlay string
	// FirmwareVariables is this boot's copy of the firmware's variable
	// store.
	FirmwareVariables string
	// SerialLog is where QEMU writes the guest's serial console.
	SerialLog string
	// Credentials are the credential files, one credential each.
	Credentials []string
	// ClientKey is the key the session logs in to the guest with, as root.
	ClientKey ed25519.PrivateKey
	// HostKey is the guest's host key, the only one the session accepts.
	HostKey ed25519.PublicKey
}

// Spec returns the Spec of a boot from w with qemu's firmware: everything
// but the port, which Start chooses.
func (w *Workspace) Spec(qemu QEMU, memoryMiB, processors int) Spec {
	return Spec{
		FirmwareCode:      qemu.FirmwareCode,
		FirmwareVariables: w.FirmwareVariables,
		Overlay:           w.Overlay,
		Credentials:       w.Credentials,
		SerialLog:         w.SerialLog,
		MemoryMiB:         memoryMiB,
		Processors:        processors,
	}
}

// Remove deletes the workspace's directory and everything in it. QEMU must
// have ended first: Windows does not delete a file a running program has
// open.
func (w *Workspace) Remove() error {
	return os.RemoveAll(w.Directory)
}

// Preparer makes workspaces. Its zero value uses crypto/rand and runs
// qemu-img for real; tests set the fields.
type Preparer struct {
	// Random is where the keys come from; nil means crypto/rand.
	Random io.Reader
	// RunCommand runs a program to its end; nil means running it for
	// real. On failure the error carries the end of its output.
	RunCommand func(ctx context.Context, program string, args ...string) error
}

// Guest is the guest image a boot starts from.
type Guest struct {
	// Image is the raw disk image, an absolute path; the overlay names it
	// as its read-only backing file.
	Image string
	// UserName is the user the image's recipe makes, whose first-boot
	// password prompt a credential answers: "builder" in the spike's
	// guest recipe.
	UserName string
}

// userNamePattern is what a user name may be, as a recipe's is checked:
// it becomes part of a credential's name.
var userNamePattern = regexp.MustCompile(`^[a-z_][a-z0-9_-]*$`)

// maxUserNameLength is the longest user name a recipe allows.
const maxUserNameLength = 32

// Prepare makes a new directory in parent and in it everything one boot
// of guest needs: a key pair for the client and one for the guest's host
// key, made for this boot alone; the credential files that give the guest
// both and answer its first-boot password prompt; a copy of qemu's
// firmware variable store; and an overlay that qemu-img makes with the
// guest's image as its read-only backing file. When any step fails, the
// directory is removed before Prepare returns.
//
// The credentials are the spike's three. ssh.authorized_keys.root lets the
// client in as root, whose password stays locked; tmpfiles.extra holds two
// f~ lines that write the host key and its public half before sshd starts
// (spike 2); passwd.hashed-password.USER sets the user's password field,
// so that the disk image's first-boot prompt does not wait (spike 1; see
// unknownPasswordField for what it holds).
func (p Preparer) Prepare(ctx context.Context, qemu QEMU, guest Guest, parent string) (workspace *Workspace, err error) {
	image := guest.Image
	if !filepath.IsAbs(image) {
		return nil, fmt.Errorf("the guest image %q is not an absolute path, which a qcow2 overlay would read relative to itself", image)
	}
	if !userNamePattern.MatchString(guest.UserName) || len(guest.UserName) > maxUserNameLength {
		return nil, fmt.Errorf("the guest's user name %q is not a user name a recipe allows", guest.UserName)
	}
	directory, err := os.MkdirTemp(parent, "frostroot-vm-")
	if err != nil {
		return nil, fmt.Errorf("making the guest's work directory: %w", err)
	}
	defer func() {
		if err != nil {
			if removeErr := os.RemoveAll(directory); removeErr != nil {
				err = errors.Join(err, fmt.Errorf("removing %s: %w", directory, removeErr))
			}
			workspace = nil
		}
	}()
	workspace = &Workspace{
		Directory:         directory,
		Overlay:           filepath.Join(directory, overlayFileName),
		FirmwareVariables: filepath.Join(directory, variablesFileName),
		SerialLog:         filepath.Join(directory, serialLogFileName),
	}

	random := p.Random
	if random == nil {
		random = rand.Reader
	}
	clientKey, err := newKey(random)
	if err != nil {
		return nil, fmt.Errorf("making the client's key: %w", err)
	}
	hostKey, err := newKey(random)
	if err != nil {
		return nil, fmt.Errorf("making the guest's host key: %w", err)
	}
	var check [4]byte
	if _, err := io.ReadFull(random, check[:]); err != nil {
		return nil, fmt.Errorf("making the guest's host key: %w", err)
	}
	passwordField, err := unknownPasswordField(random)
	if err != nil {
		return nil, fmt.Errorf("making the guest user's password field: %w", err)
	}
	workspace.ClientKey = clientKey
	workspace.HostKey, _ = hostKey.Public().(ed25519.PublicKey) // always an ed25519.PublicKey

	credentials := bootCredentials(clientKey, hostKey, binary.BigEndian.Uint32(check[:]))
	credentials = append(credentials, credential{name: "passwd.hashed-password." + guest.UserName, value: passwordField})
	for _, credential := range credentials {
		path := filepath.Join(directory, credential.name+credentialSuffix)
		if err := writeNewFile(path, credentialFile(credential.name, credential.value)); err != nil {
			return nil, fmt.Errorf("writing the credential %s: %w", credential.name, err)
		}
		workspace.Credentials = append(workspace.Credentials, path)
	}
	if err := copyNewFile(workspace.FirmwareVariables, qemu.FirmwareVariables); err != nil {
		return nil, fmt.Errorf("copying the firmware's variable store: %w", err)
	}
	runCommand := p.RunCommand
	if runCommand == nil {
		runCommand = runToEnd
	}
	if err := runCommand(ctx, qemu.Image, "create", "-q", "-f", "qcow2", "-F", "raw", "-b", image, workspace.Overlay, overlaySize); err != nil {
		return nil, fmt.Errorf("making the overlay of %s: %w", image, err)
	}
	return workspace, nil
}

// newKey returns an ed25519 key made from 32 bytes of random. The seed is
// read here, not by ed25519.GenerateKey, which may ignore the reader it is
// given and use the system's: a test's reader decides the key.
func newKey(random io.Reader) (ed25519.PrivateKey, error) {
	seed := make([]byte, ed25519.SeedSize)
	if _, err := io.ReadFull(random, seed); err != nil {
		return nil, err
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// cryptAlphabet is the 64 characters crypt(3) writes a salt and a digest
// in, in the order of the values they stand for.
const cryptAlphabet = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// The lengths of a SHA-512 crypt field's salt and digest at most: 16
// salt characters, and 86 for the 64 bytes of the digest, of which the
// last character encodes only the 2 bits left over.
const (
	cryptSaltLength   = 16
	cryptDigestLength = 86
)

// unknownPasswordField returns a password field that no password opens:
// "$6$", 16 salt characters, "$" and 86 digest characters, each drawn from
// random, the shape of SHA-512 crypt's field.
//
// It is not a hash of anything. The spike passed `openssl passwd -6` of
// random bytes that were then thrown away; for a password nobody keeps,
// that and this are the same thing: no one knows a password that opens
// either, and nothing can tell a digest of unknown bytes from random
// characters. It keeps the shape exactly, so that whatever reads the
// field takes it for a real one: each character is one byte of random
// with its low 6 bits kept, which favors none of the 64, and the last
// digest character, which stands for the 2 high bits of the digest's last
// byte, is one of the four ".", "/", "0" and "1" a real field ends in.
func unknownPasswordField(random io.Reader) ([]byte, error) {
	drawn := make([]byte, cryptSaltLength+cryptDigestLength)
	if _, err := io.ReadFull(random, drawn); err != nil {
		return nil, err
	}
	for i, value := range drawn {
		bits := byte(0x3f)
		if i == len(drawn)-1 {
			bits = 0x03
		}
		drawn[i] = cryptAlphabet[value&bits]
	}
	field := "$6$" + string(drawn[:cryptSaltLength]) + "$" + string(drawn[cryptSaltLength:])
	return []byte(field), nil
}

// credential is one systemd credential: its name and its value.
type credential struct {
	name  string
	value []byte
}

// bootCredentials returns the credentials that let the client's key in as
// root and give the guest hostKey as its SSH host key, written with check
// in its private key file.
func bootCredentials(clientKey, hostKey ed25519.PrivateKey, check uint32) []credential {
	clientPublic, _ := clientKey.Public().(ed25519.PublicKey) // always an ed25519.PublicKey
	hostPublic, _ := hostKey.Public().(ed25519.PublicKey)     // always an ed25519.PublicKey
	tmpfiles := tmpfilesLine(hostKeyPath, "0600", privateKeyFile(hostKey, hostKeyComment, check)) +
		tmpfilesLine(hostPublicKeyPath, "0644", authorizedKeyLine(hostPublic, hostKeyComment))
	return []credential{
		{name: "ssh.authorized_keys.root", value: authorizedKeyLine(clientPublic, clientKeyComment)},
		{name: "tmpfiles.extra", value: []byte(tmpfiles)},
	}
}

// tmpfilesLine returns the tmpfiles.d line that writes content, given in
// base64 as the f~ type takes it, to path with mode, owned by root.
func tmpfilesLine(path, mode string, content []byte) string {
	return strings.Join([]string{"f~", path, mode, "root", "root", "-", base64.StdEncoding.EncodeToString(content)}, " ") + "\n"
}

// credentialFile returns the content of the file that -smbios
// type=11,path= passes to the guest as the credential name with value:
// "io.systemd.credential.binary:NAME=BASE64", which systemd decodes, as
// spike 1 passed them.
func credentialFile(name string, value []byte) []byte {
	return []byte("io.systemd.credential.binary:" + name + "=" + base64.StdEncoding.EncodeToString(value))
}

// writeNewFile writes content to a file at path that must not exist yet,
// readable by its owner alone where the file system has modes.
func writeNewFile(path string, content []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.Write(content); err != nil {
		_ = file.Close() // failing already; the directory is removed
		return err
	}
	return file.Close()
}

// copyNewFile copies the file at source to a new file at destination.
func copyNewFile(destination, source string) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer func() { _ = input.Close() }() // read-only: closing cannot lose data
	output, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(output, input); err != nil {
		_ = output.Close() // failing already; the directory is removed
		return err
	}
	return output.Close()
}

// runToEnd runs program with args until it ends or ctx is done; on
// failure the error carries the end of its output.
func runToEnd(ctx context.Context, program string, args ...string) error {
	output := newTail(outputTailBytes)
	command := exec.CommandContext(ctx, program, args...)
	command.Stdout = output
	command.Stderr = output
	if err := command.Run(); err != nil {
		if tail := strings.TrimSpace(output.String()); tail != "" {
			return fmt.Errorf("%w: %s", err, lastLine(tail))
		}
		return err
	}
	return nil
}
