package gui

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"frostroot/internal/form"
)

// formCommands is fakeCommands whose form has one question more than
// form's own, which the layout does not know, and carries an answer of its
// own besides the questions'.
type formCommands struct {
	fakeCommands
}

// newQuestion is the question form does not have yet.
var newQuestion = form.Field{Key: "new_question", Page: form.PageSystem, Kind: form.KindConfirm, Title: "A question added later"}

func (f *formCommands) Form(string) (Form, error) {
	f.record("Form")
	fields := append(form.Fields(form.Host{}), newQuestion)
	values := form.Defaults(form.Host{})
	values["original_include"] = []string{"git"}
	values[form.KeyArchiveURL] = "http://mirror.example/ubuntu"
	return Form{Fields: fields, Values: values}, nil
}

// TestGuiServesEveryField: the form route serves every one of form's
// questions, of every family and target, with its kind and options, and
// puts a question the layout does not name in the More fold; the answers
// it serves are the questions' and the hidden ones a page may send, never
// what the form carries for itself.
func TestGuiServesEveryField(t *testing.T) {
	commands := &formCommands{}
	server := newTestServer(t, &commands.fakeCommands)
	server.options.Commands = commands
	response := server.do(t, request{method: http.MethodGet, target: "/api/form"})
	var served formJSON
	if err := json.Unmarshal([]byte(readBody(t, response)), &served); err != nil {
		t.Fatal(err)
	}
	fields := form.Fields(form.Host{})
	if len(served.Fields) != len(fields)+1 {
		t.Fatalf("served %d fields, want form's %d and the new one", len(served.Fields), len(fields))
	}
	for i, field := range fields {
		got := served.Fields[i]
		if got.Key != field.Key || got.Title != field.Title || got.Page != field.Page || got.Kind != kindNames[field.Kind] || got.Kind == "" {
			t.Errorf("field %d = %+v, want %s %q", i, got, field.Key, field.Title)
		}
		if len(got.Options) != len(field.Options) || len(got.Families) != len(field.Families) || !slices.Equal(got.Targets, field.Targets) {
			t.Errorf("field %s: %d options, families %v, targets %v; want %d, %v, %v", field.Key, len(got.Options), got.Families, got.Targets, len(field.Options), field.Families, field.Targets)
		}
		if !slices.Contains(served.Folds, got.Fold) {
			t.Errorf("field %s is in the fold %q, which is not among %q", field.Key, got.Fold, served.Folds)
		}
		if _, placed := layout[field.Key]; !placed && got.Fold != FoldMore {
			t.Errorf("field %s, which the layout does not name, is in %q, want %q", field.Key, got.Fold, FoldMore)
		}
	}
	if last := served.Fields[len(served.Fields)-1]; last.Key != newQuestion.Key || last.Fold != FoldMore {
		t.Errorf("the new question = %+v, want it in %q", last, FoldMore)
	}
	if _, carried := served.Values["original_include"]; carried {
		t.Error("the form's own answers were served")
	}
	if served.Values[form.KeyArchiveURL] != "http://mirror.example/ubuntu" || served.Values[form.KeyImageName] != "lab" {
		t.Errorf("values = %v, want the questions' and the mirror", served.Values)
	}
}

