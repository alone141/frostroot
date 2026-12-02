package cli

import (
	"context"
	"crypto/x509"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"frostroot/internal/builder"
	"frostroot/internal/distro"
	"frostroot/internal/pki"
	"frostroot/internal/recipe"
)

// mirrorAnswerTimeout bounds the wait for a mirror's headers. The question
// reads no body, so the wait for the answer is all there is to bound.
const mirrorAnswerTimeout = 30 * time.Second

// mirrorQuestion is the build's question to the mirror the recipe names,
// before any work directory is made: which of the release's pockets does it
// have. A mirror that does not answer, or lacks the release, is said so in
// a second, where apt would say it in its own words minutes later, or for a
// missing release not at all: under [trusted=yes] apt skips a Release it
// cannot get and fails on the Packages file.
type mirrorQuestion struct {
	client    *http.Client
	mirrorURL string // the mirror's base URL
	// namedBy says where the mirror is named, for a message that sends the
	// person there: the recipe's [archive], or --mirror for one build.
	namedBy string
}

// pockets returns the pockets of release the mirror has, the release's own
// first, and what is worth a word on stderr: a mirror without -security.
// An error is one of the messages a mirror that does not answer or lacks
// the release gets, and is the user's to fix.
func (q mirrorQuestion) pockets(ctx context.Context, release distro.Release) (pockets, notes []string, err error) {
	for _, pocket := range release.Pockets() {
		present, missingURL, err := q.askPocket(ctx, pocket)
		if err != nil {
			return nil, nil, err
		}
		switch {
		case present:
			pockets = append(pockets, pocket)
		case pocket == release.Suite:
			return nil, nil, fmt.Errorf("the mirror has no %s: %s answered 404. Mirror that release, or choose one the mirror has", pocket, missingURL)
		case pocket == release.Suite+"-security":
			notes = append(notes, fmt.Sprintf("the mirror has no %s: this image gets no security updates from it", pocket))
		}
	}
	return pockets, notes, nil
}

// askPocket asks for pocket's InRelease, then its Release: a mirror made by
// apt-ftparchive has only the second. The pocket is there when either
// answers 200, and missing when both answer 404, the last of which is
// missingURL; any other answer is an error, as is no answer at all. Nothing
// of an answer is read but its status code.
func (q mirrorQuestion) askPocket(ctx context.Context, pocket string) (present bool, missingURL string, err error) {
	var otherAnswer error
	for _, name := range []string{"InRelease", "Release"} {
		fileURL := strings.TrimRight(q.mirrorURL, "/") + "/dists/" + pocket + "/" + name
		status, err := q.ask(ctx, fileURL)
		if err != nil {
			return false, "", err
		}
		switch status {
		case http.StatusOK:
			return true, "", nil
		case http.StatusNotFound:
			missingURL = fileURL
		default:
			if otherAnswer == nil {
				otherAnswer = fmt.Errorf("the mirror answered %s for %s. %s", describeStatus(status), fileURL, q.namedBy)
			}
		}
	}
	if otherAnswer != nil {
		return false, "", otherAnswer
	}
	return false, missingURL, nil
}

// ask sends one GET and returns the answer's status code. The status line's
// text is the server's, so only the code is kept.
func (q mirrorQuestion) ask(ctx context.Context, fileURL string) (int, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, fileURL, nil)
	if err != nil {
		return 0, err
	}
	response, err := q.client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, fmt.Errorf("cannot reach the mirror %s (%s). %s", q.mirrorURL, unreachableReason(err), q.namedBy)
	}
	_ = response.Body.Close() // nothing of the body is read: closing loses nothing
	return response.StatusCode, nil
}

// unreachableReason is the part of a failed request's error that says why:
// what follows its last ": ", such as "connection refused" or "no such
// host". The rest names the URL and the address, which the message says
// its own way.
func unreachableReason(err error) string {
	text := err.Error()
	if cut := strings.LastIndex(text, ": "); cut >= 0 {
		return text[cut+len(": "):]
	}
	return text
}

// describeStatus is a status code and Go's name for it, never the server's.
func describeStatus(status int) string {
	if text := http.StatusText(status); text != "" {
		return fmt.Sprintf("%d (%s)", status, text)
	}
	return fmt.Sprint(status)
}

// askMirror asks the mirror at mirrorURL, which the recipe's [archive]
// names or --mirror for this build, which pockets it has, trusting what the
// build will trust, and returns them, or the exit code of a mirror the build
// cannot use, which it has explained. A missing -security is said and is
// no failure.
func (a *App) askMirror(ctx context.Context, imageRecipe recipe.Recipe, release distro.Release, mirrorURL string, fromFlag bool, extraTrust []byte, insecure bool) ([]string, int) {
	certificates, err := builder.ReadCertificates(a.RecipeDir, imageRecipe.CertificatePaths())
	if err != nil {
		a.stderrf("frostroot: %v\n", err)
		return nil, exitUserError
	}
	client, err := a.mirrorClient(slices.Concat(certificates.PEM, extraTrust), insecure)
	if err != nil {
		a.stderrf("frostroot: %v\n", err)
		return nil, exitUserError
	}
	question := mirrorQuestion{client: client, mirrorURL: mirrorURL, namedBy: recipeFileName + " names it under [archive]"}
	if fromFlag {
		question.namedBy = "--mirror names it for this build"
	}
	pockets, notes, err := question.pockets(ctx, release)
	if err != nil {
		if ctx.Err() != nil {
			a.stderrf("frostroot: build interrupted; no lock or tarball was written\n")
			return nil, exitInterrupted
		}
		a.stderrf("frostroot: %v.\n", err)
		return nil, exitUserError
	}
	for _, note := range notes {
		a.stderrf("frostroot: %s\n", note)
	}
	return pockets, exitSuccess
}

// mirrorClient is the client the question goes through: the one tests
// inject, or pki's, trusting what the build trusts, with the wait for an
// answer bounded.
func (a *App) mirrorClient(trustPEM []byte, insecure bool) (*http.Client, error) {
	if a.IndexClient != nil {
		return a.IndexClient, nil
	}
	var rootCAs *x509.CertPool
	if len(trustPEM) > 0 {
		pool, err := pki.SystemPoolWith(trustPEM)
		if err != nil {
			return nil, err
		}
		rootCAs = pool
	}
	transport := pki.Transport(rootCAs, insecure)
	transport.ResponseHeaderTimeout = mirrorAnswerTimeout
	return &http.Client{Transport: transport}, nil
}
