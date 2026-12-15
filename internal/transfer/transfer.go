// Package transfer sends a set of files over one byte stream and receives
// them at the other end: on the way into a build guest, a recipe
// directory's files over an SSH session's stdin; on the way back, the lock
// and the image over its stdout. The same code runs at both ends, and the
// bytes never pass through a shell.
//
// A stream is
//
//	header  "frostroot transfer 1\n"
//	file    'F', name length (uint16), name, size (uint64), the bytes, SHA-256 (32 bytes)
//	...     one file record for each file, in the order sent
//	end     'E', then nothing
//
// with every integer big-endian. A name is a relative path whose elements
// are separated by "/", and is one that Linux and Windows both write as
// the same single file inside the receiving directory.
//
// What Receive reads was written by another machine, so it is read as
// hostile: every length is bounded before anything is allocated for it,
// every name is checked before it reaches a path, a size over the
// receiver's caps is refused before any byte of the file is read, and a
// file is renamed into place only once its bytes match its size and its
// checksum. The package holds no policy: which names to accept, and how
// large they may be, are the caller's.
package transfer

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"frostroot/internal/export"
)

// streamHeader starts every stream. Its last number is the version of the
// framing; a receiver refuses any other. It is text, so that a stream that
// starts with something else, a login banner in an SSH session's output,
// shows what it does start with.
const streamHeader = "frostroot transfer 1\n"

// The tags that start a record.
const (
	fileTag byte = 'F'
	endTag  byte = 'E'
)

// MaxNameLength bounds a name, in bytes. A receiver refuses a longer one
// from its length field, before it reads the name.
const MaxNameLength = 1024

// maxNameElementLength is the longest file name both Linux and Windows
// take, in bytes.
const maxNameElementLength = 255

// temporaryPattern names a file while it is received. It is not derived
// from the file's own name, which may already be as long as a file name
// can be.
const temporaryPattern = ".frostroot-transfer-*.tmp"

// copyBufferSize is how much of a file is moved at a time, and so how far
// a copy goes before it sees a canceled context.
const copyBufferSize = 64 << 10

var (
	// ErrMalformed is wrapped by every error that says the stream is not
	// one Receive can read: a header or a record tag it does not know, a
	// stream cut short, anything after the end mark.
	ErrMalformed = errors.New("malformed transfer stream")
	// ErrUnsafeName is wrapped by every error about a name that is not a
	// relative path both Linux and Windows write inside the directory:
	// empty, absolute, with a ".." or "." or empty element, a backslash, a
	// colon, a control character, or a name Windows reserves.
	ErrUnsafeName = errors.New("unsafe file name")
	// ErrUnexpectedName is wrapped when a stream holds a name the receiver
	// was not told to accept.
	ErrUnexpectedName = errors.New("file not expected")
	// ErrDuplicateName is wrapped when a name comes twice, or its path
	// already exists in the receiving directory.
	ErrDuplicateName = errors.New("file already received")
	// ErrTooLarge is wrapped when a file's declared size is over the
	// receiver's cap on one file, or would take the total over its cap.
	ErrTooLarge = errors.New("file too large")
	// ErrChecksumMismatch is wrapped when a file's bytes do not hash to the
	// SHA-256 the stream gives for them.
	ErrChecksumMismatch = errors.New("file checksum mismatch")
)

// File is one file that was sent or received.
type File struct {
	// Name is the file's slash-separated path relative to the directory.
	Name string
	// Size is its length in bytes.
	Size int64
	// SHA256 is the digest of its bytes.
	SHA256 [sha256.Size]byte
}

// Send writes the files names, each relative to directory, to destination
// as one stream, in the order given, and returns what it sent. A name
// Receive would refuse as unsafe, a name given twice and anything but a
// regular file are refused before anything is written. ctx is checked
// between files and between chunks of a file. After an error, what was
// written is a stream cut short, which Receive refuses; the caller closes
// destination.
func Send(ctx context.Context, destination io.Writer, directory string, names []string) ([]File, error) {
	given := make(map[string]bool, len(names))
	for _, name := range names {
		if err := checkName(name); err != nil {
			return nil, err
		}
		if given[name] {
			return nil, fmt.Errorf("%w: %q is named twice", ErrDuplicateName, name)
		}
		given[name] = true
	}
	output := bufio.NewWriterSize(destination, copyBufferSize)
	if _, err := output.WriteString(streamHeader); err != nil {
		return nil, fmt.Errorf("writing the stream: %w", err)
	}
	sent := make([]File, 0, len(names))
	buffer := make([]byte, copyBufferSize)
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		file, err := sendFile(ctx, output, filepath.Join(directory, filepath.FromSlash(name)), name, buffer)
		if err != nil {
			return nil, err
		}
		sent = append(sent, file)
	}
	if err := output.WriteByte(endTag); err != nil {
		return nil, fmt.Errorf("writing the stream: %w", err)
	}
	if err := output.Flush(); err != nil {
		return nil, fmt.Errorf("writing the stream: %w", err)
	}
	return sent, nil
}

