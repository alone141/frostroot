package transfer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// writeTree writes files, keyed by slash-separated names, under directory.
func writeTree(tb testing.TB, directory string, files map[string][]byte) {
	tb.Helper()
	for name, content := range files {
		path := filepath.Join(directory, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			tb.Fatal(err)
		}
		if err := os.WriteFile(path, content, 0o644); err != nil {
			tb.Fatal(err)
		}
	}
}

// sendStream sends names from directory and returns the stream.
func sendStream(tb testing.TB, directory string, names []string) []byte {
	tb.Helper()
	var stream bytes.Buffer
	if _, err := Send(context.Background(), &stream, directory, names); err != nil {
		tb.Fatalf("Send = %v", err)
	}
	return stream.Bytes()
}

// fileRecord is the record of a file with the given bytes, whose size and
// checksum say what the bytes are.
func fileRecord(name string, content []byte) []byte {
	digest := sha256.Sum256(content)
	return rawFileRecord(name, uint64(len(content)), content, digest[:])
}

// rawFileRecord is a file record with every field as given.
func rawFileRecord(name string, size uint64, content, digest []byte) []byte {
	record := []byte{fileTag}
	record = binary.BigEndian.AppendUint16(record, uint16(len(name)))
	record = append(record, name...)
	record = binary.BigEndian.AppendUint64(record, size)
	record = append(record, content...)
	return append(record, digest...)
}

// streamOf is a whole stream of the records given.
func streamOf(records ...[]byte) []byte {
	stream := []byte(streamHeader)
	for _, record := range records {
		stream = append(stream, record...)
	}
	return append(stream, endTag)
}

// receiveInto receives stream into a fresh directory, named destination,
// inside a fresh root, and checks what landed.
func receiveInto(tb testing.TB, stream io.Reader, options ReceiveOptions) (destination string, landed []File, err error) {
	tb.Helper()
	return receiveCancelableInto(tb, context.Background, stream, options)
}

// receiveCancelableInto is receiveInto with the context newContext
// returns.
func receiveCancelableInto(tb testing.TB, newContext func() context.Context, stream io.Reader, options ReceiveOptions) (destination string, landed []File, err error) {
	tb.Helper()
	root := tb.TempDir()
	destination = filepath.Join(root, "destination")
	if err := os.Mkdir(destination, 0o755); err != nil {
		tb.Fatal(err)
	}
	options.Directory = destination
	landed, err = Receive(newContext(), stream, options)
	checkLanded(tb, root, destination, landed)
	return destination, landed, err
}

// checkLanded fails unless root holds nothing but destination, and the
// files under destination are exactly landed, each with the size and
// digest the result gives it: nothing was written elsewhere, and no
// temporary file was left.
func checkLanded(tb testing.TB, root, destination string, landed []File) {
	tb.Helper()
	want := make(map[string]File, len(landed))
	for _, file := range landed {
		want[file.Name] = file
	}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == root || path == destination {
			return nil
		}
		relative, err := filepath.Rel(destination, path)
		if err != nil || !filepath.IsLocal(relative) {
			tb.Errorf("%s was written outside the destination", path)
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		name := filepath.ToSlash(relative)
		file, found := want[name]
		if !found {
			tb.Errorf("%s is in the destination, but not among the files that landed", name)
			return nil
		}
		delete(want, name)
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if int64(len(content)) != file.Size || sha256.Sum256(content) != file.SHA256 {
			tb.Errorf("%s: %d bytes with SHA-256 %x, but the result says %d bytes with %x", name, len(content), sha256.Sum256(content), file.Size, file.SHA256)
		}
		return nil
	})
	if err != nil {
		tb.Fatal(err)
	}
	for name := range want {
		tb.Errorf("%s is among the files that landed, but not in the destination", name)
	}
}

