package gui

import (
	"io/fs"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// theCSP is the Content-Security-Policy every response carries, which the
// pages must work under as it is.
const theCSP = "default-src 'self'; frame-ancestors 'none'"

// embeddedPage returns an embedded file's content.
func embeddedPage(t *testing.T, name string) string {
	t.Helper()
	content, err := pageFiles.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// TestServesThePages: the page, its stylesheet, its script and its icon
// are served to a session, each with its own type, the policy and nosniff,
// and are the embedded bytes; /favicon.ico is not served.
func TestServesThePages(t *testing.T) {
	server := newTestServer(t, &fakeCommands{})
	for _, file := range servedPages() {
		response := server.do(t, request{method: http.MethodGet, target: file.path})
		body := readBody(t, response)
		if response.StatusCode != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", file.path, response.StatusCode)
		}
		if got := response.Header.Get("Content-Type"); got != file.contentType {
			t.Errorf("GET %s: Content-Type %q, want %q", file.path, got, file.contentType)
		}
		if got := response.Header.Get("Content-Security-Policy"); got != theCSP {
			t.Errorf("GET %s: Content-Security-Policy %q, want %q", file.path, got, theCSP)
		}
		if got := response.Header.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("GET %s: X-Content-Type-Options %q, want nosniff", file.path, got)
		}
		if body != embeddedPage(t, file.name) || body == "" {
			t.Errorf("GET %s is not the embedded %s", file.path, file.name)
		}
		response = server.do(t, request{method: http.MethodGet, target: file.path, noSession: true})
		if body := readBody(t, response); response.StatusCode != http.StatusForbidden || strings.Contains(body, "frostroot.js") {
			t.Errorf("GET %s without the session = %d, want 403 and no page", file.path, response.StatusCode)
		}
	}
	for _, target := range []string{"/index.html", "/pages/frostroot.js", "/frostroot.js/", "/favicon.ico"} {
		response := server.do(t, request{method: http.MethodGet, target: target})
		readBody(t, response)
		if response.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404: only the listed files are served", target, response.StatusCode)
		}
	}
}

