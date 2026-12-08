package gui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"

	"frostroot/internal/form"
)

// The folds of the form. The questions a new image needs in five seconds
// are shown; the rest, which have good answers already, are folded under a
// summary of them. A field the layout does not name goes in FoldMore, so
// that a new question shows up without a change here.
const (
	FoldShown   = ""
	FoldVersion = "Version"
	FoldSystem  = "System"
	FoldSources = "Extra software sources"
	FoldNetwork = "Network"
	FoldMore    = "More"
)

// layout is the fold of each field the GUI places, by its key.
var layout = map[string]string{
	form.KeyImageName:      FoldShown,
	form.KeyUserName:       FoldShown,
	form.KeyPackages:       FoldShown,
	form.KeyOtherPackages:  FoldShown,
	form.KeyPythonPackages: FoldShown,
	form.KeyDistro:         FoldVersion,
	form.KeyRelease:        FoldVersion,
	form.KeyTarget:         FoldVersion,
	form.KeySudo:           FoldSystem,
	form.KeyTimezone:       FoldSystem,
	form.KeyLocale:         FoldSystem,
	form.KeySystemd:        FoldSystem,
	form.KeyDiskSize:       FoldSystem,
	form.KeySources:        FoldSources,
	form.KeyPPAs:           FoldSources,
	form.KeyCertificates:   FoldNetwork,
}

// foldOf returns where the page puts the field with key.
func foldOf(key string) string {
	if fold, placed := layout[key]; placed {
		return fold
	}
	return FoldMore
}

// hiddenAnswers are the answers no question asks that a page may still
// send: the mirror the recipe names, which a page offers after the archive
// could not be reached.
var hiddenAnswers = []string{form.KeyArchiveURL}

// kindNames are the kinds of field as a page reads them.
var kindNames = map[form.Kind]string{
	form.KindInput:       "input",
	form.KindSelect:      "select",
	form.KindMultiSelect: "multi-select",
	form.KindConfirm:     "confirm",
	form.KindNote:        "note",
	form.KindSearch:      "search",
}

// fieldJSON is a form.Field as a page reads it: what it asks, how, of
// which family and target, and where the page puts it. What checks an
// answer stays on the server.
type fieldJSON struct {
	Key         string       `json:"key"`
	Page        string       `json:"page"`
	Families    []string     `json:"families,omitempty"`
	Targets     []string     `json:"targets,omitempty"`
	Title       string       `json:"title"`
	Description string       `json:"description,omitempty"`
	Kind        string       `json:"kind"`
	Options     []optionJSON `json:"options,omitempty"`
	Filterable  bool         `json:"filterable,omitempty"`
	Placeholder string       `json:"placeholder,omitempty"`
	Fold        string       `json:"fold"`
}