func TestRoundTripThroughAPipe(t *testing.T) {
	random := rand.New(rand.NewChaCha8([32]byte{1}))
	large := make([]byte, 3<<20+12345)
	for i := range large {
		large[i] = byte(random.Uint32())
	}
	files := map[string][]byte{
		"frostroot.toml":    []byte("name = \"dev\"\n"),
		"empty":             nil,
		"keys/a.asc":        []byte("-----BEGIN PGP PUBLIC KEY BLOCK-----\n"),
		"vendor/debs/x.deb": large,
	}
	source := t.TempDir()
	writeTree(t, source, files)
	names := []string{"frostroot.toml", "empty", "keys/a.asc", "vendor/debs/x.deb"}

	reader, writer := io.Pipe()
	sendResult := make(chan []File, 1)
	go func() {
		sent, err := Send(context.Background(), writer, source, names)
		sendResult <- sent
		_ = writer.CloseWithError(err) // a pipe's close always returns nil
	}()
	destination, received, err := receiveInto(t, reader, ReceiveOptions{
		Names:        append(slices.Clone(names), "frostroot.lock"),
		MaxFileSize:  4 << 20,
		MaxTotalSize: 8 << 20,
	})
	if err != nil {
		t.Fatalf("Receive = %v", err)
	}
	sent := <-sendResult
	if !slices.Equal(received, sent) {
		t.Errorf("received %v, want what was sent, %v", received, sent)
	}
	for index, file := range received {
		if file.Name != names[index] {
			t.Errorf("file %d is %q, want %q", index, file.Name, names[index])
		}
		if want := sha256.Sum256(files[file.Name]); file.SHA256 != want || file.Size != int64(len(files[file.Name])) {
			t.Errorf("%s: %d bytes with SHA-256 %x, want %d with %x", file.Name, file.Size, file.SHA256, len(files[file.Name]), want)
		}
		content, err := os.ReadFile(filepath.Join(destination, filepath.FromSlash(file.Name)))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(content, files[file.Name]) {
			t.Errorf("%s: the received bytes differ from those sent", file.Name)
		}
	}
}

func TestReceiveRefuses(t *testing.T) {
	content := []byte("abc")
	digest := sha256.Sum256(content)
	options := ReceiveOptions{Names: []string{"a", "b", "keys/k.asc"}, MaxFileSize: 8, MaxTotalSize: 12}
	for _, testCase := range []struct {
		name    string
		stream  []byte
		want    error
		landed  int
		options *ReceiveOptions
	}{
		{name: "an absolute name", stream: streamOf(fileRecord("/a", content)), want: ErrUnsafeName},
		{name: "a .. element", stream: streamOf(fileRecord("../a", content)), want: ErrUnsafeName},
		{name: "a .. element inside", stream: streamOf(fileRecord("keys/../a", content)), want: ErrUnsafeName},
		{name: "a . element", stream: streamOf(fileRecord("./a", content)), want: ErrUnsafeName},
		{name: "an empty element", stream: streamOf(fileRecord("keys//k.asc", content)), want: ErrUnsafeName},
		{name: "a trailing slash", stream: streamOf(fileRecord("keys/", content)), want: ErrUnsafeName},
		{name: "a backslash", stream: streamOf(fileRecord(`keys\k.asc`, content)), want: ErrUnsafeName},
		{name: "a backslash climbing out", stream: streamOf(fileRecord(`..\a`, content)), want: ErrUnsafeName},
		{name: "a drive letter", stream: streamOf(fileRecord("C:/a", content)), want: ErrUnsafeName},
		{name: "a colon", stream: streamOf(fileRecord("a:stream", content)), want: ErrUnsafeName},
		{name: "a NUL", stream: streamOf(fileRecord("a\x00b", content)), want: ErrUnsafeName},
		{name: "a control character", stream: streamOf(fileRecord("a\nb", content)), want: ErrUnsafeName},
		{name: "an empty name", stream: streamOf(fileRecord("", content)), want: ErrUnsafeName},
		{name: "a name that is not UTF-8", stream: streamOf(fileRecord("a\xff", content)), want: ErrUnsafeName},
		{name: "a trailing dot", stream: streamOf(fileRecord("a.", content)), want: ErrUnsafeName},
		{name: "a trailing space", stream: streamOf(fileRecord("a ", content)), want: ErrUnsafeName},
		{name: "a Windows device", stream: streamOf(fileRecord("keys/aux.asc", content)), want: ErrUnsafeName},
		{name: "an element too long", stream: streamOf(fileRecord(strings.Repeat("a", 256), content)), want: ErrUnsafeName},
		// Only the length field: the name is refused before it is read.
		{name: "a name too long", stream: append([]byte(streamHeader+"F"), 0xff, 0xff), want: ErrUnsafeName},
		{name: "a name not to accept", stream: streamOf(fileRecord("c", content)), want: ErrUnexpectedName},
		{name: "a name twice", stream: streamOf(fileRecord("a", content), fileRecord("a", content)), want: ErrDuplicateName, landed: 1},
		// Only the size: the file is refused before its bytes are read.
		{name: "a file over the cap", stream: rawFileRecordStream("a", 9), want: ErrTooLarge},
		{name: "a file of 2^64-1 bytes", stream: rawFileRecordStream("a", 1<<64-1), want: ErrTooLarge},
		{name: "a file over its own cap", stream: rawFileRecordStream("a", 3), want: ErrTooLarge, options: &ReceiveOptions{Names: []string{"a", "b"}, MaxFileSize: 8, MaxSizes: map[string]int64{"a": 2}, MaxTotalSize: 12}},
		{name: "a negative cap of its own", stream: streamOf(fileRecord("a", content)), want: ErrTooLarge, options: &ReceiveOptions{Names: []string{"a"}, MaxFileSize: 8, MaxSizes: map[string]int64{"a": -1}, MaxTotalSize: 8}},
		{name: "files over the total", stream: streamOf(fileRecord("a", []byte("12345678")), fileRecord("b", []byte("12345"))), want: ErrTooLarge, landed: 1},
		{name: "negative caps", stream: streamOf(fileRecord("a", content)), want: ErrTooLarge, options: &ReceiveOptions{Names: []string{"a"}, MaxFileSize: -1, MaxTotalSize: -1}},
		{name: "a checksum mismatch", stream: streamOf(rawFileRecord("a", 3, []byte("abd"), digest[:])), want: ErrChecksumMismatch},
		{name: "another header", stream: append([]byte("frostroot transfer 2\n"), endTag), want: ErrMalformed},
		{name: "a login banner", stream: []byte("Welcome to Ubuntu 26.04 LTS\n" + streamHeader + "E"), want: ErrMalformed},
		{name: "an empty stream", stream: nil, want: ErrMalformed},
		{name: "no end mark", stream: []byte(streamHeader), want: ErrMalformed},
		{name: "an unknown record", stream: []byte(streamHeader + "X"), want: ErrMalformed},
		{name: "something after the end mark", stream: append(streamOf(fileRecord("a", content)), 'F'), want: ErrMalformed, landed: 1},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			testOptions := options
			if testCase.options != nil {
				testOptions = *testCase.options
			}
			_, landed, err := receiveInto(t, bytes.NewReader(testCase.stream), testOptions)
			if !errors.Is(err, testCase.want) {
				t.Fatalf("Receive = %v, want an error wrapping %v", err, testCase.want)
			}
			if len(landed) != testCase.landed {
				t.Errorf("%d files landed, want %d", len(landed), testCase.landed)
			}
		})
	}
}

