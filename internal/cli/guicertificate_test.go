package cli

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"frostroot/internal/recipe"
)

// writeSourceFile writes content to a file named name in a folder of its
// own, which stands for a folder the picker chose from, and returns its
// path.
func writeSourceFile(t *testing.T, name string, content []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// filesUnder returns every file under dir, relative to it, with slashes.
func filesUnder(t *testing.T, dir string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		relative, err := filepath.Rel(dir, path)
		files = append(files, filepath.ToSlash(relative))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// TestAddCertificateCopiesOnlyTheCertificate: a PEM file is copied into
// certs/ as its certificate alone, re-encoded, whatever else the file
// held; the path is one the recipe takes, and the recipe then validates
// with it.
func TestAddCertificateCopiesOnlyTheCertificate(t *testing.T) {
	recipeDir := t.TempDir()
	authority := corpCertificatePEM(t)
	source := writeSourceFile(t, "Proxy Root (IT).crt", slices.Concat([]byte("Bag Attributes\n  friendlyName: proxy\r\n"), authority, []byte("trailing words\n")))
	relative, err := addCertificate(recipeDir, source)
	if err != nil {
		t.Fatal(err)
	}
	if relative != "certs/Proxy-Root--IT-.pem" {
		t.Errorf("the copy is %q, want certs/Proxy-Root--IT-.pem", relative)
	}
	if err := recipe.CheckCertificatePath(relative); err != nil {
		t.Errorf("the copy's path is not one a recipe takes: %v", err)
	}
	copied, err := os.ReadFile(recipe.CertificatePath(recipeDir, relative))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(copied, authority) {
		t.Errorf("the copy holds\n%s\nwant the certificate alone\n%s", copied, authority)
	}
	if files := filesUnder(t, recipeDir); !slices.Equal(files, []string{relative}) {
		t.Errorf("the recipe directory holds %q, want the certificate alone", files)
	}
	if problems := recipe.CheckCertificateFiles(recipeDir, []string{relative}); len(problems) > 0 {
		t.Errorf("the recipe's check refuses the copy: %v", problems)
	}
	again, err := addCertificate(recipeDir, source)
	if err != nil || again != relative {
		t.Errorf("adding the same certificate again = %q, %v; want the copy there", again, err)
	}
	other := writeSourceFile(t, "Proxy Root (IT).crt", corpCertificatePEM(t))
	second, err := addCertificate(recipeDir, other)
	if err != nil || second != "certs/Proxy-Root--IT--2.pem" {
		t.Errorf("another certificate of that name = %q, %v; want a name of its own", second, err)
	}
}

// TestAddCertificateConvertsDER: a .cer as Windows exports it, DER, comes
// out as PEM.
func TestAddCertificateConvertsDER(t *testing.T) {
	recipeDir := t.TempDir()
	authority := corpCertificatePEM(t)
	block, _ := pem.Decode(authority)
	source := writeSourceFile(t, "corp-root.cer", block.Bytes)
	relative, err := addCertificate(recipeDir, source)
	if err != nil {
		t.Fatal(err)
	}
	copied, err := os.ReadFile(recipe.CertificatePath(recipeDir, relative))
	if err != nil {
		t.Fatal(err)
	}
	if relative != "certs/corp-root.pem" || !bytes.Equal(copied, authority) {
		t.Errorf("the copy of a DER file is %s:\n%s\nwant certs/corp-root.pem:\n%s", relative, copied, authority)
	}
}

// TestAddCertificateRefusesWhatIsNoCertificate: a file that is no
// certificate, and a private key, are refused, and nothing is copied.
func TestAddCertificateRefusesWhatIsNoCertificate(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string][]byte{
		"notes.pem":   []byte("not a certificate\n"),
		"key.pem":     pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
		"key.cer":     keyDER,
		"empty.crt":   nil,
		"garbled.cer": {0x30, 0x82, 0x01},
	} {
		recipeDir := t.TempDir()
		relative, err := addCertificate(recipeDir, writeSourceFile(t, name, content))
		if err == nil {
			t.Errorf("%s was copied as %s, want it refused", name, relative)
		}
		if classifyFailure(err) != failureFixable {
			t.Errorf("%s: the refusal %v is not the person's to fix", name, err)
		}
		if files := filesUnder(t, recipeDir); len(files) > 0 {
			t.Errorf("%s: the recipe directory holds %q after the refusal", name, files)
		}
	}
	if _, err := addCertificate(t.TempDir(), "relative.pem"); err == nil {
		t.Error("a relative file was read")
	}
	if _, err := addCertificate(t.TempDir(), t.TempDir()); err == nil {
		t.Error("a folder was read as a certificate")
	}
}

// TestCertificateCopyStaysInTheRecipeDirectory: a copy goes only where the
// recipe's certificates may be, and a path outside the recipe directory is
// refused as recipe.Validate refuses it, with nothing written.
func TestCertificateCopyStaysInTheRecipeDirectory(t *testing.T) {
	parent := t.TempDir()
	recipeDir := filepath.Join(parent, "lab")
	if err := os.Mkdir(recipeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, outside := range []string{"../outside.pem", "/etc/outside.pem", "certs/../../outside.pem"} {
		err := writeCertificateCopy(recipeDir, outside, corpCertificatePEM(t))
		if err == nil {
			t.Errorf("%s was written", outside)
			continue
		}
		problems := recipe.Validate(recipe.Recipe{Certificates: &recipe.Certificates{Include: []string{outside}}})
		if !slices.ContainsFunc(problems, func(problem string) bool { return strings.Contains(problem, err.Error()) }) {
			t.Errorf("%s: refused with %q, which recipe.Validate does not say: %q", outside, err, problems)
		}
	}
	if files := filesUnder(t, parent); len(files) > 0 {
		t.Errorf("refused copies left %q", files)
	}
	for _, name := range []string{"..", "../escape", `..\escape`, ".hidden"} {
		base := certificateBaseName(filepath.Join(parent, name+".pem"))
		if err := recipe.CheckCertificatePath("certs/" + base + ".pem"); err != nil {
			t.Errorf("the name made from %q is %q, which a recipe refuses: %v", name, base, err)
		}
	}
}

// TestAddCertificateRefusesACertsLinkOutOfTheRecipeDirectory: a certs/
// that is a link to anywhere had the Trust page write the certificate
// there. It is refused as capture refuses it, with nothing written
// outside; a link that stays inside keeps working.
func TestAddCertificateRefusesACertsLinkOutOfTheRecipeDirectory(t *testing.T) {
	authority := corpCertificatePEM(t)
	source := writeSourceFile(t, "corp-root.pem", authority)

	outside := t.TempDir()
	recipeDir := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(recipeDir, "certs")); err != nil {
		t.Skipf("cannot make a symbolic link here: %v", err)
	}
	_, err := addCertificate(recipeDir, source)
	if err == nil || !strings.Contains(err.Error(), "writing certs/corp-root.pem") || !strings.Contains(err.Error(), "outside the recipe directory") {
		t.Errorf("a certs link out of the recipe directory: err = %v", err)
	}
	if files := filesUnder(t, outside); len(files) > 0 {
		t.Errorf("wrote %q outside the recipe directory", files)
	}

	insideDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(insideDir, "shared"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("shared", filepath.Join(insideDir, "certs")); err != nil {
		t.Skipf("cannot make a symbolic link here: %v", err)
	}
	relative, err := addCertificate(insideDir, source)
	if err != nil {
		t.Fatalf("a link inside: %v", err)
	}
	written, err := os.ReadFile(filepath.Join(insideDir, "shared", "corp-root.pem"))
	if err != nil || !bytes.Equal(written, authority) || relative != "certs/corp-root.pem" {
		t.Errorf("a link inside: %s, %v", relative, err)
	}
}

// TestAddCertificateDoesNotReadAFileLinkInCerts: a certs/<name>.pem that is
// itself a link is neither read nor replaced; the copy takes the next name.
func TestAddCertificateDoesNotReadAFileLinkInCerts(t *testing.T) {
	authority := corpCertificatePEM(t)
	source := writeSourceFile(t, "corp-root.pem", authority)
	outsideFile := writeSourceFile(t, "elsewhere.pem", authority)
	recipeDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(recipeDir, "certs"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(recipeDir, "certs", "corp-root.pem")
	if err := os.Symlink(outsideFile, link); err != nil {
		t.Skipf("cannot make a symbolic link here: %v", err)
	}
	relative, err := addCertificate(recipeDir, source)
	if err != nil {
		t.Fatal(err)
	}
	if relative != "certs/corp-root-2.pem" {
		t.Errorf("relative = %s, want certs/corp-root-2.pem: a link was taken as the copy", relative)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link was replaced: %v", err)
	}
}
