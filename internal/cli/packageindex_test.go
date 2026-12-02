package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"frostroot/internal/distro"
	"frostroot/internal/form"
	"frostroot/internal/index"
	"frostroot/internal/index/indextest"
	"frostroot/internal/recipe"
	"frostroot/internal/tui"
)

// TestMain keeps every test of the package away from the cache of whoever
// runs it: the plain form reads a cached package index when there is one,
// and a developer who has run frostroot init has one.
func TestMain(m *testing.M) {
	cacheHome, err := os.MkdirTemp("", "frostroot-cli-test-cache-")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("XDG_CACHE_HOME", cacheHome); err != nil {
		panic(err)
	}
	exitCode := m.Run()
	_ = os.RemoveAll(cacheHome)
	os.Exit(exitCode)
}

var noblePackages = []indextest.Package{
	{Name: "ninja-build", Version: "1.11.1-2", Section: "universe/devel", Description: "small build system closest in spirit to Make"},
	{Name: "jq", Version: "1.7.1-3build1", Section: "utils", Description: "lightweight and flexible command-line JSON processor"},
	{Name: "valgrind", Version: "1:3.22.0-0ubuntu3", Section: "devel", Description: "instrumentation framework for building dynamic analysis tools"},
}

// environmentWith is an App.Getenv over a map.
func environmentWith(variables map[string]string) func(string) string {
	return func(name string) string { return variables[name] }
}

// runPlainInit runs init --plain with a cache home of the test's own.
func runPlainInit(t *testing.T, cacheHome string, answers []string, args ...string) (exitCode int, stdout, stderr string, recipeDir string) {
	t.Helper()
	recipeDir = t.TempDir()
	var stdoutBuffer, stderrBuffer bytes.Buffer
	app := App{
		Stdout: &stdoutBuffer, Stderr: &stderrBuffer, RecipeDir: recipeDir, ReadFile: noHostFile,
		Prompt: &scriptedPrompt{answers: answers},
		Getenv: environmentWith(map[string]string{"XDG_CACHE_HOME": cacheHome}),
	}
	exitCode = app.Run(append([]string{"init", "--plain"}, args...))
	return exitCode, stdoutBuffer.String(), stderrBuffer.String(), recipeDir
}

func TestPlainInitWarnsFromACachedIndexAndNeverFetches(t *testing.T) {
	archive := indextest.Serve(t, "noble", noblePackages)
	cacheHome := t.TempDir()
	answers := answersWith(map[int]string{answerRelease: "24.04", answerOtherPackages: "jq ninja-buld docker-ce"})

	// Nothing cached: nothing is known, nothing is said, nothing is fetched.
	exitCode, stdout, stderr, _ := runPlainInit(t, cacheHome, answers, "--mirror", archive.URL)
	if exitCode != exitSuccess || strings.Contains(stdout, "Not in Ubuntu's") {
		t.Fatalf("without a cache: exit %d\nstdout: %s\nstderr: %s", exitCode, stdout, stderr)
	}
	if archive.Requests() != 0 {
		t.Fatalf("--plain made %d requests; it never fetches", archive.Requests())
	}

	// The full-screen form would have fetched; stand in for it.
	release, err := distro.Lookup("24.04", distro.SupportedArch)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := index.Open(context.Background(), index.Options{Release: release, Mirror: archive.URL, CacheDir: index.CacheDir(environmentWith(map[string]string{"XDG_CACHE_HOME": cacheHome}))}); err != nil {
		t.Fatal(err)
	}
	fetchRequests := archive.Requests()

	exitCode, stdout, stderr, recipeDir := runPlainInit(t, cacheHome, answers, "--mirror", archive.URL)
	if exitCode != exitSuccess {
		t.Fatalf("exit %d\nstdout: %s\nstderr: %s", exitCode, stdout, stderr)
	}
	for _, wantText := range []string{"Not in Ubuntu's noble archive:", "ninja-buld  nearest: ninja-build", "  docker-ce\n", "no other source", "Wrote frostroot.toml."} {
		if !strings.Contains(stdout, wantText) {
			t.Errorf("stdout lacks %q:\n%s", wantText, stdout)
		}
	}
	warningStart, heading := strings.Index(stdout, "Not in Ubuntu's"), strings.Index(stdout, "This is what frostroot.toml will say:")
	if warningStart < 0 || heading < 0 || warningStart > heading {
		t.Fatalf("the warning belongs between the summary and the recipe:\n%s", stdout)
	}
	if warning := stdout[warningStart:heading]; strings.Contains(warning, "jq") {
		t.Errorf("jq is in the archive and should not be warned about:\n%s", warning)
	}
	if archive.Requests() != fetchRequests {
		t.Errorf("--plain made %d requests with a cache present", archive.Requests()-fetchRequests)
	}
	// A warning, never a refusal.
	if got := loadWrittenRecipe(t, recipeDir).Packages.Include; !slices.Equal(got, []string{"jq", "ninja-buld", "docker-ce"}) {
		t.Errorf("packages = %v", got)
	}

	// With a source chosen the warning allows for it, and says why: --plain
	// fetches nothing, so Docker's repository was never read and may well
	// hold the name the archive lacks.
	withSource := answersWith(map[int]string{answerRelease: "24.04", answerOtherPackages: "docker-ce", answerSources: "docker"})
	_, stdout, _, _ = runPlainInit(t, cacheHome, withSource, "--mirror", archive.URL)
	if !strings.Contains(stdout, "docker could not be read, so it may provide them") {
		t.Errorf("stdout should allow for the docker source, and name it:\n%s", stdout)
	}
}