// rawFileRecordStream is a stream cut right after the size of a file
// record.
func rawFileRecordStream(name string, size uint64) []byte {
	stream := append([]byte(streamHeader), fileTag)
	stream = binary.BigEndian.AppendUint16(stream, uint16(len(name)))
	stream = append(stream, name...)
	return binary.BigEndian.AppendUint64(stream, size)
}

// TestReceiveHoldsANameToItsOwnCap: a name with a cap of its own lands up
// to that cap, and the other names keep the cap on one file.
func TestReceiveHoldsANameToItsOwnCap(t *testing.T) {
	stream := streamOf(fileRecord("a", []byte("12")), fileRecord("b", []byte("12345678")))
	_, landed, err := receiveInto(t, bytes.NewReader(stream), ReceiveOptions{
		Names:        []string{"a", "b"},
		MaxFileSize:  8,
		MaxSizes:     map[string]int64{"a": 2, "c": 1},
		MaxTotalSize: 16,
	})
	if err != nil {
		t.Fatalf("Receive = %v", err)
	}
	if len(landed) != 2 {
		t.Errorf("%d files landed, want a and b", len(landed))
	}
}

func TestReceiveRefusesAnUnsafeNameToAccept(t *testing.T) {
	_, _, err := receiveInto(t, bytes.NewReader(streamOf()), ReceiveOptions{Names: []string{"../a"}})
	if !errors.Is(err, ErrUnsafeName) {
		t.Errorf("Receive = %v, want an error wrapping ErrUnsafeName", err)
	}
}

