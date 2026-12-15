package cli

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"frostroot/internal/pki"
	"frostroot/internal/recipe"
)

// maxCertificateFileBytes bounds a certificate file a page asks to copy: a
// bundle of every public root is under 250 KB.
const maxCertificateFileBytes = 1 << 20

// maxCertificateBaseLength is how much of the chosen file's name the copy
// keeps, leaving room under the recipe's limit for a "-2" when the name is
// taken.
const maxCertificateBaseLength = 56

// AddCertificate implements gui.Commands: the certificate authority in file,
// PEM or DER, is written as PEM into dir's certs/ folder, and the path the
// recipe names it by is returned. Nothing but the certificates is copied:
// each is parsed and written again, so that no other text, and no private
// key, reaches the recipe directory. The recipe is not changed; the page
// adds the path to the certificates answer, and the write checks it.
func (c *guiCommands) AddCertificate(dir, file string) (string, error) {
	return addCertificate(dir, file)
}

// addCertificate copies the certificates in file into recipeDir's certs/,
// under a name made from the file's, and returns the path relative to
// recipeDir. A file with the same certificates already there is used as
// it is.
func addCertificate(recipeDir, file string) (string, error) {
	if !filepath.IsAbs(file) {
		return "", fixable(fmt.Errorf("the certificate file %s is not an absolute path", file))
	}
	content, err := readCertificateSource(file)
	if err != nil {
		return "", err
	}
	base := certificateBaseName(file)
	for index := 1; index <= maxCertificateCopies; index++ {
		name := base
		if index > 1 {
			name += "-" + strconv.Itoa(index)
		}
		relative := path.Join(recipe.CertificatesDirName, name+".pem")
		target, err := certificateCopyPath(recipeDir, relative)
		if err != nil {
			return "", err
		}
		info, err := os.Lstat(target)
		switch {
		case errors.Is(err, os.ErrNotExist):
			return relative, writeCertificateCopy(recipeDir, relative, content)
		case err != nil:
			return "", fixable(err)
		case !info.Mode().IsRegular():
			// A link or anything else under the name is not read: it is
			// taken as another certificate, and the next name is tried.
			continue
		}
		existing, err := os.ReadFile(target)
		if err != nil {
			return "", fixable(err)
		}
		if bytes.Equal(existing, content) {
			return relative, nil
		}
	}
	return "", fixable(fmt.Errorf("%s already holds %d other certificates named after %s; remove the ones the recipe does not name", recipe.CertificatesDirName, maxCertificateCopies, filepath.Base(file)))
}

// maxCertificateCopies is how many files named after one chosen file a
// certs/ folder may hold before a copy is refused.
const maxCertificateCopies = 99

// readCertificateSource returns the certificates in file as PEM, one block
// each, re-encoded from what was parsed. A PEM file is read as the recipe's
// certificates are; a file without a PEM block is read as DER, which is what
// Windows exports as .cer. Anything else is refused.
func readCertificateSource(file string) ([]byte, error) {
	opened, err := os.Open(file)
	if err != nil {
		return nil, fixable(err)
	}
	defer func() { _ = opened.Close() }() // read only
	info, err := opened.Stat()
	if err != nil {
		return nil, fixable(err)
	}
	if !info.Mode().IsRegular() {
		return nil, fixable(fmt.Errorf("%s is not a file", file))
	}
	data, err := io.ReadAll(io.LimitReader(opened, maxCertificateFileBytes+1))
	if err != nil {
		return nil, fixable(err)
	}
	if len(data) > maxCertificateFileBytes {
		return nil, fixable(fmt.Errorf("%s is larger than %d bytes, which no certificate file is", file, maxCertificateFileBytes))
	}
	certificates, err := pki.ParseCertificates(data)
	switch {
	case err == nil:
		return pki.Concatenate(certificates), nil
	case !errors.Is(err, pki.ErrNoCertificate):
		return nil, fixable(fmt.Errorf("%s: %w", file, err))
	}
	parsed, err := x509.ParseCertificates(data)
	if err != nil || len(parsed) == 0 {
		return nil, fixable(fmt.Errorf("%s holds no certificate: it is neither PEM nor DER", file))
	}
	var converted []byte
	for _, certificate := range parsed {
		converted = append(converted, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificate.Raw})...)
	}
	return converted, nil
}

// certificateBaseName returns a name for the copy made from file's: its
// base name without the extension, with every character a recipe's
// certificate name does not take made a dash.
func certificateBaseName(file string) string {
	base := filepath.Base(file)
	base = strings.TrimSuffix(base, filepath.Ext(base))
	cleaned := strings.Map(func(character rune) rune {
		switch {
		case character >= 'a' && character <= 'z', character >= 'A' && character <= 'Z', character >= '0' && character <= '9', character == '.', character == '_', character == '-':
			return character
		}
		return '-'
	}, base)
	cleaned = strings.TrimLeft(cleaned, "._-")
	if len(cleaned) > maxCertificateBaseLength {
		cleaned = cleaned[:maxCertificateBaseLength]
	}
	if cleaned == "" {
		return "certificate"
	}
	return cleaned
}

// writeCertificateCopy writes content at relative under recipeDir, which
// must be a path the recipe's certificates take: inside the recipe
// directory, as recipe.Validate holds them. It is written to a temporary
// file and renamed, as every output is.
func writeCertificateCopy(recipeDir, relative string, content []byte) error {
	target, err := certificateCopyPath(recipeDir, relative)
	if err != nil {
		return err
	}
	if err := writeFileAtomically(target, string(content)); err != nil {
		return fixable(err)
	}
	return nil
}

// certificateCopyPath checks relative as a recipe's certificate path and
// returns where under recipeDir a copy of it is read and written, its
// directories created. A certs/ that is a link out of the recipe directory
// refuses the copy, as capture refuses it, rather than reading or writing
// wherever the link leads.
func certificateCopyPath(recipeDir, relative string) (string, error) {
	if err := recipe.CheckCertificatePath(relative); err != nil {
		return "", fixable(err)
	}
	target, err := recipe.PrepareFilePath(recipeDir, relative)
	if err != nil {
		return "", fixable(fmt.Errorf("writing %s: %w", relative, err))
	}
	return target, nil
}