// optionJSON is a form.Option.
type optionJSON struct {
	Value       string `json:"value"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// formJSON is what GET /api/form answers.
type formJSON struct {
	Fields []fieldJSON `json:"fields"`
	// Values are the answers by key: strings, booleans and lists of
	// strings. Only what a page may send back is here.
	Values map[string]any `json:"values"`
	// Folds are the folds, in the order a page shows them.
	Folds []string `json:"folds"`
}

// toFieldJSON returns field as a page reads it.
func toFieldJSON(field form.Field) fieldJSON {
	shown := fieldJSON{
		Key:         field.Key,
		Page:        field.Page,
		Targets:     field.Targets,
		Title:       field.Title,
		Description: field.Description,
		Kind:        kindNames[field.Kind],
		Filterable:  field.Filterable,
		Placeholder: field.Placeholder,
		Fold:        foldOf(field.Key),
	}
	for _, family := range field.Families {
		shown.Families = append(shown.Families, string(family))
	}
	for _, option := range field.Options {
		shown.Options = append(shown.Options, optionJSON{Value: option.Value, Label: option.DisplayLabel(), Description: option.Description})
	}
	return shown
}

// answerKinds returns the kind of answer each key takes: its field's, and
// a hidden answer's, which is text.
func answerKinds(fields []form.Field) map[string]form.Kind {
	kinds := map[string]form.Kind{}
	for _, field := range fields {
		if field.Kind != form.KindNote {
			kinds[field.Key] = field.Kind
		}
	}
	for _, key := range hiddenAnswers {
		kinds[key] = form.KindInput
	}
	return kinds
}

// shownValues returns the answers a page may see and send back: those of
// the questions and the hidden answers, and none of what the form carries
// for itself, such as the recipe's sources as they were.
func shownValues(fields []form.Field, values form.Values) map[string]any {
	shown := map[string]any{}
	for key := range answerKinds(fields) {
		if value, present := values[key]; present {
			shown[key] = value
		}
	}
	return shown
}

// decodeAnswers reads answers a page sent, each as its field's kind takes
// it. A key no question has, or an answer of the wrong kind, is refused:
// what the form carries for itself is the server's, never the page's.
func decodeAnswers(raw map[string]json.RawMessage, fields []form.Field) (form.Values, error) {
	kinds := answerKinds(fields)
	answers := form.Values{}
	for key, value := range raw {
		kind, known := kinds[key]
		if !known {
			return nil, fmt.Errorf("%q is no answer the form takes", key)
		}
		var err error
		switch kind {
		case form.KindMultiSelect:
			var list []string
			err = json.Unmarshal(value, &list)
			if list == nil {
				list = []string{}
			}
			answers[key] = list
		case form.KindConfirm:
			var answer bool
			err = json.Unmarshal(value, &answer)
			answers[key] = answer
		default:
			var text string
			err = json.Unmarshal(value, &text)
			answers[key] = text
		}
		if err != nil || string(value) == "null" {
			return nil, fmt.Errorf("the answer to %q is not of its kind", key)
		}
	}
	return answers, nil
}

// readAnswers decodes a request that carries a dir and answers, and
// answers the refusal itself: ok is false once it has. A dir must be an
// image the GUI knows; "" is a new image, when newAllowed.
func (s *Server) readAnswers(w http.ResponseWriter, r *http.Request, newAllowed bool) (dir string, answers form.Values, ok bool) {
	var request struct {
		Dir     string                     `json:"dir"`
		Answers map[string]json.RawMessage `json:"answers"`
	}
	if err := readJSON(w, r, &request); err != nil {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return "", nil, false
	}
	if request.Dir != "" || !newAllowed {
		if _, known := s.knownImage(request.Dir); !known {
			s.writeError(w, http.StatusNotFound, "no image the GUI knows is in that folder")
			return "", nil, false
		}
	}
	questions, err := s.options.Commands.Form(request.Dir)
	if err != nil {
		s.writeError(w, http.StatusUnprocessableEntity, err.Error())
		return "", nil, false
	}
	answers, err = decodeAnswers(request.Answers, questions.Fields)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return "", nil, false
	}
	return request.Dir, answers, true
}

// formFields answers GET /api/form: the questions, every family's and
// every target's, with where the page puts each, and the answers they
// start from: the image's, or a new image's without dir.
func (s *Server) formFields(w http.ResponseWriter, r *http.Request) {
	dir := r.URL.Query().Get("dir")
	if dir != "" {
		if _, known := s.knownImage(dir); !known {
			s.writeError(w, http.StatusNotFound, "no image the GUI knows is in that folder")
			return
		}
	}
	questions, err := s.options.Commands.Form(dir)
	if err != nil {
		s.writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	answer := formJSON{
		Fields: []fieldJSON{},
		Values: shownValues(questions.Fields, questions.Values),
		Folds:  []string{FoldShown, FoldVersion, FoldSystem, FoldSources, FoldNetwork, FoldMore},
	}
	for _, field := range questions.Fields {
		answer.Fields = append(answer.Fields, toFieldJSON(field))
	}
	s.writeJSON(w, http.StatusOK, answer)
}

// checkAnswers answers POST /api/form/check: what keeps the answers from
// being written, and what the recipe would say. It writes nothing.
func (s *Server) checkAnswers(w http.ResponseWriter, r *http.Request) {
	dir, answers, ok := s.readAnswers(w, r, true)
	if !ok {
		return
	}
	check, err := s.options.Commands.CheckAnswers(dir, answers)
	if err != nil {
		s.writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if check.Problems == nil {
		check.Problems = []string{}
	}
	s.writeJSON(w, http.StatusOK, check)
}

// newImage answers POST /api/images/new: a new image folder, named after
// the image under the data directory, or the folder the picker chose, with
// the recipe the answers make.
func (s *Server) newImage(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Answers map[string]json.RawMessage `json:"answers"`
		// Folder is the folder chosen for the image, "" for the default.
		Folder string `json:"folder"`
	}
	if err := readJSON(w, r, &request); err != nil {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if request.Folder != "" && !filepath.IsAbs(request.Folder) {
		s.writeError(w, http.StatusBadRequest, "the folder is not an absolute path")
		return
	}
	questions, err := s.options.Commands.Form("")
	if err != nil {
		s.writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	answers, err := decodeAnswers(request.Answers, questions.Fields)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if request.Folder == "" {
		s.writeAnswers(w, r, "", answers)
		return
	}
	written, err := s.options.Commands.WriteNewImage(r.Context(), filepath.Clean(request.Folder), answers)
	s.answerWritten(w, written, err)
}

// answerWritten answers with what a write did, or why it could not.
func (s *Server) answerWritten(w http.ResponseWriter, written Written, err error) {
	if err != nil {
		s.writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	status := http.StatusOK
	if !written.Wrote {
		status = http.StatusUnprocessableEntity
	}
	s.writeJSON(w, status, written)
}

// writeImage answers POST /api/images/write: the recipe of an image the
// GUI knows, rewritten from the answers, as edit does.
func (s *Server) writeImage(w http.ResponseWriter, r *http.Request) {
	dir, answers, ok := s.readAnswers(w, r, false)
	if !ok {
		return
	}
	s.writeAnswers(w, r, dir, answers)
}

// writeAnswers writes the recipe and answers with what was written. A job
// does not hold the recipe up: init and edit write while a build of
// another image runs, and build holds its own recipe directory.
func (s *Server) writeAnswers(w http.ResponseWriter, r *http.Request, dir string, answers form.Values) {
	written, err := s.options.Commands.WriteAnswers(r.Context(), dir, answers)
	s.answerWritten(w, written, err)
}

// defaultSearchLimit and maxSearchLimit bound how many matches a search
// returns.
const (
	defaultSearchLimit = 50
	maxSearchLimit     = 500
)

// search answers POST /api/search: names from the index a search field
// searches, which the answers so far choose. It is a POST for the answers
// it carries, and changes nothing.
func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Dir     string                     `json:"dir"`
		Answers map[string]json.RawMessage `json:"answers"`
		Field   string                     `json:"field"`
		Query   string                     `json:"query"`
		Section string                     `json:"section"`
		Limit   int                        `json:"limit"`
	}
	if err := readJSON(w, r, &request); err != nil {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if request.Dir != "" {
		if _, known := s.knownImage(request.Dir); !known {
			s.writeError(w, http.StatusNotFound, "no image the GUI knows is in that folder")
			return
		}
	}
	questions, err := s.options.Commands.Form(request.Dir)
	if err != nil {
		s.writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if !slices.ContainsFunc(questions.Fields, func(field form.Field) bool {
		return field.Key == request.Field && field.Kind == form.KindSearch
	}) {
		s.writeError(w, http.StatusBadRequest, fmt.Sprintf("%q is no search field", request.Field))
		return
	}
	answers, err := decodeAnswers(request.Answers, questions.Fields)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	limit := request.Limit
	if limit <= 0 {
		limit = defaultSearchLimit
	}
	limit = min(limit, maxSearchLimit)
	found, err := s.options.Commands.Search(r.Context(), SearchRequest{
		Dir: request.Dir, Answers: answers, Field: request.Field,
		Query: request.Query, Section: request.Section, Limit: limit,
	})
	if err != nil {
		// No index is no failure of the form's: the field goes on as a list
		// of typed names.
		s.writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if found.Matches == nil {
		found.Matches = []Match{}
	}
	s.writeJSON(w, http.StatusOK, found)
}