func TestReceiveNeverReplacesAFile(t *testing.T) {
	directory := t.TempDir()
	writeTree(t, directory, map[string][]byte{"a": []byte("before")})
	_, err := Receive(context.Background(), bytes.NewReader(streamOf(fileRecord("a", []byte("after")))), ReceiveOptions{
		Directory: directory, Names: []string{"a"}, MaxFileSize: 8, MaxTotalSize: 8,
	})
	if !errors.Is(err, ErrDuplicateName) {
		t.Errorf("Receive = %v, want an error wrapping ErrDuplicateName", err)
	}
	content, err := os.ReadFile(filepath.Join(directory, "a"))
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "before" {
		t.Errorf("a holds %q, want %q, as it was", content, "before")
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("the directory holds %d entries, want only a", len(entries))
	}
}

// cancelingReader passes a stream through and cancels a context when it
// is asked for the byte at cancelAt. No read crosses that byte, so whoever
// reads from it has had every byte before it when the context is canceled.
type cancelingReader struct {
	stream   []byte
	offset   int
	cancelAt int
	cancel   context.CancelFunc
}

func (r *cancelingReader) Read(buffer []byte) (int, error) {
	if r.offset == len(r.stream) {
		return 0, io.EOF
	}
	if r.offset == r.cancelAt {
		r.cancel()
	}
	end := len(r.stream)
	if r.offset < r.cancelAt {
		end = r.cancelAt
	}
	count := copy(buffer, r.stream[r.offset:end])
	r.offset += count
	return count, nil
}

func TestReceiveCanceledLeavesNoTemporaryFile(t *testing.T) {
	second := make([]byte, 1<<20)
	files := map[string][]byte{"a": []byte("first"), "b": second}
	source := t.TempDir()
	writeTree(t, source, files)
	stream := sendStream(t, source, []string{"a", "b"})
	// Where the second record starts: the first file's stream ends there,
	// but for its end mark.
	secondRecord := len(sendStream(t, source, []string{"a"})) - 1
	for _, testCase := range []struct {
		name     string
		cancelAt int
	}{
		{"between the two files", secondRecord},
		{"in the middle of the second file", secondRecord + 1 + 2 + 1 + 8 + len(second)/2},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			reader := &cancelingReader{stream: stream, cancelAt: testCase.cancelAt, cancel: cancel}
			_, landed, err := receiveCancelableInto(t, func() context.Context { return ctx }, reader, ReceiveOptions{Names: []string{"a", "b"}, MaxFileSize: 2 << 20, MaxTotalSize: 2 << 20})
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("Receive = %v, want context.Canceled", err)
			}
			if len(landed) != 1 || landed[0].Name != "a" {
				t.Errorf("landed %v, want only a", landed)
			}
		})
	}
}

// TestReceiveRefusesEveryCutOfAStream: a stream cut at any byte is
// malformed, keeps the files whole before the cut, and leaves no temporary
// file.
func TestReceiveRefusesEveryCutOfAStream(t *testing.T) {
	source := t.TempDir()
	writeTree(t, source, map[string][]byte{"a": []byte("first"), "empty": nil, "keys/k.asc": []byte("key")})
	names := []string{"a", "empty", "keys/k.asc"}
	stream := sendStream(t, source, names)
	options := ReceiveOptions{Names: names, MaxFileSize: 8, MaxTotalSize: 16}
	for length := range stream {
		_, landed, err := receiveInto(t, bytes.NewReader(stream[:length]), options)
		if !errors.Is(err, ErrMalformed) {
			t.Errorf("Receive of the first %d bytes = %v, want an error wrapping ErrMalformed", length, err)
		}
		for index, file := range landed {
			if file.Name != names[index] {
				t.Errorf("Receive of the first %d bytes landed %q as file %d, want %q", length, file.Name, index, names[index])
			}
		}
	}
	// A cut in the middle of a large file's bytes, past the first chunk.
	writeTree(t, source, map[string][]byte{"large": make([]byte, 3*copyBufferSize)})
	stream = sendStream(t, source, []string{"large"})
	_, _, err := receiveInto(t, bytes.NewReader(stream[:len(stream)/2]), ReceiveOptions{Names: []string{"large"}, MaxFileSize: 1 << 20, MaxTotalSize: 1 << 20})
	if !errors.Is(err, ErrMalformed) {
		t.Errorf("Receive of half a large file = %v, want an error wrapping ErrMalformed", err)
	}
}

// failingReader fails as a broken connection does, after some bytes.
type failingReader struct {
	stream []byte
}

var errConnection = errors.New("connection reset by peer")

func (r *failingReader) Read(buffer []byte) (int, error) {
	if len(r.stream) == 0 {
		return 0, errConnection
	}
	count := copy(buffer, r.stream)
	r.stream = r.stream[count:]
	return count, nil
}

