package pki

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// TestTransportAlwaysHoldsTheTLSFloor: the ordinary run, with the host's
// roots and no flag, has frostroot's TLS configuration too. It had none,
// so the floor on the most common path was Go's default, not the
// project's.
func TestTransportAlwaysHoldsTheTLSFloor(t *testing.T) {
	transport := Transport(nil, false)
	if transport.TLSClientConfig == nil {
		t.Fatal("the transport for the host's roots has no TLS configuration of frostroot's")
	}
	if transport.TLSClientConfig.MinVersion != tls.VersionTLS12 {
		t.Errorf("MinVersion = %#x, want TLS 1.2", transport.TLSClientConfig.MinVersion)
	}
	if transport.TLSClientConfig.RootCAs != nil || transport.TLSClientConfig.InsecureSkipVerify {
		t.Error("the transport for the host's roots names roots of its own, or verifies nothing")
	}
}

// redirectClient returns a client that trusts server's certificate and
// checks its redirects as frostroot's clients do.
func redirectClient(server *httptest.Server) *http.Client {
	pool := x509.NewCertPool()
	pool.AddCert(server.Certificate())
	return &http.Client{Transport: Transport(pool, false), CheckRedirect: CheckRedirect}
}

// TestCheckRedirectRefusesHTTPSToHTTP: an https server that sends a request
// on to http is refused before the request is made, while https to https
// and http to https are followed.
func TestCheckRedirectRefusesHTTPSToHTTP(t *testing.T) {
	var plainRequests atomic.Int32
	secure := httptest.NewTLSServer(nil)
	t.Cleanup(secure.Close)
	plain := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		plainRequests.Add(1)
		if request.URL.Path == "/up" {
			http.Redirect(writer, request, secure.URL+"/file", http.StatusFound)
			return
		}
		_, _ = writer.Write([]byte("in the clear"))
	}))
	t.Cleanup(plain.Close)
	secure.Config.Handler = http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/down":
			http.Redirect(writer, request, plain.URL+"/file", http.StatusFound)
		case "/across":
			http.Redirect(writer, request, secure.URL+"/file", http.StatusFound)
		default:
			_, _ = writer.Write([]byte("ok"))
		}
	})
	client := redirectClient(secure)

	response, err := client.Get(secure.URL + "/down")
	if err == nil {
		_ = response.Body.Close() // read-only: closing cannot lose data
	}
	if !errors.Is(err, ErrInsecureRedirect) {
		t.Fatalf("https to http: err = %v, want ErrInsecureRedirect", err)
	}
	if plainRequests.Load() != 0 {
		t.Errorf("the plain server was asked %d times after an https request", plainRequests.Load())
	}
	for _, followed := range []string{secure.URL + "/across", plain.URL + "/up"} {
		response, err := client.Get(followed)
		if err != nil {
			t.Errorf("%s: %v, want the redirect followed", followed, err)
			continue
		}
		_ = response.Body.Close() // read-only: closing cannot lose data
		if response.StatusCode != http.StatusOK || response.Request.URL.Scheme != "https" {
			t.Errorf("%s ended at %s with %d, want the https file", followed, response.Request.URL, response.StatusCode)
		}
	}
}

// TestCheckRedirectStopsAfterTenRedirects: the limit Go's default has is
// kept, since a CheckRedirect of one's own replaces it.
func TestCheckRedirectStopsAfterTenRedirects(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		http.Redirect(writer, request, "/again", http.StatusFound)
	}))
	t.Cleanup(server.Close)
	response, err := redirectClient(server).Get(server.URL)
	if err == nil {
		_ = response.Body.Close() // read-only: closing cannot lose data
		t.Fatal("a server that redirects for ever was followed to an answer")
	}
	if !strings.Contains(err.Error(), "stopped after 10 redirects") || requests.Load() != maxRedirects {
		t.Errorf("err = %v after %d requests, want a stop after %d", err, requests.Load(), maxRedirects)
	}
}

// TestEveryClientChecksItsRedirects: every http.Client the module makes
// outside its tests names a CheckRedirect, so that a client added later
// cannot follow Go's default, which goes from https to http.
func TestEveryClientChecksItsRedirects(t *testing.T) {
	const literal = "http.Client{"
	found := 0
	err := filepath.WalkDir(filepath.Join("..", ".."), func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		source := string(content)
		for at := strings.Index(source, literal); at >= 0; {
			found++
			// The literal ends at the first closing brace on a line of
			// its own or on its own line: near enough to read 400 bytes.
			end := min(len(source), at+400)
			if !strings.Contains(source[at:end], "CheckRedirect") {
				t.Errorf("%s makes an http.Client without a CheckRedirect", path)
			}
			next := strings.Index(source[at+len(literal):], literal)
			if next < 0 {
				break
			}
			at += len(literal) + next
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if found < 7 {
		t.Errorf("found %d http.Client literals in the module, want the seven or more it has", found)
	}
}