// sendFile writes the record of the file at path, under name.
func sendFile(ctx context.Context, output io.Writer, path, name string, buffer []byte) (File, error) {
	source, err := os.Open(path)
	if err != nil {
		return File{}, err
	}
	// Closing a file opened only for reading cannot lose data, so its error
	// carries nothing worth returning.
	defer func() { _ = source.Close() }()
	info, err := source.Stat()
	if err != nil {
		return File{}, err
	}
	if !info.Mode().IsRegular() {
		return File{}, fmt.Errorf("%s is not a regular file", path)
	}
	size := info.Size()
	record := make([]byte, 0, 1+2+len(name)+8)
	record = append(record, fileTag)
	record = binary.BigEndian.AppendUint16(record, uint16(len(name)))
	record = append(record, name...)
	record = binary.BigEndian.AppendUint64(record, uint64(size))
	if _, err := output.Write(record); err != nil {
		return File{}, fmt.Errorf("writing the stream: %w", err)
	}
	digest := sha256.New()
	copied, err := io.CopyBuffer(io.MultiWriter(output, digest), &contextReader{ctx: ctx, reader: io.LimitReader(source, size)}, buffer)
	if err != nil {
		return File{}, fmt.Errorf("sending %s: %w", path, err)
	}
	if copied < size {
		// The size is already on the stream, so the record cannot be
		// finished.
		return File{}, fmt.Errorf("sending %s: it shrank from %d to %d bytes while it was sent", path, size, copied)
	}
	file := File{Name: name, Size: size}
	digest.Sum(file.SHA256[:0])
	if _, err := output.Write(file.SHA256[:]); err != nil {
		return File{}, fmt.Errorf("writing the stream: %w", err)
	}
	return file, nil
}

// ReceiveOptions says where Receive puts files and which it accepts.
type ReceiveOptions struct {
	// Directory is where the files land. It must exist. Receive never
	// replaces a file, so a fresh directory is best.
	Directory string
	// Names are the only names Receive accepts. A name here need not
	// arrive: the result says which did.
	Names []string
	// MaxFileSize bounds each file's declared size, in bytes.
	MaxFileSize int64
	// MaxSizes bounds the declared size of each file it names, in bytes,
	// within MaxFileSize: a name whose file is smaller than the others,
	// a lock beside an image, is held to its own cap.
	MaxSizes map[string]int64
	// MaxTotalSize bounds the sum of every file's declared size, in bytes.
	MaxTotalSize int64
}

// Receive reads one stream from source into options.Directory and returns
// the files that landed, in the order they came. Each is written to a
// temporary file in its own directory, making the directories its name
// needs, and renamed into place once its bytes matched their size and
// SHA-256. A file whose name is unsafe, not in options.Names, already
// received or already in the directory, or whose declared size is over a
// cap, is refused before any of its bytes are read. Receive reads source
// to its end, since anything after the end mark is refused.
//
// On an error no temporary file is left. Files that landed before it stay,
// whole and checked, and are returned with the error, as are the
// directories made for them and for the file that failed; the caller that
// wants none of a failed stream receives into a directory of its own and
// removes it. ctx is checked between files and between chunks of a file,
// but cannot interrupt a read that blocks: to stop a stuck sender, the
// caller closes source.
func Receive(ctx context.Context, source io.Reader, options ReceiveOptions) ([]File, error) {
	accepted := make(map[string]bool, len(options.Names))
	for _, name := range options.Names {
		if err := checkName(name); err != nil {
			return nil, fmt.Errorf("a name to accept: %w", err)
		}
		accepted[name] = true
	}
	maxSizes := make(map[string]uint64, len(options.MaxSizes))
	for name, size := range options.MaxSizes {
		maxSizes[name] = uint64(max(size, 0))
	}
	info, err := os.Stat(options.Directory)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", options.Directory)
	}
	reception := reception{
		input:        bufio.NewReaderSize(source, copyBufferSize),
		directory:    options.Directory,
		accepted:     accepted,
		received:     make(map[string]bool, len(options.Names)),
		maxFileSize:  uint64(max(options.MaxFileSize, 0)),
		maxSizes:     maxSizes,
		maxTotalSize: uint64(max(options.MaxTotalSize, 0)),
		buffer:       make([]byte, copyBufferSize),
	}
	err = reception.run(ctx)
	return reception.landed, err
}