// TestReceiveTellsAFailingSourceFromAMalformedStream: a broken connection
// is not a malformed stream.
func TestReceiveTellsAFailingSourceFromAMalformedStream(t *testing.T) {
	stream := streamOf(fileRecord("a", make([]byte, 3*copyBufferSize)))
	for _, length := range []int{len(streamHeader) - 1, len(stream) / 2, len(stream) - 1} {
		_, _, err := receiveInto(t, &failingReader{stream: stream[:length]}, ReceiveOptions{Names: []string{"a"}, MaxFileSize: 1 << 20, MaxTotalSize: 1 << 20})
		if !errors.Is(err, errConnection) || errors.Is(err, ErrMalformed) {
			t.Errorf("Receive from a source failing after %d bytes = %v, want its error and not ErrMalformed", length, err)
		}
	}
}

func TestSendRefuses(t *testing.T) {
	source := t.TempDir()
	writeTree(t, source, map[string][]byte{"a": []byte("abc"), "keys/k.asc": nil})
	for _, testCase := range []struct {
		name  string
		names []string
		want  error
	}{
		{"an unsafe name", []string{"a", "../a"}, ErrUnsafeName},
		{"a name twice", []string{"a", "a"}, ErrDuplicateName},
		{"a directory", []string{"keys"}, nil},
		{"a missing file", []string{"missing"}, fs.ErrNotExist},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			var stream bytes.Buffer
			sent, err := Send(context.Background(), &stream, source, testCase.names)
			if err == nil || (testCase.want != nil && !errors.Is(err, testCase.want)) {
				t.Fatalf("Send = %v, want an error wrapping %v", err, testCase.want)
			}
			if sent != nil {
				t.Errorf("Send returned %v with its error, want nothing", sent)
			}
		})
	}
}

func TestSendStopsWhenCanceled(t *testing.T) {
	source := t.TempDir()
	writeTree(t, source, map[string][]byte{"a": []byte("abc")})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Send(ctx, io.Discard, source, []string{"a"}); !errors.Is(err, context.Canceled) {
		t.Errorf("Send = %v, want context.Canceled", err)
	}
}

// FuzzReceive: the guest's stream is hostile input. Whatever it holds,
// Receive does not panic, writes nothing outside its directory, leaves no
// temporary file, refuses with one of its own errors, and every file that
// landed is within the caps and has the digest the result gives it.
func FuzzReceive(f *testing.F) {
	names := []string{"a", "b", "keys/k.asc", "vendor/debs/x.deb"}
	const maxFileSize, maxTotalSize = 1 << 12, 1 << 13
	content := []byte("abc")
	digest := sha256.Sum256(content)
	f.Add(streamOf(fileRecord("a", content), fileRecord("b", nil), fileRecord("keys/k.asc", []byte("key")), fileRecord("vendor/debs/x.deb", make([]byte, 1000))))
	f.Add(streamOf(fileRecord("vendor/debs/x.deb", content)))
	f.Add(streamOf(rawFileRecord("a", 3, []byte("abd"), digest[:])))
	f.Add(streamOf(fileRecord("../a", content)))
	f.Add(streamOf(fileRecord("a", content), fileRecord("a", content)))
	f.Add(rawFileRecordStream("a", maxFileSize+1))
	f.Add(streamOf())
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, stream []byte) {
		_, landed, err := receiveInto(t, bytes.NewReader(stream), ReceiveOptions{Names: names, MaxFileSize: maxFileSize, MaxTotalSize: maxTotalSize})
		if err != nil {
			refusals := []error{ErrMalformed, ErrUnsafeName, ErrUnexpectedName, ErrDuplicateName, ErrTooLarge, ErrChecksumMismatch}
			if !slices.ContainsFunc(refusals, func(refusal error) bool { return errors.Is(err, refusal) }) {
				t.Fatalf("Receive = %v, which wraps none of the package's errors", err)
			}
		}
		var total int64
		for _, file := range landed {
			if !slices.Contains(names, file.Name) {
				t.Errorf("%q landed, which was not to be accepted", file.Name)
			}
			if file.Size > maxFileSize {
				t.Errorf("%q landed with %d bytes, over the cap", file.Name, file.Size)
			}
			total += file.Size
		}
		if total > maxTotalSize {
			t.Errorf("%d bytes landed, over the total", total)
		}
	})
}