// TestDecodeAnswers: each answer is read as its question's kind takes it,
// and anything else is refused.
func TestDecodeAnswers(t *testing.T) {
	fields := append(form.Fields(form.Host{}), form.NoteField(form.PageImage, "Note", "read me"))
	for _, test := range []struct {
		name, answers string
		want          form.Values
	}{
		{"text, list and yes or no", `{"image_name":"lab","packages":["git"],"sudo":false}`, form.Values{form.KeyImageName: "lab", form.KeyPackages: []string{"git"}, form.KeySudo: false}},
		{"an empty list", `{"packages":[]}`, form.Values{form.KeyPackages: []string{}}},
		{"the mirror", `{"archive_url":"http://mirror.example/ubuntu"}`, form.Values{form.KeyArchiveURL: "http://mirror.example/ubuntu"}},
		{"what the form carries for itself", `{"original_include":["git"]}`, nil},
		{"an unknown key", `{"flags":"--insecure"}`, nil},
		{"a note", `{"note:Image":"x"}`, nil},
		{"a list for text", `{"image_name":["lab"]}`, nil},
		{"text for yes or no", `{"sudo":"yes"}`, nil},
		{"null", `{"image_name":null}`, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			var raw map[string]json.RawMessage
			if err := json.Unmarshal([]byte(test.answers), &raw); err != nil {
				t.Fatal(err)
			}
			got, err := decodeAnswers(raw, fields)
			if test.want == nil {
				if err == nil {
					t.Errorf("decodeAnswers(%s) = %v, want a refusal", test.answers, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("decodeAnswers(%s): %v", test.answers, err)
			}
			wantJSON, _ := json.Marshal(test.want)
			gotJSON, _ := json.Marshal(got)
			if string(gotJSON) != string(wantJSON) {
				t.Errorf("decodeAnswers(%s) = %s, want %s", test.answers, gotJSON, wantJSON)
			}
		})
	}
}

// TestAnswersOfAnUnknownImageAreRefused: a write or a check names an image
// the GUI knows; only a new image has none.
func TestAnswersOfAnUnknownImageAreRefused(t *testing.T) {
	server := newTestServer(t, &fakeCommands{})
	for _, target := range []string{"/api/images/write", "/api/form/check"} {
		response := server.do(t, request{method: http.MethodPost, target: target, body: `{"dir":"/images/other","answers":{}}`})
		readBody(t, response)
		if response.StatusCode != http.StatusNotFound {
			t.Errorf("POST %s of an unknown image = %d, want 404", target, response.StatusCode)
		}
	}
	response := server.do(t, request{method: http.MethodPost, target: "/api/images/write", body: `{"dir":"","answers":{}}`})
	readBody(t, response)
	if response.StatusCode != http.StatusNotFound {
		t.Errorf("POST /api/images/write without an image = %d, want 404", response.StatusCode)
	}
	response = server.do(t, request{method: http.MethodPost, target: "/api/images/new", body: `{"answers":{"image_name":"lab2"}}`})
	readBody(t, response)
	if response.StatusCode != http.StatusOK || !slices.Contains(server.commands.called(), "WriteAnswers") {
		t.Errorf("POST /api/images/new = %d, calls %v; want it written", response.StatusCode, server.commands.called())
	}
}

// TestSearchNeedsASearchField: only a search field's index is searched.
func TestSearchNeedsASearchField(t *testing.T) {
	server := newTestServer(t, &fakeCommands{})
	for field, want := range map[string]int{form.KeyOtherPackages: http.StatusOK, form.KeyPythonPackages: http.StatusOK, form.KeyImageName: http.StatusBadRequest, "": http.StatusBadRequest} {
		response := server.do(t, request{method: http.MethodPost, target: "/api/search", body: `{"answers":{},"field":"` + field + `","query":"git"}`})
		readBody(t, response)
		if response.StatusCode != want {
			t.Errorf("search of %q = %d, want %d", field, response.StatusCode, want)
		}
	}
}

// TestBrowseListsFoldersAndTheFilesAskedFor: the picker lists the folders
// and the files of the kinds asked for, without hidden names, with the
// folder above; it starts at the roots.
func TestBrowseListsFoldersAndTheFilesAskedFor(t *testing.T) {
	dir := t.TempDir()
	for _, folder := range []string{"images", ".cache"} {
		if err := os.Mkdir(filepath.Join(dir, folder), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"proxy.PEM", "notes.txt", ".hidden.pem"} {
		if err := os.WriteFile(filepath.Join(dir, file), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	server := newTestServer(t, &fakeCommands{})
	server.options.Roots = func() []string { return []string{dir} }
	response := server.do(t, request{method: http.MethodGet, target: "/api/browse?dir=" + url.QueryEscape(dir) + "&files=.pem,.crt"})
	var listed listing
	if err := json.Unmarshal([]byte(readBody(t, response)), &listed); err != nil {
		t.Fatal(err)
	}
	want := []entry{{Name: "images", Path: filepath.Join(dir, "images"), Folder: true}, {Name: "proxy.PEM", Path: filepath.Join(dir, "proxy.PEM")}}
	if !slices.Equal(listed.Entries, want) || listed.Dir != dir || listed.Parent != filepath.Dir(dir) || !slices.Equal(listed.Roots, []string{dir}) {
		t.Errorf("listing = %+v, want %+v in %s", listed, want, dir)
	}
	response = server.do(t, request{method: http.MethodGet, target: "/api/browse"})
	listed = listing{}
	if err := json.Unmarshal([]byte(readBody(t, response)), &listed); err != nil {
		t.Fatal(err)
	}
	if listed.Dir != "" || len(listed.Entries) != 0 || !slices.Equal(listed.Roots, []string{dir}) {
		t.Errorf("the start = %+v, want the roots alone", listed)
	}
	for _, target := range []string{"/api/browse?dir=relative", "/api/browse?dir=" + url.QueryEscape(filepath.Join(dir, "absent"))} {
		response := server.do(t, request{method: http.MethodGet, target: target})
		readBody(t, response)
		if response.StatusCode == http.StatusOK {
			t.Errorf("GET %s = 200, want a refusal", target)
		}
	}
}

// TestShowInFolderStaysInTheImage: Show in folder opens an image's folder
// or a file in it, and nothing else; a server without a browser offers it
// not at all.
func TestShowInFolderStaysInTheImage(t *testing.T) {
	server := newTestServer(t, &fakeCommands{})
	for body, want := range map[string]int{
		`{"dir":` + knownDirJSON + `}`:                                  http.StatusOK,
		`{"dir":` + knownDirJSON + `,"file":"dist/lab.tar.gz"}`:         http.StatusOK,
		`{"dir":` + knownDirJSON + `,"file":"../other/frostroot.lock"}`: http.StatusBadRequest,
		`{"dir":` + knownDirJSON + `,"file":"/etc/passwd"}`:             http.StatusBadRequest,
		`{"dir":"/images/other"}`:                                       http.StatusNotFound,
	} {
		response := server.do(t, request{method: http.MethodPost, target: "/api/show", body: body})
		readBody(t, response)
		if response.StatusCode != want {
			t.Errorf("POST /api/show %s = %d, want %d", body, response.StatusCode, want)
		}
	}
	shown := 0
	for _, call := range server.commands.called() {
		if call == "ShowInFolder" {
			shown++
		}
	}
	if shown != 2 {
		t.Errorf("ShowInFolder ran %d times, want 2", shown)
	}
	server.options.ShowFolders = false
	response := server.do(t, request{method: http.MethodPost, target: "/api/show", body: `{"dir":` + knownDirJSON + `}`})
	readBody(t, response)
	if response.StatusCode != http.StatusNotFound {
		t.Errorf("Show in folder without a browser = %d, want 404", response.StatusCode)
	}
}

// TestOpenFolderTakesAnAbsolutePath: a folder is opened by its whole path.
func TestOpenFolderTakesAnAbsolutePath(t *testing.T) {
	server := newTestServer(t, &fakeCommands{})
	response := server.do(t, request{method: http.MethodPost, target: "/api/images/open", body: `{"dir":"images/lab"}`})
	readBody(t, response)
	if response.StatusCode != http.StatusBadRequest || slices.Contains(server.commands.called(), "OpenFolder") {
		t.Errorf("opening a relative folder = %d, calls %v; want 400 and nothing opened", response.StatusCode, server.commands.called())
	}
}

// TestQuitWaitsForNoJob: quit stops the server, but not while a job runs.
func TestQuitWaitsForNoJob(t *testing.T) {
	commands := &fakeCommands{release: make(chan struct{}), jobOutcome: Outcome{Result: &Result{}}}
	server := newTestServer(t, commands)
	readBody(t, server.do(t, request{method: http.MethodPost, target: "/api/jobs/build", body: `{"dir":` + knownDirJSON + `}`}))
	response := server.do(t, request{method: http.MethodPost, target: "/api/quit"})
	if job, refusal := decodeJob(t, response); response.StatusCode != http.StatusConflict || job.Name != JobBuild || refusal == "" {
		t.Errorf("quit during a build = %d %+v %q, want 409 naming it", response.StatusCode, job, refusal)
	}
	select {
	case <-server.quit:
		t.Fatal("quit stopped the server during a build")
	default:
	}
	close(commands.release)
	waitForJob(t, server)
	for range 2 {
		response = server.do(t, request{method: http.MethodPost, target: "/api/quit"})
		readBody(t, response)
		if response.StatusCode != http.StatusAccepted {
			t.Errorf("quit = %d, want 202", response.StatusCode)
		}
	}
	<-server.quit
}

// TestAddCertificateNeedsAKnownImageAndAFile: a certificate is copied only
// into an image the GUI knows, and only from a file named by its whole
// path; the answer is the path the recipe names it by.
func TestAddCertificateNeedsAKnownImageAndAFile(t *testing.T) {
	server := newTestServer(t, &fakeCommands{})
	for body, want := range map[string]int{
		`{"dir":` + knownDirJSON + `,"file":` + knownDirJSON + `}`: http.StatusOK,
		`{"dir":` + knownDirJSON + `,"file":"proxy.pem"}`:          http.StatusBadRequest,
		`{"dir":` + knownDirJSON + `,"file":""}`:                   http.StatusBadRequest,
		`{"dir":"/images/other","file":` + knownDirJSON + `}`:      http.StatusNotFound,
		`{"dir":` + knownDirJSON + `,"file":"x","more":1}`:         http.StatusBadRequest,
	} {
		response := server.do(t, request{method: http.MethodPost, target: "/api/certificates/add", body: body})
		answer := readBody(t, response)
		if response.StatusCode != want {
			t.Errorf("POST /api/certificates/add %s = %d, want %d", body, response.StatusCode, want)
		}
		if want == http.StatusOK {
			var added struct {
				Path string `json:"path"`
			}
			if err := json.Unmarshal([]byte(answer), &added); err != nil || added.Path != "certs/proxy.pem" {
				t.Errorf("the answer = %s, want the path", answer)
			}
		}
	}
	added := 0
	for _, call := range server.commands.called() {
		if call == "AddCertificate" {
			added++
		}
	}
	if added != 1 {
		t.Errorf("AddCertificate ran %d times, want 1", added)
	}
}

// TestNewImageGoesInTheFolderChosen: a new image with a folder is written
// there, by its whole path; without one it goes where it always did.
func TestNewImageGoesInTheFolderChosen(t *testing.T) {
	for _, test := range []struct {
		name, body string
		wantStatus int
		wantCall   string
	}{
		{"no folder", `{"answers":{}}`, http.StatusOK, "WriteAnswers"},
		{"a folder", `{"answers":{},"folder":` + knownDirJSON + `}`, http.StatusOK, "WriteNewImage"},
		{"a relative folder", `{"answers":{},"folder":"images/lab"}`, http.StatusBadRequest, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := newTestServer(t, &fakeCommands{})
			response := server.do(t, request{method: http.MethodPost, target: "/api/images/new", body: test.body})
			readBody(t, response)
			if response.StatusCode != test.wantStatus {
				t.Errorf("POST /api/images/new %s = %d, want %d", test.body, response.StatusCode, test.wantStatus)
			}
			changed := server.commands.changed()
			if test.wantCall == "" && len(changed) > 0 || test.wantCall != "" && !slices.Equal(changed, []string{test.wantCall}) {
				t.Errorf("POST /api/images/new %s changed %v, want %q", test.body, changed, test.wantCall)
			}
		})
	}
}

// TestFolderAndNameChecksOnlyRead: the folder check takes a whole path,
// and both checks answer what Commands says, changing nothing.
func TestFolderAndNameChecksOnlyRead(t *testing.T) {
	server := newTestServer(t, &fakeCommands{})
	response := server.do(t, request{method: http.MethodGet, target: "/api/images/folder?dir=images%2Flab"})
	readBody(t, response)
	if response.StatusCode != http.StatusBadRequest || slices.Contains(server.commands.called(), "CheckFolder") {
		t.Errorf("checking a relative folder = %d, want 400 and no check", response.StatusCode)
	}
	response = server.do(t, request{method: http.MethodGet, target: "/api/images/folder?dir=" + url.QueryEscape(knownDir)})
	var folder FolderCheck
	if err := json.Unmarshal([]byte(readBody(t, response)), &folder); err != nil || !folder.Usable || folder.Folder != knownDir {
		t.Errorf("checking %s = %+v, %v; want it usable", knownDir, folder, err)
	}
	response = server.do(t, request{method: http.MethodGet, target: "/api/import/name?name=taken"})
	var name NameCheck
	if err := json.Unmarshal([]byte(readBody(t, response)), &name); err != nil || name.Free || name.Name != "taken" {
		t.Errorf("checking the name taken = %+v, %v; want it not free", name, err)
	}
	if changed := server.commands.changed(); len(changed) > 0 {
		t.Errorf("the checks changed %v", changed)
	}
}

// TestStoreCertificateAsksOnlyForTheHostThatFailed: the store is asked
// about the host the last job failed on, and about no host while none has;
// a certificate it did not offer is not saved.
func TestStoreCertificateAsksOnlyForTheHostThatFailed(t *testing.T) {
	commands := &fakeCommands{jobOutcome: Outcome{Failure: &Failure{Kind: FailureCertificate, ExitCode: 2, Message: "x509", Host: "archive.ubuntu.com:443"}}}
	server := newTestServer(t, commands)
	response := server.do(t, request{method: http.MethodGet, target: "/api/certificates/store?host=evil.example:443"})
	readBody(t, response)
	if response.StatusCode != http.StatusNotFound {
		t.Errorf("the store before any failure = %d, want 404", response.StatusCode)
	}
	readBody(t, server.do(t, request{method: http.MethodPost, target: "/api/jobs/vendor", body: `{"dir":` + knownDirJSON + `}`}))
	waitForJob(t, server)
	response = server.do(t, request{method: http.MethodGet, target: "/api/certificates/store?host=evil.example:443"})
	var offer StoreCertificate
	if err := json.Unmarshal([]byte(readBody(t, response)), &offer); err != nil || !offer.Found || offer.Host != "archive.ubuntu.com:443" {
		t.Errorf("the store after the failure = %+v, %v; want the failed host's offer", offer, err)
	}
	if !slices.Contains(commands.called(), "StoreCertificate archive.ubuntu.com:443") {
		t.Errorf("calls %v, want the store asked about the failed host alone", commands.called())
	}
	for body, want := range map[string]int{`{"sha256":"ab12"}`: http.StatusOK, `{"sha256":"ffff"}`: http.StatusUnprocessableEntity} {
		response := server.do(t, request{method: http.MethodPost, target: "/api/certificates/store/save", body: body})
		readBody(t, response)
		if response.StatusCode != want {
			t.Errorf("saving %s = %d, want %d", body, response.StatusCode, want)
		}
	}
}