// reception is one Receive's reading of its stream.
type reception struct {
	input        *bufio.Reader
	directory    string
	accepted     map[string]bool
	received     map[string]bool
	maxFileSize  uint64
	maxSizes     map[string]uint64
	maxTotalSize uint64
	// totalSize is the sum of the sizes declared so far.
	totalSize uint64
	// offset is how many bytes of the stream have been read, for messages.
	offset int64
	landed []File
	buffer []byte
}

func (r *reception) run(ctx context.Context) error {
	header := make([]byte, len(streamHeader))
	if err := r.readFull(header, "the header"); err != nil {
		return err
	}
	if string(header) != streamHeader {
		return fmt.Errorf("%w: it starts with %q, not %q", ErrMalformed, header, streamHeader)
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var tag [1]byte
		if err := r.readFull(tag[:], "a record"); err != nil {
			return err
		}
		switch tag[0] {
		case endTag:
			return r.expectEnd()
		case fileTag:
			if err := r.receiveFile(ctx); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%w: a record at byte %d starts with %#x, which is no record tag", ErrMalformed, r.offset-1, tag[0])
		}
	}
}

// expectEnd refuses anything after the end mark.
func (r *reception) expectEnd() error {
	_, err := r.input.ReadByte()
	if err == nil {
		return fmt.Errorf("%w: something follows the end mark at byte %d", ErrMalformed, r.offset-1)
	}
	if errors.Is(err, io.EOF) {
		return nil
	}
	return fmt.Errorf("reading the stream: %w", err)
}

// receiveFile reads one file record, after its tag, and lands the file.
func (r *reception) receiveFile(ctx context.Context) error {
	var nameLengthField [2]byte
	if err := r.readFull(nameLengthField[:], "a file record"); err != nil {
		return err
	}
	nameLength := binary.BigEndian.Uint16(nameLengthField[:])
	if nameLength > MaxNameLength {
		return fmt.Errorf("%w: a name of %d bytes, over the %d a name may have", ErrUnsafeName, nameLength, MaxNameLength)
	}
	nameField := make([]byte, nameLength)
	if err := r.readFull(nameField, "a name"); err != nil {
		return err
	}
	name := string(nameField)
	if err := checkName(name); err != nil {
		return err
	}
	if !r.accepted[name] {
		return fmt.Errorf("%w: %q", ErrUnexpectedName, name)
	}
	if r.received[name] {
		return fmt.Errorf("%w: %q comes twice", ErrDuplicateName, name)
	}
	r.received[name] = true
	var sizeField [8]byte
	if err := r.readFull(sizeField[:], "a file record"); err != nil {
		return err
	}
	size := binary.BigEndian.Uint64(sizeField[:])
	if size > r.maxFileSize {
		return fmt.Errorf("%w: %q is %d bytes, over the %d one file may have", ErrTooLarge, name, size, r.maxFileSize)
	}
	if nameCap, capped := r.maxSizes[name]; capped && size > nameCap {
		return fmt.Errorf("%w: %q is %d bytes, over the %d it may have", ErrTooLarge, name, size, nameCap)
	}
	// totalSize never passes maxTotalSize, so the subtraction cannot wrap.
	if size > r.maxTotalSize-r.totalSize {
		return fmt.Errorf("%w: %q is %d bytes, which takes the total over the %d the files may have", ErrTooLarge, name, size, r.maxTotalSize)
	}
	r.totalSize += size
	file, err := r.land(ctx, name, int64(size))
	if err != nil {
		return fmt.Errorf("receiving %q: %w", name, err)
	}
	r.landed = append(r.landed, file)
	return nil
}

// land writes the next size bytes of the stream to a temporary file next
// to name's path, checks them against the checksum after them, and renames
// the file into place. Whatever fails, the temporary file is removed.
func (r *reception) land(ctx context.Context, name string, size int64) (File, error) {
	path := filepath.Join(r.directory, filepath.FromSlash(name))
	parent := filepath.Dir(path)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return File{}, err
	}
	// A rename would replace a file. On Windows, and on any file system
	// that folds case, the existing file may be one another name landed.
	_, err := os.Lstat(path)
	if err == nil {
		return File{}, fmt.Errorf("%w: %s already exists", ErrDuplicateName, path)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return File{}, err
	}
	temporary, err := export.CreateTemp(parent, temporaryPattern)
	if err != nil {
		return File{}, err
	}
	file, err := r.fill(ctx, temporary, name, size)
	// Windows renames no file that is open, so it is closed first.
	if closeErr := temporary.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(temporary.Name(), path)
	}
	if err != nil {
		_ = os.Remove(temporary.Name()) // failing already: that error is the one to return
		return File{}, err
	}
	return file, nil
}