// TestEveryEmbeddedFileIsServed: nothing is embedded that no route serves,
// and nothing is served that is not embedded.
func TestEveryEmbeddedFileIsServed(t *testing.T) {
	var embedded []string
	err := fs.WalkDir(pageFiles, ".", func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			embedded = append(embedded, path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var served []string
	for _, file := range servedPages() {
		served = append(served, file.name)
	}
	slices.Sort(embedded)
	slices.Sort(served)
	if !slices.Equal(embedded, served) {
		t.Errorf("embedded %q, served %q; want the same files", embedded, served)
	}
}

// The parts of a page the policy and the boundary care about.
var (
	attributeReference = regexp.MustCompile(`(?i)\b(src|href|action|formaction|poster|data)\s*=\s*["']?([^"'\s>]*)`)
	scriptElement      = regexp.MustCompile(`(?is)<script\b([^>]*)>(.*?)</script\s*>`)
	inlineHandler      = regexp.MustCompile(`(?i)\son[a-z]+\s*=`)
	externalURL        = regexp.MustCompile(`(?i)\b(https?|ftp|wss?|data|blob|javascript):|["'(]//`)
)

// TestPagesNameOnlyEmbeddedFiles: every file the page names, through src or
// href, is one the server serves from the binary; nothing comes from
// another host.
func TestPagesNameOnlyEmbeddedFiles(t *testing.T) {
	servedPaths := map[string]bool{}
	for _, file := range servedPages() {
		servedPaths[file.path] = true
	}
	page := embeddedPage(t, "pages/index.html")
	references := attributeReference.FindAllStringSubmatch(page, -1)
	if len(references) < 2 {
		t.Fatalf("the page names %d files, want the stylesheet and the script at least", len(references))
	}
	for _, reference := range references {
		if !servedPaths[reference[2]] {
			t.Errorf("the page names %s=%q, which the server does not serve from the binary", reference[1], reference[2])
		}
	}
}

// TestPagesHoldNoInlineScriptOrStyle: the page holds no script, style or
// event handler of its own, which the policy would refuse, and neither the
// page, the stylesheet nor the script names anything outside the server.
func TestPagesHoldNoInlineScriptOrStyle(t *testing.T) {
	page := embeddedPage(t, "pages/index.html")
	scripts := scriptElement.FindAllStringSubmatch(page, -1)
	if len(scripts) == 0 {
		t.Error("the page loads no script")
	}
	for _, script := range scripts {
		if strings.TrimSpace(script[2]) != "" || !strings.Contains(script[1], "src=") {
			t.Errorf("the page holds an inline script: %s", script[0])
		}
	}
	for _, forbidden := range []string{"<style", " style=", "<iframe", "<object", "<embed", "<base", "<meta http-equiv"} {
		if strings.Contains(strings.ToLower(page), forbidden) {
			t.Errorf("the page holds %q", forbidden)
		}
	}
	if inlineHandler.MatchString(page) {
		t.Errorf("the page holds an inline event handler: %q", inlineHandler.FindString(page))
	}
	for _, name := range []string{"pages/index.html", "pages/frostroot.css", "pages/frostroot.js"} {
		if found := externalURL.FindString(embeddedPage(t, name)); found != "" {
			t.Errorf("%s names something outside the server: %q", name, found)
		}
	}
	stylesheet := embeddedPage(t, "pages/frostroot.css")
	for _, forbidden := range []string{"@import", "url("} {
		if strings.Contains(stylesheet, forbidden) {
			t.Errorf("the stylesheet holds %q", forbidden)
		}
	}
}

// svgNamespace is the one URL the icon holds: the name SVG's elements are
// in, which an SVG file must declare and which nothing fetches.
const svgNamespace = `xmlns="http://www.w3.org/2000/svg"`

// TestIconNamesNothing: the icon is a picture and nothing else: no script,
// no style, no link and nothing outside the server, its namespace aside.
func TestIconNamesNothing(t *testing.T) {
	icon := embeddedPage(t, "pages/favicon.svg")
	if strings.Count(icon, svgNamespace) != 1 {
		t.Errorf("the icon does not declare SVG's namespace once")
	}
	if found := externalURL.FindString(strings.Replace(icon, svgNamespace, "", 1)); found != "" {
		t.Errorf("the icon names something outside the server: %q", found)
	}
	for _, forbidden := range []string{"<script", "<style", " style=", "href", "<foreignObject", "<image", "@import"} {
		if strings.Contains(icon, forbidden) {
			t.Errorf("the icon holds %q", forbidden)
		}
	}
	if inlineHandler.MatchString(icon) {
		t.Errorf("the icon holds an event handler: %q", inlineHandler.FindString(icon))
	}
	if !strings.Contains(embeddedPage(t, "pages/index.html"), `<link rel="icon" href="/favicon.svg" type="image/svg+xml">`) {
		t.Error("the page does not name the icon")
	}
}

// TestScriptPutsNoDataIntoMarkup: everything the API answers is untrusted,
// package names, paths, log lines and error text alike, so the script puts
// text into the page as text: never as markup, never as code, never as a
// style the policy would refuse.
func TestScriptPutsNoDataIntoMarkup(t *testing.T) {
	script := embeddedPage(t, "pages/frostroot.js")
	for _, forbidden := range []string{
		"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "DOMParser", "createContextualFragment",
		"eval(", "Function(", "setTimeout(\"", "setInterval(\"", "setAttribute(\"style\"", "cssText", ".srcdoc", "importScripts",
	} {
		if strings.Contains(script, forbidden) {
			t.Errorf("the script uses %s", forbidden)
		}
	}
	if !strings.Contains(script, `"use strict"`) {
		t.Error("the script is not strict")
	}
}

// TestScriptUsesOnlyRoutesTheServerHas: every API path the script names is
// a route of the table, so that a page and the server cannot drift apart.
func TestScriptUsesOnlyRoutesTheServerHas(t *testing.T) {
	server := newTestServer(t, &fakeCommands{})
	routes := map[string]bool{}
	for _, r := range server.routeTable() {
		routes[r.path] = true
	}
	named := regexp.MustCompile(`"(/api/[a-z/-]*)`).FindAllStringSubmatch(embeddedPage(t, "pages/frostroot.js"), -1)
	if len(named) == 0 {
		t.Fatal("the script names no route")
	}
	for _, path := range named {
		if !routes[path[1]] {
			t.Errorf("the script names %s, which is no route", path[1])
		}
	}
}

// TestScriptShowsEveryFieldOfAMatch: the script reads every field a search
// answers for a package, the repository it comes from among them, so that
// a field added to Match cannot be left off the page unnoticed.
func TestScriptShowsEveryFieldOfAMatch(t *testing.T) {
	script := embeddedPage(t, "pages/frostroot.js")
	fields := reflect.TypeOf(Match{})
	for i := range fields.NumField() {
		name, _, _ := strings.Cut(fields.Field(i).Tag.Get("json"), ",")
		if !strings.Contains(script, "match."+name) {
			t.Errorf("the script never reads match.%s", name)
		}
	}
}