func TestIndexFlagsAreCheckedBeforeTheForm(t *testing.T) {
	notCertificates := filepath.Join(t.TempDir(), "bundle.pem")
	if err := os.WriteFile(notCertificates, []byte("not a certificate\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prompt := &scriptedPrompt{}
	var stderr bytes.Buffer
	app := App{Stdout: &bytes.Buffer{}, Stderr: &stderr, RecipeDir: t.TempDir(), Prompt: prompt, ReadFile: noHostFile}
	if exitCode := app.Run([]string{"init", "--plain", "--ca-bundle", notCertificates}); exitCode != exitUserError {
		t.Errorf("exit code = %d, want a user error", exitCode)
	}
	if !strings.Contains(stderr.String(), "--ca-bundle") || len(prompt.questionsAsked) != 0 {
		t.Errorf("stderr %q, %d questions asked; want the flag named and no question", stderr.String(), len(prompt.questionsAsked))
	}
	for _, command := range []string{"init", "edit", "capture"} {
		var usage bytes.Buffer
		app := App{Stdout: &bytes.Buffer{}, Stderr: &usage, RecipeDir: t.TempDir(), ReadFile: noHostFile}
		if exitCode := app.Run([]string{command, "--help"}); exitCode != exitSuccess {
			t.Errorf("%s --help: exit %d", command, exitCode)
		}
		for _, wantText := range []string{"-mirror", "-ca-bundle", "-insecure", "-refresh-index", "only suggest names", "--plain never", "where to check it", "--python-index to the same rule", "no credentials"} {
			if !strings.Contains(usage.String(), wantText) {
				t.Errorf("%s --help lacks %q:\n%s", command, wantText, usage.String())
			}
		}
	}
}

func TestPackageIndexesOpenEachReleaseOnce(t *testing.T) {
	archive := indextest.Serve(t, "noble", noblePackages)
	app := (&App{Getenv: environmentWith(map[string]string{"XDG_CACHE_HOME": t.TempDir()})}).withDefaults()
	indexes, ok := app.packageIndexes(&indexFlags{mirror: archive.URL, refresh: true})
	if !ok {
		t.Fatal("packageIndexes refused plain flags")
	}
	var offlineCalls []bool
	realOpen := indexes.open
	indexes.open = func(ctx context.Context, options index.Options) (*index.Index, error) {
		offlineCalls = append(offlineCalls, options.Offline)
		if options.Offline && options.Refresh {
			t.Error("an offline open must not ask for a refresh")
		}
		return realOpen(ctx, options)
	}

	if known := indexes.Known(form.IndexRequest{Release: "24.04"}); known != nil {
		t.Errorf("Known before anything is fetched or cached = %v, want nil", known)
	}
	opened, err := indexes.Open(context.Background(), form.IndexRequest{Release: "24.04"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	matches, total := opened.Search("ninja", "", 10)
	if total != 1 || matches[0] != (form.Match{Name: "ninja-build", Version: "1.11.1-2", Component: "main", Section: "devel", Description: "small build system closest in spirit to Make"}) {
		t.Errorf("Search = %+v of %d", matches, total)
	}
	if sections := opened.SectionsMatching(""); len(sections) != 2 || sections[0] != (form.SectionCount{Name: "devel", Count: 2}) {
		t.Errorf("SectionsMatching = %+v", sections)
	}
	if !opened.Has("jq") || opened.Has("ninja-buld") || !slices.Equal(opened.Nearest("ninja-buld", 3), []string{"ninja-build"}) {
		t.Error("Has and Nearest should answer from the index")
	}
	if !strings.HasPrefix(opened.Describe(), "noble · 3 packages") {
		t.Errorf("Describe = %q", opened.Describe())
	}
	// The summary asks again, and so may the picker: no second opening.
	if indexes.Known(form.IndexRequest{Release: "24.04"}) == nil {
		t.Error("Known after Open should be the opened index")
	}
	if _, err := indexes.Open(context.Background(), form.IndexRequest{Release: "24.04"}, nil); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(offlineCalls, []bool{true, false}) {
		t.Errorf("opens (offline?) = %v, want the first Known and the one Open", offlineCalls)
	}

	if _, err := indexes.Open(context.Background(), form.IndexRequest{Release: "99.04"}, nil); !errors.Is(err, distro.ErrUnknownRelease) {
		t.Errorf("an unknown release: err = %v", err)
	}
	var none *packageIndexes
	if none.Known(form.IndexRequest{Release: "24.04"}) != nil {
		t.Error("no indexes, nothing known")
	}
}

// fedora44Packages stand in for Fedora 44's own repository.
var fedora44Packages = []indextest.Package{
	{Name: "ninja-build", Version: "1.13.2-2.fc44", Description: "Small build system with a focus on speed"},
	{Name: "NetworkManager-tui", Version: "1.54.0-1.fc44", Description: "NetworkManager curses-based UI"},
	{Name: "git", Version: "2.55.0-1.fc44", Description: "Fast Version Control System"},
}

// TestPackageIndexesOpenFedorasRepositories: a Fedora recipe's picker
// searches the release's own repositories, once, and never the archive
// --mirror names, which is Ubuntu's.
func TestPackageIndexesOpenFedorasRepositories(t *testing.T) {
	mirror := indextest.ServeFedora(t, "44", fedora44Packages)
	archive := indextest.Serve(t, "noble", noblePackages)
	app := (&App{Getenv: environmentWith(map[string]string{"XDG_CACHE_HOME": t.TempDir()})}).withDefaults()
	indexes, ok := app.packageIndexes(&indexFlags{mirror: archive.URL})
	if !ok {
		t.Fatal("packageIndexes refused plain flags")
	}
	var asked []string // the release and base URL of each opening
	indexes.openFedora = func(ctx context.Context, options index.Options, release distro.FedoraRelease) (*index.Index, error) {
		asked = append(asked, release.Version+" "+release.Repositories[0].BaseURL)
		// The table's release, on the test's server.
		return index.OpenFedora(ctx, options, mirror.Release())
	}

	request := form.IndexRequest{Family: distro.Fedora, Release: "44"}
	if known := indexes.Known(request); known != nil {
		t.Errorf("Known before anything is fetched or cached = %v, want nil", known)
	}
	opened, err := indexes.Open(context.Background(), request, nil)
	if err != nil {
		t.Fatal(err)
	}
	if matches, total := opened.Search("ninja", "", 10); total != 1 || matches[0] != (form.Match{Name: "ninja-build", Version: "1.13.2-2.fc44", Description: "Small build system with a focus on speed"}) {
		t.Errorf("Search = %+v of %d", matches, total)
	}
	if !opened.Has("NetworkManager-tui") || !strings.HasPrefix(opened.Describe(), "Fedora 44 · 3 packages") {
		t.Errorf("Has and Describe should answer from Fedora's index: %q", opened.Describe())
	}
	if indexes.Known(request) == nil {
		t.Error("Known after Open should be the opened index")
	}
	if _, err := indexes.Open(context.Background(), request, nil); err != nil {
		t.Fatal(err)
	}
	// The second Known and the second Open found what the first Open
	// opened, and the release asked for is the table's.
	release, err := distro.LookupFedora("44", distro.SupportedArch)
	if err != nil {
		t.Fatal(err)
	}
	table := "44 " + release.Repositories[0].BaseURL
	if !slices.Equal(asked, []string{table, table}) {
		t.Errorf("Fedora was opened as %q, want %q for the first Known and the one Open", asked, []string{table, table})
	}
	if archive.Requests() != 0 {
		t.Errorf("--mirror names an Ubuntu archive; it was asked %d times for a Fedora index", archive.Requests())
	}
	if _, err := indexes.Open(context.Background(), form.IndexRequest{Family: distro.Fedora, Release: "43"}, nil); !errors.Is(err, distro.ErrUnknownFedoraRelease) {
		t.Errorf("an unknown release: err = %v", err)
	}
}

var pypiProjects = []string{"requests", "requests-oauthlib", "numpy", "Flask-SQLAlchemy", "pytest"}

func TestPlainInitWarnsAboutPythonNamesFromACachedIndex(t *testing.T) {
	pypi := indextest.ServePyPI(t, pypiProjects, map[string]string{"requests": "Python HTTP for Humans."})
	cacheHome := t.TempDir()
	answers := answersWith(map[int]string{
		answerRelease:        "24.04",
		answerPythonPackages: "requests reqeusts Flask_SQLAlchemy kubernetes",
	})

	// Nothing cached: --plain says nothing and fetches nothing.
	exitCode, stdout, stderr, _ := runPlainInit(t, cacheHome, answers, "--python-index", pypi.URL)
	if exitCode != exitSuccess || strings.Contains(stdout, "Not on PyPI") {
		t.Fatalf("without a cache: exit %d\nstdout: %s\nstderr: %s", exitCode, stdout, stderr)
	}
	if pypi.Requests() != 0 {
		t.Fatalf("--plain made %d requests; it never fetches", pypi.Requests())
	}

	// The full-screen form would have fetched; stand in for it.
	if _, err := index.OpenPyPI(context.Background(), index.Options{
		Mirror:   pypi.URL,
		CacheDir: index.CacheDir(environmentWith(map[string]string{"XDG_CACHE_HOME": cacheHome})),
	}); err != nil {
		t.Fatal(err)
	}
	fetchRequests := pypi.Requests()

	exitCode, stdout, stderr, recipeDir := runPlainInit(t, cacheHome, answers, "--python-index", pypi.URL)
	if exitCode != exitSuccess {
		t.Fatalf("exit %d\nstdout: %s\nstderr: %s", exitCode, stdout, stderr)
	}
	// The names are padded to the widest, so the suggestions line up.
	for _, wantText := range []string{"Not on PyPI:", "  reqeusts    nearest: requests\n", "  kubernetes\n", "pip cannot resolve them"} {
		if !strings.Contains(stdout, wantText) {
			t.Errorf("stdout lacks %q:\n%s", wantText, stdout)
		}
	}
	// Flask_SQLAlchemy is Flask-SQLAlchemy under PEP 503 and must not be
	// reported missing; requests is simply there.
	// Only the warning block: the recipe below it names every package, the
	// misspelled ones included.
	_, warning, hasWarning := strings.Cut(stdout, "Not on PyPI:")
	warning, _, _ = strings.Cut(warning, "index of your own.")
	if !hasWarning {
		t.Fatalf("no warning at all:\n%s", stdout)
	}
	for _, unwanted := range []string{"Flask_SQLAlchemy", "  requests\n"} {
		if strings.Contains(warning, unwanted) {
			t.Errorf("the warning should not name %q:\n%s", unwanted, warning)
		}
	}
	if pypi.Requests() != fetchRequests {
		t.Errorf("--plain made %d requests with a cache present", pypi.Requests()-fetchRequests)
	}
	// A warning, never a refusal.
	if got := loadWrittenRecipe(t, recipeDir).PythonPackages(); !slices.Equal(got, []string{"requests", "reqeusts", "Flask_SQLAlchemy", "kubernetes"}) {
		t.Errorf("python packages = %v", got)
	}
}

// TestPythonIndexForKeepsARecipesOwnIndex: the form looked names up on
// pypi.org unless --python-index said otherwise, even when the recipe it
// was editing resolves from an index of its own, telling PyPI what that
// index holds. The flag still decides when given.
func TestPythonIndexForKeepsARecipesOwnIndex(t *testing.T) {
	own := "https://nexus.corp.example/repository/pypi/simple"
	withIndex := recipe.Recipe{Python: &recipe.Python{Include: []string{"corp-billing-client"}, IndexURL: own}}
	for name, test := range map[string]struct {
		flag        string
		imageRecipe recipe.Recipe
		want        string
	}{
		"the recipe's own index":            {imageRecipe: withIndex, want: own},
		"the flag over the recipe's":        {flag: "https://other.example/simple", imageRecipe: withIndex, want: "https://other.example/simple"},
		"no index anywhere is PyPI's":       {imageRecipe: recipe.Recipe{}, want: ""},
		"a flag and a recipe with no index": {flag: "https://other.example/simple", want: "https://other.example/simple"},
	} {
		if got := pythonIndexFor(test.flag, test.imageRecipe); got != test.want {
			t.Errorf("%s: pythonIndexFor = %q, want %q", name, got, test.want)
		}
	}
	// And the summaries of a form opened that way ask that index, not
	// pypi.org.
	app := (&App{Getenv: environmentWith(map[string]string{"XDG_CACHE_HOME": t.TempDir()})}).withDefaults()
	indexes, ok := app.packageIndexes(&indexFlags{pythonIndex: pythonIndexFor("", withIndex)})
	if !ok {
		t.Fatal("packageIndexes refused plain flags")
	}
	if indexes.pypiOptions.Mirror != own {
		t.Errorf("PyPI options name %q, want the recipe's own index", indexes.pypiOptions.Mirror)
	}
}

// redirectTransport sends every request to host over plain http, keeping
// the path: an https index address that the test serves itself.
type redirectTransport struct{ host string }

func (r redirectTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	redirected := request.Clone(request.Context())
	redirected.URL.Scheme, redirected.URL.Host = "http", r.host
	return http.DefaultTransport.RoundTrip(redirected)
}

// TestEditChecksPythonNamesAgainstTheRecipesOwnIndex: edit opens the index
// the recipe resolves from, not PyPI's, when no flag says otherwise. Here
// that index is cached under its own address, as the full-screen form
// would have fetched it, and --plain, which only reads caches, checks the
// recipe's names against it: pandas and jupyterlab are not in it.
func TestEditChecksPythonNamesAgainstTheRecipesOwnIndex(t *testing.T) {
	private := indextest.ServePyPI(t, pypiProjects, nil)
	own := "https://nexus.corp.example/repository/pypi/simple"
	cacheHome := t.TempDir()
	if _, err := index.OpenPyPI(context.Background(), index.Options{
		Mirror:   own,
		Client:   &http.Client{Transport: redirectTransport{host: strings.TrimPrefix(private.URL, "http://")}},
		CacheDir: index.CacheDir(environmentWith(map[string]string{"XDG_CACHE_HOME": cacheHome})),
	}); err != nil {
		t.Fatal(err)
	}
	recipeDir := newRecipeDir(t, "python.toml")
	imageRecipe := loadWrittenRecipe(t, recipeDir)
	imageRecipe.Python.IndexURL = own
	text, err := renderRecipe(imageRecipe)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(recipeDir, "frostroot.toml"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	app := App{
		Stdout: &stdout, Stderr: &stderr, RecipeDir: recipeDir, ReadFile: noHostFile,
		Prompt: &scriptedPrompt{}, Getenv: environmentWith(map[string]string{"XDG_CACHE_HOME": cacheHome}),
	}
	if exitCode := app.Run([]string{"edit", "--plain"}); exitCode != exitSuccess {
		t.Fatalf("exit %d\nstdout: %s\nstderr: %s", exitCode, stdout.String(), stderr.String())
	}
	_, warning, warned := strings.Cut(stdout.String(), "Not on PyPI:")
	if !warned || !strings.Contains(warning, "pandas") || !strings.Contains(warning, "jupyterlab") {
		t.Errorf("edit did not check the names against the recipe's own index:\n%s", stdout.String())
	}
}

func TestPackageIndexesOpenPyPIOnceAndSummarizeOnDemand(t *testing.T) {
	pypi := indextest.ServePyPI(t, pypiProjects, map[string]string{"requests": "Python HTTP for Humans."})
	app := (&App{Getenv: environmentWith(map[string]string{"XDG_CACHE_HOME": t.TempDir()})}).withDefaults()
	indexes, ok := app.packageIndexes(&indexFlags{pythonIndex: pypi.URL})
	if !ok {
		t.Fatal("packageIndexes refused plain flags")
	}
	if known := indexes.KnownPython(); known != nil {
		t.Errorf("KnownPython before anything is fetched = %v, want nil", known)
	}
	opened, err := indexes.OpenPython(context.Background(), form.IndexRequest{Release: "24.04"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	matches, total := opened.Search("requests", "", 10)
	if total != 2 || matches[0].Name != "requests" {
		t.Errorf("Search = %+v of %d", matches, total)
	}
	if matches[0].Version != "" || matches[0].Section != "" {
		t.Errorf("PyPI publishes no version or section; got %+v", matches[0])
	}
	if sections := opened.SectionsMatching(""); sections != nil {
		t.Errorf("SectionsMatching = %v, want none", sections)
	}
	if !opened.Has("Flask_SQLAlchemy") || !slices.Equal(opened.Nearest("reqeusts", 3), []string{"requests"}) {
		t.Error("Has should normalize and Nearest should suggest")
	}
	if !strings.HasPrefix(opened.Describe(), "PyPI · 5 projects") {
		t.Errorf("Describe = %q", opened.Describe())
	}
	if indexes.KnownPython() == nil {
		t.Error("KnownPython after OpenPython should be the opened index")
	}

	// The summary is fetched only when asked for, and then remembered.
	summaries, hasSummaries := opened.(form.PackageSummaries)
	if !hasSummaries {
		t.Fatal("the PyPI index should offer summaries")
	}
	if _, known := summaries.Summary("requests"); known {
		t.Error("nothing is known before anything is asked")
	}
	summaries.FetchSummary(context.Background(), "requests")
	if summary, known := summaries.Summary("requests"); !known || summary != "Python HTTP for Humans." {
		t.Errorf("Summary = %q, %v", summary, known)
	}
	// A project PyPI has no summary for is remembered as having none.
	summaries.FetchSummary(context.Background(), "numpy")
	if summary, known := summaries.Summary("numpy"); !known || summary != "" {
		t.Errorf("Summary(numpy) = %q, %v; want a known-empty summary", summary, known)
	}
}

// dockerSource is what a recipe's [[sources]] entry for Docker resolves to.
func dockerSource(url string) recipe.Source {
	return recipe.Source{Name: "docker", URL: url, Components: []string{"main"}, Key: "keys/docker.asc"}
}

func TestPackageIndexesSearchTheSourcesTheRecipeAdds(t *testing.T) {
	archive := indextest.Serve(t, "noble", noblePackages)
	docker := indextest.Serve(t, "noble", []indextest.Package{
		{Name: "docker-ce", Version: "5:27.3.1-1~ubuntu.24.04~noble", Section: "admin", Description: "Docker: the open-source application container engine"},
	})
	app := (&App{Getenv: environmentWith(map[string]string{"XDG_CACHE_HOME": t.TempDir()})}).withDefaults()
	indexes, ok := app.packageIndexes(&indexFlags{mirror: archive.URL})
	if !ok {
		t.Fatal("packageIndexes refused plain flags")
	}
	request := form.IndexRequest{Release: "24.04", Sources: []recipe.Source{dockerSource(docker.URL)}}

	opened, err := indexes.Open(context.Background(), request, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The name that sent someone to a third-party source in the first place
	// is now a name the picker finds, with the repository it comes from.
	match, isThere := opened.Lookup("docker-ce")
	if !isThere || match.Origin != "docker" || match.Version != "5:27.3.1-1~ubuntu.24.04~noble" {
		t.Errorf("docker-ce = %+v, %v; want the source's package", match, isThere)
	}
	if !opened.Has("ninja-build") {
		t.Error("the release's own packages must still be there")
	}
	if matches, total := opened.Search("docker", "", 10); total != 1 || matches[0].Name != "docker-ce" {
		t.Errorf("Search = %+v of %d", matches, total)
	}
	if !strings.Contains(opened.Describe(), "noble + docker") {
		t.Errorf("Describe = %q, want both repositories named", opened.Describe())
	}

	// The same request again is the same index, and the archive is not
	// fetched a second time when only the sources change.
	requests := archive.Requests()
	if _, err := indexes.Open(context.Background(), request, nil); err != nil {
		t.Fatal(err)
	}
	withoutDocker := form.IndexRequest{Release: "24.04"}
	plain, err := indexes.Open(context.Background(), withoutDocker, nil)
	if err != nil {
		t.Fatal(err)
	}
	if plain.Has("docker-ce") {
		t.Error("a request naming no source must not answer with one")
	}
	if archive.Requests() != requests {
		t.Errorf("the archive was fetched again: %d requests, want %d", archive.Requests(), requests)
	}
}

func TestPackageIndexesSearchTheSourcesWhenTheArchiveCannotBeRead(t *testing.T) {
	// The rule runs both ways: a repository that cannot be read is left out
	// and named, and that includes Ubuntu's own archive. A recipe that adds
	// Docker can still be told what Docker has.
	docker := indextest.Serve(t, "noble", []indextest.Package{
		{Name: "docker-ce", Version: "5:27.3.1-1~ubuntu.24.04~noble", Section: "admin", Description: "Docker: the open-source application container engine"},
	})
	app := (&App{Getenv: environmentWith(map[string]string{"XDG_CACHE_HOME": t.TempDir()})}).withDefaults()
	indexes, ok := app.packageIndexes(&indexFlags{mirror: "http://127.0.0.1:1/ubuntu"})
	if !ok {
		t.Fatal("packageIndexes refused plain flags")
	}
	request := form.IndexRequest{Release: "24.04", Sources: []recipe.Source{dockerSource(docker.URL)}}
	opened, err := indexes.Open(context.Background(), request, nil)
	if err != nil {
		t.Fatalf("an unreadable archive must not take the sources with it: %v", err)
	}
	if !opened.Has("docker-ce") {
		t.Error("the source that could be read must still be searchable")
	}
	if !strings.Contains(opened.Describe(), "archive not reachable") {
		t.Errorf("Describe = %q, want the archive named as missing", opened.Describe())
	}
	repositories, isMerged := opened.(form.PackageRepositories)
	if !isMerged {
		t.Fatalf("the index cannot say what it searched: %T", opened)
	}
	searched, missing := repositories.Sources()
	if !slices.Contains(missing, "archive") || !slices.Contains(searched, "docker") {
		t.Errorf("Sources = %v, %v; want the archive missing and the source searched", searched, missing)
	}

	// With nothing at all to read there is no index, as before.
	bare, err := indexes.Open(context.Background(), form.IndexRequest{Release: "24.04"}, nil)
	if bare != nil || err == nil {
		t.Errorf("with no repository at all: %v, %v; want no index and the archive's error", bare, err)
	}
}

func TestPackageIndexesSurviveASourceThatCannotBeRead(t *testing.T) {
	archive := indextest.Serve(t, "noble", noblePackages)
	app := (&App{Getenv: environmentWith(map[string]string{"XDG_CACHE_HOME": t.TempDir()})}).withDefaults()
	indexes, ok := app.packageIndexes(&indexFlags{mirror: archive.URL})
	if !ok {
		t.Fatal("packageIndexes refused plain flags")
	}
	// A vendor being down is no reason for the picker to stop working: the
	// archive is searched, and the line above the results says what is
	// missing so a name absent for that reason does not read as a name that
	// does not exist.
	unreachable := recipe.Source{Name: "docker", URL: "http://127.0.0.1:1/linux/ubuntu", Key: "keys/docker.asc"}
	opened, err := indexes.Open(context.Background(), form.IndexRequest{Release: "24.04", Sources: []recipe.Source{unreachable}}, nil)
	if err != nil {
		t.Fatalf("a source that cannot be read must not fail the index: %v", err)
	}
	if !opened.Has("ninja-build") {
		t.Error("the archive must still be searchable")
	}
	if !strings.Contains(opened.Describe(), "docker not reachable") {
		t.Errorf("Describe = %q, want the source named as missing", opened.Describe())
	}

	// An answer missing a repository is not remembered as the answer: the
	// same question asked again tries the repository again, so a vendor that
	// was down for a moment is searched once it is back.
	docker := indextest.Serve(t, "noble", []indextest.Package{
		{Name: "docker-ce", Version: "5:27.3.1-1~ubuntu.24.04~noble", Section: "admin", Description: "Docker: the open-source application container engine"},
	})
	attempts := 0
	realOpenSource := indexes.openSource
	indexes.openSource = func(ctx context.Context, options index.Options, source index.Source) (*index.Index, error) {
		attempts++
		source.URL = docker.URL
		return realOpenSource(ctx, options, source)
	}
	recovered, err := indexes.Open(context.Background(), form.IndexRequest{Release: "24.04", Sources: []recipe.Source{unreachable}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if attempts != 1 || !recovered.Has("docker-ce") {
		t.Errorf("attempts = %d, docker-ce found = %v; want the source tried again and searched", attempts, recovered.Has("docker-ce"))
	}
}

// openIndexes returns this run's indexes for flags, with the caches under
// cacheHome, the way a command gets them.
func openIndexes(t *testing.T, cacheHome string, flags *indexFlags) *packageIndexes {
	t.Helper()
	app := (&App{Getenv: environmentWith(map[string]string{"XDG_CACHE_HOME": cacheHome})}).withDefaults()
	indexes, ok := app.packageIndexes(flags)
	if !ok {
		t.Fatal("packageIndexes refused plain flags")
	}
	return indexes
}

// failingTransport is a network that answers nothing.
type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("the vendor is down")
}

// TestPackageIndexesTryAgainASourceServedFromItsCache: index.Open returns
// no error for a repository it cannot reach when a cache of it exists; it
// returns the cache with the repository marked missing. get decided
// completeness from its own list of failures, and the source memo kept
// whatever opened without an error, so such an answer was remembered whole
// and the retry for a repository that was down never fired: the stale-cache
// path is the common one.
func TestPackageIndexesTryAgainASourceServedFromItsCache(t *testing.T) {
	archive := indextest.Serve(t, "noble", noblePackages)
	docker := indextest.Serve(t, "noble", []indextest.Package{
		{Name: "docker-ce", Version: "5:27.3.1-1~ubuntu.24.04~noble", Section: "admin", Description: "Docker: the open-source application container engine"},
	})
	cacheHome := t.TempDir()
	request := form.IndexRequest{Release: "24.04", Sources: []recipe.Source{{Name: "docker", URL: docker.URL, Key: "keys/docker.asc"}}}
	// A first run fills the caches.
	if _, err := openIndexes(t, cacheHome, &indexFlags{mirror: archive.URL}).Open(context.Background(), request, nil); err != nil {
		t.Fatal(err)
	}

	// The next run asks for fresh indexes and finds the vendor down: its
	// cache serves, and says so.
	indexes := openIndexes(t, cacheHome, &indexFlags{mirror: archive.URL, refresh: true})
	down, attempts := true, 0
	realOpenSource := indexes.openSource
	indexes.openSource = func(ctx context.Context, options index.Options, wanted index.Source) (*index.Index, error) {
		attempts++
		if down {
			options.Client = &http.Client{Transport: failingTransport{}}
		}
		return realOpenSource(ctx, options, wanted)
	}
	opened, err := indexes.Open(context.Background(), request, nil)
	if err != nil {
		t.Fatal(err)
	}
	if attempts != 1 || !opened.Has("docker-ce") || !strings.Contains(opened.Describe(), "docker not reachable") {
		t.Fatalf("attempts = %d, Describe = %q; want the cache searched and the vendor named as missing", attempts, opened.Describe())
	}

	// Asked again with the vendor back, the same run tries it again.
	down = false
	recovered, err := indexes.Open(context.Background(), request, nil)
	if err != nil {
		t.Fatal(err)
	}
	if attempts != 2 || strings.Contains(recovered.Describe(), "not reachable") {
		t.Errorf("attempts = %d, Describe = %q; want the source tried again and the answer whole", attempts, recovered.Describe())
	}
}

// TestPackageIndexesRefreshPyPIAfterAnOfflineLook: KnownPython reads the
// cache and never fetches, and it stored what it read in the one PyPI memo,
// so an OpenPython that followed got the cache back whatever --refresh-index
// asked, and PyPI was not fetched again for the rest of the run. The apt
// path keeps offline and fetched answers apart; so does PyPI now.
func TestPackageIndexesRefreshPyPIAfterAnOfflineLook(t *testing.T) {
	pypi := indextest.ServePyPI(t, pypiProjects, nil)
	cacheHome := t.TempDir()
	request := form.IndexRequest{Release: "24.04"}
	if _, err := openIndexes(t, cacheHome, &indexFlags{pythonIndex: pypi.URL}).OpenPython(context.Background(), request, nil); err != nil {
		t.Fatal(err)
	}

	before := pypi.Requests()
	indexes := openIndexes(t, cacheHome, &indexFlags{pythonIndex: pypi.URL, refresh: true})
	if indexes.KnownPython() == nil || pypi.Requests() != before {
		t.Fatalf("KnownPython should read the cache and fetch nothing: nil = %v, %d requests", indexes.KnownPython() == nil, pypi.Requests()-before)
	}
	if _, err := indexes.OpenPython(context.Background(), request, nil); err != nil {
		t.Fatal(err)
	}
	if pypi.Requests() == before {
		t.Error("--refresh-index did not fetch PyPI again after KnownPython had read the cache")
	}
	if indexes.KnownPython() == nil {
		t.Error("KnownPython after the fetch should be the fetched index")
	}
}

// TestThePreviewReadsOnlyTheIndexesItNeeds: the last page's warning reads
// an index only when the recipe has names for it to judge. It runs as the
// page opens, and reading PyPI's cache for a Fedora recipe, which has no
// Python packages, held the page up for seconds, long enough for the Enter
// meant for the next page to confirm the write.
func TestThePreviewReadsOnlyTheIndexesItNeeds(t *testing.T) {
	app := (&App{Getenv: environmentWith(map[string]string{"XDG_CACHE_HOME": t.TempDir()})}).withDefaults()
	indexes, ok := app.packageIndexes(&indexFlags{})
	if !ok {
		t.Fatal("packageIndexes refused plain flags")
	}
	var opened []string
	indexes.open = func(context.Context, index.Options) (*index.Index, error) {
		opened = append(opened, "archive")
		return nil, index.ErrUnavailable
	}
	indexes.openFedora = func(context.Context, index.Options, distro.FedoraRelease) (*index.Index, error) {
		opened = append(opened, "fedora")
		return nil, index.ErrUnavailable
	}
	indexes.openPyPI = func(context.Context, index.Options) (*index.PyPIIndex, error) {
		opened = append(opened, "pypi")
		return nil, index.ErrUnavailable
	}
	preview := recipePreview(filepath.Join(t.TempDir(), recipeFileName), indexes)

	fedora := form.ForFamily(form.Defaults(form.Host{}), distro.Fedora)
	fedora[form.KeyPythonPackages] = "requests" // an Ubuntu answer carried into the switch
	preview(fedora)
	if len(opened) != 0 {
		t.Errorf("a Fedora recipe with no packages read %q", opened)
	}
	fedora[form.KeyOtherPackages] = "jq"
	preview(fedora)
	if !slices.Equal(opened, []string{"fedora"}) {
		t.Errorf("a Fedora recipe with a package read %q, want Fedora's index alone", opened)
	}

	opened = nil
	ubuntu := form.Defaults(form.Host{})
	ubuntu[form.KeyOtherPackages] = "jq"
	ubuntu[form.KeyPythonPackages] = "requests"
	preview(ubuntu)
	if !slices.Equal(opened, []string{"archive", "pypi"}) {
		t.Errorf("an Ubuntu recipe with both read %q, want the archive and PyPI", opened)
	}
}

// TestIndexFlagsRefuseWhatTheCacheMustNotKeep: init, edit and capture
// handed --mirror and --python-index to the index unchecked, so a URL
// carrying a password headed the index's cache file and was printed by a
// failed fetch. Each command now refuses the URL as build refuses --mirror,
// before the form, any fetch or any cache file, in the full-screen form and
// in --plain alike, and never quotes the secret.
func TestIndexFlagsRefuseWhatTheCacheMustNotKeep(t *testing.T) {
	archive := indextest.Serve(t, "jammy", noblePackages)
	pypi := indextest.ServePyPI(t, []string{"requests"}, nil)
	shapes := func(serverURL string) map[string]string {
		host := strings.TrimPrefix(serverURL, "http://")
		return map[string]string{
			"credentials":             "http://user:s3cret@" + host,
			"credentials apt reads":   "http://deploy:12?s3cret@" + host,
			"a token as the user":     "http://s3cret@" + host,
			"a query":                 serverURL + "/simple?token=s3cret",
			"an upper-case scheme":    "HTTP://" + host,
			"no scheme, a credential": "user:s3cret@" + host,
		}
	}
	commandArgs := map[string]func(t *testing.T) (recipeDir string, args []string){
		"init": func(t *testing.T) (string, []string) {
			t.Helper()
			return t.TempDir(), []string{"init"}
		},
		"edit": func(t *testing.T) (string, []string) {
			t.Helper()
			return newRecipeDir(t, "valid.toml"), []string{"edit"}
		},
		"capture": func(t *testing.T) (string, []string) {
			t.Helper()
			return t.TempDir(), []string{"capture", "--root", fakeUbuntuRoot(t, "24.04")}
		},
	}
	for command, setUp := range commandArgs {
		for flagName, server := range map[string]*indextest.Archive{"--mirror": archive, "--python-index": pypi} {
			for shape, flagValue := range shapes(server.URL) {
				for _, plain := range []bool{false, true} {
					name := command + " " + flagName + " " + shape
					if plain {
						name += " --plain"
					}
					t.Run(name, func(t *testing.T) {
						recipeDir, args := setUp(t)
						before, err := os.ReadDir(recipeDir)
						if err != nil {
							t.Fatal(err)
						}
						cacheHome := t.TempDir()
						requestsBefore := server.Requests()
						args = append(args, flagName, flagValue)
						if plain {
							args = append(args, "--plain")
						}
						prompt := &scriptedPrompt{}
						formShown := false
						var stderr bytes.Buffer
						app := App{
							Stdin: strings.NewReader(""), Stdout: io.Discard, Stderr: &stderr, RecipeDir: recipeDir, ReadFile: noHostFile, GOOS: "linux",
							Prompt: prompt, IsTerminal: terminalChecker(!plain),
							Getenv:      environmentWith(map[string]string{"TERM": "xterm-256color", "XDG_CACHE_HOME": cacheHome}),
							IndexClient: &http.Client{Transport: loopbackOnly{}},
						}
						// The form opens every index it can, as a person
						// reaching each picker would, so that a URL let
						// through is a URL fetched.
						app.runForm = func(ctx context.Context, fields []form.Field, initial form.Values, _ tui.PreviewFunc, _ io.Reader, _ io.Writer) (form.Values, error) {
							formShown = true
							request := form.IndexRequest{Family: distro.Ubuntu, Release: initial.String(form.KeyRelease)}
							for _, field := range fields {
								if field.OpenIndex != nil {
									_, _ = field.OpenIndex(ctx, request, nil)
								}
							}
							return nil, errors.New("the test ends the form")
						}
						if exitCode := app.Run(args); exitCode != exitUserError {
							t.Errorf("exit code = %d, want %d; stderr %s", exitCode, exitUserError, stderr.String())
						}
						if !strings.Contains(stderr.String(), flagName) {
							t.Errorf("stderr does not name %s: %s", flagName, stderr.String())
						}
						if strings.Contains(stderr.String(), "s3cret") {
							t.Errorf("stderr quotes the secret: %s", stderr.String())
						}
						if formShown || len(prompt.questionsAsked) != 0 {
							t.Errorf("the form was shown (%v) or %d questions asked before the flag was refused", formShown, len(prompt.questionsAsked))
						}
						if requests := server.Requests() - requestsBefore; requests != 0 {
							t.Errorf("%d requests reached the server", requests)
						}
						if cached, err := os.ReadDir(cacheHome); err != nil || len(cached) != 0 {
							t.Errorf("the cache directory holds %v (%v), want nothing", cached, err)
						}
						if after, err := os.ReadDir(recipeDir); err != nil || len(after) != len(before) {
							t.Errorf("the recipe directory went from %v to %v (%v)", before, after, err)
						}
					})
				}
			}
		}
	}
}

// TestIndexFlagsTakeAPlainHTTPIndex: --python-index has always taken an
// http index, which a test server is, and the refusal of credentials must
// not start asking for https.
func TestIndexFlagsTakeAPlainHTTPIndex(t *testing.T) {
	for _, flags := range []*indexFlags{
		{mirror: "http://archive.example/ubuntu", pythonIndex: "http://pypi.example/simple"},
		{mirror: "https://archive.example/ubuntu/", pythonIndex: "https://nexus.example.com/repository/pypi/simple/"},
		{},
	} {
		var stderr bytes.Buffer
		app := App{Stderr: &stderr}
		if !app.checkIndexFlags("init", flags) {
			t.Errorf("checkIndexFlags(%+v) refused: %s", *flags, stderr.String())
		}
	}
}

// loopbackOnly reaches the test servers and nothing else, so that a URL
// whose host is not one, such as "deploy" in "http://deploy:12?s@host",
// fails at once instead of waiting on a name lookup.
type loopbackOnly struct{}

func (loopbackOnly) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.URL.Hostname() != "127.0.0.1" {
		return nil, errors.New("only the test servers are reachable")
	}
	return http.DefaultTransport.RoundTrip(request)
}

// TestMirrorRefusalsQuoteNothingOfAQueryOrFragment: --mirror's refusal, which
// build, vendor, init, edit and capture all give, quoted a URL refused for
// something before its query whole, a token in the query with it.
func TestMirrorRefusalsQuoteNothingOfAQueryOrFragment(t *testing.T) {
	for _, shape := range []string{
		"https://host.example/x?token=s3cret#frag",
		"https://host.example/x?token=s3 cret",
		"https://host.example/x?token=[s3cret]",
		"ftp://host.example/x?token=s3cret",
		"https:///x?token=s3cret",
		"https://host.example/%zz?token=s3cret",
		"host.example/x?token=s3cret",
		"https://host.example/x#s3cret",
	} {
		err := validateMirrorURL(shape)
		if err == nil {
			t.Errorf("validateMirrorURL(%q) = nil, want a refusal", shape)
			continue
		}
		if !strings.Contains(err.Error(), "--mirror") || strings.Contains(err.Error(), "s3") || strings.Contains(err.Error(), "frag") {
			t.Errorf("validateMirrorURL(%q) = %v, want --mirror named and nothing after the ? or # quoted", shape, err)
		}
	}
}

// TestPythonIndexFlagSaysWhyWithoutQuotingTheURL: --python-index gave one
// message for every refusal but credentials; it says which rule now, as
// --mirror does, and still quotes nothing of the URL but its scheme.
func TestPythonIndexFlagSaysWhyWithoutQuotingTheURL(t *testing.T) {
	for indexURL, wantText := range map[string]string{
		"HTTPS://index.example/simple":              `scheme "HTTPS" must be written in lower case`,
		"Http://index.example/simple":               `scheme "Http" must be written in lower case`,
		"https://index.example/simple?token=s3cret": "has a query",
		"https://index.example/simple?":             "has a query",
		"HTTPS://index.example/simple?token=s3cret": "lower case",
		"ftp://index.example/simple?token=s3cret":   "not a simple index URL",
		"https://index.example/simple#s3cret":       "not a simple index URL",
		"https://index.example/s3 cret":             "not a simple index URL",
		"https://user:s3cret@index.example/simple":  "carries credentials",
	} {
		err := validatePythonIndexFlag(indexURL)
		if err == nil {
			t.Errorf("validatePythonIndexFlag(%q) = nil, want a refusal", indexURL)
			continue
		}
		if !strings.Contains(err.Error(), wantText) || !strings.HasPrefix(err.Error(), "--python-index: ") {
			t.Errorf("validatePythonIndexFlag(%q) = %v, want it to say %q", indexURL, err, wantText)
		}
		if strings.Contains(err.Error(), "index.example") || strings.Contains(err.Error(), "s3") {
			t.Errorf("validatePythonIndexFlag(%q) = %v, which quotes the URL", indexURL, err)
		}
	}
}