// fill copies the file's bytes into temporary and reads the checksum that
// follows them.
func (r *reception) fill(ctx context.Context, temporary *os.File, name string, size int64) (File, error) {
	digest := sha256.New()
	copied, err := io.CopyBuffer(io.MultiWriter(temporary, digest), &contextReader{ctx: ctx, reader: io.LimitReader(r.input, size)}, r.buffer)
	r.offset += copied
	if err != nil {
		return File{}, err
	}
	if copied < size {
		return File{}, fmt.Errorf("%w: it ends in the middle of the file's bytes, at byte %d", ErrMalformed, r.offset)
	}
	var declared [sha256.Size]byte
	if err := r.readFull(declared[:], "a checksum"); err != nil {
		return File{}, err
	}
	file := File{Name: name, Size: size}
	digest.Sum(file.SHA256[:0])
	if file.SHA256 != declared {
		return File{}, fmt.Errorf("%w: the stream gives %x, the bytes hash to %x", ErrChecksumMismatch, declared, file.SHA256)
	}
	// What the caller is told has landed is on disk.
	if err := temporary.Sync(); err != nil {
		return File{}, err
	}
	return file, nil
}

// readFull fills field from the stream. A stream that ends first is
// malformed; what is named says where it ended.
func (r *reception) readFull(field []byte, what string) error {
	count, err := io.ReadFull(r.input, field)
	r.offset += int64(count)
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return fmt.Errorf("%w: it ends in the middle of %s, at byte %d", ErrMalformed, what, r.offset)
	}
	if err != nil {
		return fmt.Errorf("reading the stream: %w", err)
	}
	return nil
}

// contextReader fails the read after which ctx is canceled, so that a copy
// of gigabytes stops at the next chunk, not at its end.
type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *contextReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(buffer)
}

// windowsUnsafeCharacters are the printable characters Windows refuses in
// a file name or reads as something else: a separator, a drive, an
// alternate data stream, a wildcard.
const windowsUnsafeCharacters = `\:*?"<>|`

// checkName returns an error wrapping ErrUnsafeName unless name is a
// relative, slash-separated path that Linux and Windows both write as the
// same file inside a directory.
func checkName(name string) error {
	switch {
	case name == "":
		return fmt.Errorf("%w: an empty name", ErrUnsafeName)
	case len(name) > MaxNameLength:
		return fmt.Errorf("%w: a name of %d bytes, over the %d a name may have", ErrUnsafeName, len(name), MaxNameLength)
	case !utf8.ValidString(name):
		return fmt.Errorf("%w: %q is not UTF-8", ErrUnsafeName, name)
	case strings.HasPrefix(name, "/"):
		return fmt.Errorf("%w: %q is absolute", ErrUnsafeName, name)
	}
	for _, character := range name {
		if unicode.IsControl(character) {
			return fmt.Errorf("%w: %q holds the control character %U", ErrUnsafeName, name, character)
		}
		if strings.ContainsRune(windowsUnsafeCharacters, character) {
			return fmt.Errorf("%w: %q holds %q, which Windows refuses or reads as more than a name", ErrUnsafeName, name, character)
		}
	}
	for element := range strings.SplitSeq(name, "/") {
		switch {
		case element == "":
			return fmt.Errorf("%w: %q has an empty element", ErrUnsafeName, name)
		case element == "." || element == "..":
			return fmt.Errorf("%w: %q has a %q element", ErrUnsafeName, name, element)
		case len(element) > maxNameElementLength:
			return fmt.Errorf("%w: %q has an element of %d bytes, over the %d a file name may have", ErrUnsafeName, name, len(element), maxNameElementLength)
		case strings.HasSuffix(element, ".") || strings.HasSuffix(element, " "):
			// Windows drops a trailing dot or space, so "a." would land as "a".
			return fmt.Errorf("%w: %q has an element that ends in a dot or a space", ErrUnsafeName, name)
		case isWindowsDeviceName(element):
			return fmt.Errorf("%w: %q has an element Windows reads as a device", ErrUnsafeName, name)
		}
	}
	return nil
}

// windowsDeviceNames are the names Windows reads as a device in every
// directory, whatever extension follows them.
var windowsDeviceNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true, "CONIN$": true, "CONOUT$": true,
	"COM0": true, "COM1": true, "COM2": true, "COM3": true, "COM4": true,
	"COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"COM¹": true, "COM²": true, "COM³": true,
	"LPT0": true, "LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true,
	"LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
	"LPT¹": true, "LPT²": true, "LPT³": true,
}

// isWindowsDeviceName reports whether Windows reads the file name element
// as a device: "nul", "aux.txt" and "COM1 .log" all are.
func isWindowsDeviceName(element string) bool {
	stem, _, _ := strings.Cut(element, ".")
	return windowsDeviceNames[strings.ToUpper(strings.TrimRight(stem, " "))]
}
