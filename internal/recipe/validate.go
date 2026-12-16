package recipe

import (
	"fmt"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"frostroot/internal/distro"
	"frostroot/internal/pgp"
	"frostroot/internal/pki"
)

// Patterns for the values Validate checks. Locale and timezone are
// interpolated into the provisioning script in internal/builder, so those two
// are a shell-injection boundary, not a cosmetic check: keep them strict, and
// neither may start with a dash.
var (
	// imageNamePattern: the image name becomes a file name and a WSL
	// distribution name.
	imageNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)
	userNamePattern  = regexp.MustCompile(`^[a-z_][a-z0-9_-]*$`)
	// packageNamePattern follows Debian policy: at least two characters,
	// lowercase letters, digits, + - and dot. No = / or :, so versions and
	// suites cannot be smuggled into the recipe.
	packageNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]+$`)
	// rpmNamePattern is a Fedora package name: capitals and underscores are
	// allowed (NetworkManager, perl-File-Temp), and still no whitespace, no
	// version operator, and neither dnf's @group nor a glob.
	rpmNamePattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)
	localePattern   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*\.[A-Za-z0-9-]+$`)
	timezonePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_+-]*(/[A-Za-z0-9][A-Za-z0-9_+-]*){0,2}$`)
	// pythonNamePattern is a PyPI distribution name as PEP 503 defines it.
	// The names reach a requirements file and pip's command line inside the
	// image, so, like the locale, this is an injection boundary: no version
	// specifier, extra, URL, path or space can pass it.
	pythonNamePattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._-]*[A-Za-z0-9])?$`)
	// pythonSeparators are the characters PEP 503 folds together when it
	// compares two distribution names.
	pythonSeparators = regexp.MustCompile(`[-_.]+`)
	// Source fields reach apt source lines and file names, so each is a
	// single token with no whitespace, brackets or slashes.
	sourceNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	suitePattern      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	componentPattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9.+-]*$`)
	// certificateNamePattern is the file name a certificate lands under in
	// /usr/local/share/ca-certificates. It reaches the provisioning script,
	// so it is an injection boundary like the locale.
	certificateNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	// diskSizePattern is a whole number of GiB or MiB, as mke2fs and
	// qemu-img read "16G" and "512M".
	diskSizePattern = regexp.MustCompile(`^[1-9][0-9]{0,6}[GM]$`)
)

// maxUserNameLength is the longest name useradd accepts.
const maxUserNameLength = 32

// MaxSourceNameLength keeps keyring file names short. Capture and the PPA
// namer hold to the same limit, so it is one constant rather than three.
const MaxSourceNameLength = 32

// maxPythonNameLength is the longest project name PyPI accepts.
const maxPythonNameLength = 100

// maxCertificateNameLength keeps certificate file names short.
const maxCertificateNameLength = 64

// Validate returns every problem with imageRecipe, one message per problem,
// or nil when there are none. It needs no network and no root. Whether the
// timezone and locale exist can only be checked inside the image, so build
// does that during provisioning.
func Validate(imageRecipe Recipe) []string {
	var problems []string
	addProblem := func(err error) {
		if err != nil {
			problems = append(problems, err.Error())
		}
	}
	addProblem(CheckImageName(imageRecipe.Image.Name))
	family, err := distro.FamilyOf(imageRecipe.Image.Distro)
	if err != nil {
		addProblem(err)
	} else if err := distro.Check(family, imageRecipe.Image.Release, imageRecipe.Image.Arch); err != nil {
		for _, checkErr := range splitJoinedError(err) {
			addProblem(checkErr)
		}
	}
	if family == distro.Fedora {
		problems = append(problems, fedoraUnsupported(imageRecipe)...)
	}
	problems = append(problems, targetProblems(imageRecipe)...)
	userName := imageRecipe.User.Name
	addProblem(CheckUserName(userName))
	if defaultUser := imageRecipe.WSL.DefaultUser; defaultUser != "" && defaultUser != userName && defaultUser != RootUser && imageRecipe.Target() == TargetWSL {
		problems = append(problems, fmt.Sprintf("wsl.default_user %q must be user.name %q, or %s", defaultUser, userName, RootUser))
	}
	if lang := imageRecipe.Locale.Lang; lang != "" {
		addProblem(CheckLocale(lang))
	}
	if timezone := imageRecipe.Locale.Timezone; timezone != "" {
		addProblem(CheckTimezone(timezone))
	}
	for _, packageName := range imageRecipe.Packages.Include {
		if family == distro.Fedora {
			addProblem(CheckRPMName(packageName))
		} else {
			addProblem(CheckPackageName(packageName))
		}
	}
	seenPythonNames := map[string]bool{}
	for _, packageName := range imageRecipe.PythonPackages() {
		if err := CheckPythonPackageName(packageName); err != nil {
			addProblem(err)
			continue
		}
		normalized := NormalizePythonName(packageName)
		if seenPythonNames[normalized] {
			problems = append(problems, fmt.Sprintf("python.include names %s twice", normalized))
		}
		seenPythonNames[normalized] = true
	}
	if indexURL := imageRecipe.PythonIndexURL(); indexURL != "" {
		addProblem(CheckPythonIndexURL(indexURL))
		// A recipe that asks for no package has no Python step, so a build
		// writes no [python] table and the lock never records the index. An
		// offline rebuild then compares the recipe's index_url with a lock
		// that has none and fails, with advice to build online again, which
		// writes the same lock. Only a hand-edited recipe gets here: the
		// form drops the table with the last package.
		if len(imageRecipe.PythonPackages()) == 0 {
			problems = append(problems, "python.index_url is set but python.include names no package: nothing would resolve from the index, and the lock would not record it")
		}
	}
	seenCertificateNames := map[string]bool{}
	for _, certificatePath := range imageRecipe.CertificatePaths() {
		if err := CheckCertificatePath(certificatePath); err != nil {
			addProblem(err)
			continue
		}
		name := CertificateName(certificatePath)
		if seenCertificateNames[name] {
			problems = append(problems, fmt.Sprintf("certificates.include: two files would both install as %s.crt", name))
		}
		seenCertificateNames[name] = true
	}
	if imageRecipe.Archive != nil {
		if err := CheckSourceURL(imageRecipe.Archive.URL); err != nil {
			problems = append(problems, fmt.Sprintf("archive: %v", err))
		}
		if imageRecipe.Target() == TargetDisk {
			problems = append(problems, "[archive] is for WSL recipes so far: a disk image cannot yet be built from the recipe's mirror. Remove [archive], and build with frostroot build --mirror URL from a faithful mirror of Ubuntu that holds 26.04")
		}
	}
	problems = append(problems, sourceProblems(imageRecipe, family)...)
	return problems
}

// sourceProblems names what is wrong with the recipe's [[sources]]: each
// one's fields, a name used twice, and a repository apt would be given
// twice. Apt takes two lines of one URL and suite for one source, and
// stops mmdebstrap's first update with "Conflicting values set for option
// Signed-By" when they name two keyrings, as two sources always do, or
// when one names a keyring and the other none, as the archive's pockets
// do. Components play no part in it. The archive is the recipe's [archive]
// when it names one. A --mirror is a build option this check cannot see, so
// a source on the mirror's URL passes here.
func sourceProblems(imageRecipe Recipe, family distro.Family) []string {
	var problems []string
	var archivePockets []string
	archiveURL, releaseSuite := "", ""
	if family == distro.Ubuntu {
		if release, err := distro.Lookup(imageRecipe.Image.Release, imageRecipe.Image.Arch); err == nil {
			archiveURL = release.ArchiveURL
			if mirrorURL := imageRecipe.ArchiveURL(); mirrorURL != "" {
				archiveURL = mirrorURL
			}
			archiveURL = strings.TrimRight(archiveURL, "/")
			releaseSuite = release.Suite
			archivePockets = []string{release.Suite, release.Suite + "-updates", release.Suite + "-security"}
		}
	}
	seenSourceNames := map[string]bool{}
	seenRepositories := map[[2]string]int{}
	for index, source := range imageRecipe.Sources {
		for _, err := range CheckSource(source) {
			problems = append(problems, fmt.Sprintf("sources[%d]: %v", index, err))
		}
		if seenSourceNames[source.Name] {
			problems = append(problems, fmt.Sprintf("sources[%d]: name %q is used twice", index, source.Name))
		}
		seenSourceNames[source.Name] = true
		// The build writes the URL without its trailing slashes and an
		// empty suite as the release's, so the comparison does too.
		sourceURL := strings.TrimRight(source.URL, "/")
		suite := source.SuiteFor(releaseSuite)
		if archiveURL != "" && sourceURL == archiveURL && slices.Contains(archivePockets, suite) {
			archiveName := "Ubuntu's archive"
			if imageRecipe.ArchiveURL() != "" {
				archiveName = "the mirror [archive] names"
			}
			problems = append(problems, fmt.Sprintf("sources[%d]: %s %s is %s, which every build already uses, and apt refuses it a second time with a key", index, sourceURL, suite, archiveName))
			continue
		}
		repository := [2]string{sourceURL, suite}
		if first, seen := seenRepositories[repository]; seen {
			problems = append(problems, fmt.Sprintf("sources[%d]: %s %s is sources[%d] again, and apt refuses one repository with two keys; name all its components in one source", index, sourceURL, suite, first))
			continue
		}
		seenRepositories[repository] = index
	}
	return problems
}

// CheckSource returns every problem with a source's fields, or nil. Whether
// the key file exists and is a key is CheckSourceKeys' job, since it needs
// the recipe directory.
func CheckSource(source Source) []error {
	var problems []error
	if !sourceNamePattern.MatchString(source.Name) || len(source.Name) > MaxSourceNameLength {
		problems = append(problems, fmt.Errorf("invalid source name %q (lowercase letters, digits and dashes; 1-%d characters)", source.Name, MaxSourceNameLength))
	}
	if err := CheckSourceURL(source.URL); err != nil {
		problems = append(problems, err)
	}
	if source.Suite != "" {
		if err := CheckSuite(source.Suite); err != nil {
			problems = append(problems, err)
		}
	}
	for _, component := range source.Components {
		if err := CheckComponent(component); err != nil {
			problems = append(problems, err)
		}
	}
	if err := CheckKeyPath(source.Key); err != nil {
		problems = append(problems, err)
	}
	return problems
}

// sourceURLMetacharacters are the characters a "deb" line cannot carry in a
// URL. Apt splits the line on whitespace — which for it includes the
// vertical tab and the form feed — reads options out of brackets, and takes
// "#" as a comment to the end of the line, wherever it sits. Any of them
// silently produces another source than the recipe names, or none at all.
//
// url.Parse already refuses the control characters here, so they are named
// for the reader and to keep the rule in one place rather than resting on
// net/url's policy; the space, the brackets and "#" are the ones it lets
// through. Percent-encoded forms such as %23 stay allowed: they reach apt
// still encoded, so the line stays one line.
const sourceURLMetacharacters = " \t\r\n\v\f[]#"

// CheckSourceURL reports why url cannot be an apt source URL, or nil: it
// must be http or https, written in lower case, with a host, none of the
// characters that would break the "deb" line it lands in, no query and no
// credentials.
func CheckSourceURL(sourceURL string) error {
	// The same rule as [python] index_url, for a stronger reason: a source
	// URL is written into the recipe, twice into the lock, and into
	// /etc/apt/sources.list inside the tarball everyone the image is handed
	// can read. Apt also clears the userinfo before it names its list
	// files, while AptListPrefix does not, so a URL carrying credentials
	// matches no index and the build fails after mmdebstrap has run.
	//
	// Credentials are looked for first: a URL that carries them and is
	// wrong in another way as well would otherwise be refused for the other
	// reason, quoting itself whole.
	if hasURLCredentials(sourceURL) {
		return fmt.Errorf("invalid source url %q (it carries credentials, which must not be committed in a recipe or shipped in the image)", RedactURL(sourceURL))
	}
	parsed, err := url.Parse(sourceURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || strings.ContainsAny(sourceURL, sourceURLMetacharacters) {
		return fmt.Errorf("invalid source url %q (expected http or https with no space, bracket or #, such as https://download.docker.com/linux/ubuntu)", RedactURL(sourceURL))
	}
	return checkURLAsWritten("source url", sourceURL, parsed)
}

// checkURLAsWritten reports why rawURL, which url.Parse read as parsed,
// is still not one apt or pip can fetch from, or nil, for what names it.
//
// url.Parse lowercases the scheme, but apt looks its method up by the name
// as written and has none called "HTTPS". And a query has nowhere to go:
// apt appends "/dists/..." after it and pip joins the project name into it,
// so neither fetches what the recipe meant. The query's text is not
// quoted, because a query is where a repository token usually goes.
func checkURLAsWritten(what, rawURL string, parsed *url.URL) error {
	if written := rawURL[:len(parsed.Scheme)]; written != parsed.Scheme {
		return fmt.Errorf("invalid %s (scheme %q must be written in lower case, as %q)", what, written, parsed.Scheme)
	}
	if parsed.RawQuery != "" || parsed.ForceQuery {
		return fmt.Errorf("invalid %s (it has a query, a \"?\" part, which apt and pip cannot append a path to)", what)
	}
	return nil
}

// RedactURL returns rawURL as a refusal may quote it: its userinfo
// redacted as RedactURLCredentials does, and everything after the first
// "?" or "#" replaced by "REDACTED", because a query is where a repository
// token usually goes and a fragment can hold one as well. A URL with
// neither is RedactURLCredentials'. It is for messages only: whether a URL
// carries credentials is RedactURLCredentials' answer, not this one's.
func RedactURL(rawURL string) string {
	redacted := RedactURLCredentials(rawURL)
	if cut := strings.IndexAny(redacted, "?#"); cut >= 0 {
		return redacted[:cut+1] + "REDACTED"
	}
	return redacted
}

// RedactURLCredentials returns rawURL with any userinfo replaced by
// "REDACTED", for messages and reports: a refusal that quoted the password
// would put it in a terminal, a CI log, or capture's report, which sits
// beside a recipe people commit. The whole userinfo goes, not only the
// password, because a token is as often the user name. A URL that carries
// no userinfo is returned as it is.
//
// The userinfo is found by its text first, whatever url.Parse makes of the
// URL: a password with a stray "%" or "/" in it is exactly what makes
// url.Parse fail, and one with "?" or "#" in it ends the authority there
// for net/url, which then reads no userinfo at all while apt still does.
func RedactURLCredentials(rawURL string) string {
	if start, end, found := textUserinfo(rawURL); found {
		return rawURL[:start] + "REDACTED" + rawURL[end:]
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.User == nil {
		return rawURL
	}
	parsed.User = url.User("REDACTED")
	return parsed.String()
}

// hasURLCredentials reports whether rawURL carries a userinfo: one apt
// would read, one url.Parse reads, or one that keeps url.Parse from reading
// the URL at all.
func hasURLCredentials(rawURL string) bool {
	if _, _, found := textUserinfo(rawURL); found {
		return true
	}
	parsed, err := url.Parse(rawURL)
	return err == nil && parsed.User != nil
}

// urlSchemePattern matches a scheme and the slashes after it. A scheme with
// no slash after it is not taken for one: in "user:secret@host/path" the
// "user:" is the start of a userinfo, not a scheme.
var urlSchemePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:/+`)

// textUserinfo finds the userinfo of rawURL by its text, as
// rawURL[start:end]: the wider of two readings, which both start where the
// authority does.
//
// Apt's: the authority runs to the first "/", and the last "@" before it
// ends user:password, whatever "?" or "#" stands in between. Any run of
// slashes after the scheme is skipped, not only "//", and text with no
// scheme is read as an authority from its start, so that "https:/u:p@host"
// and "u:p@host" are found too. Neither is a URL apt or pip can use, and
// both are refused, but the refusal must not quote them.
//
// And, for a URL url.Parse cannot read, unparsedUserinfo's: a password
// holding "/" ends apt's authority early.
func textUserinfo(rawURL string) (start, end int, found bool) {
	start = len(urlSchemePattern.FindString(rawURL))
	authority := rawURL[start:]
	if slash := strings.Index(authority, "/"); slash >= 0 {
		authority = authority[:slash]
	}
	if at := strings.LastIndex(authority, "@"); at >= 0 {
		end, found = start+at, true
	}
	if _, err := url.Parse(rawURL); err != nil {
		if fallbackStart, fallbackEnd, fallbackFound := unparsedUserinfo(rawURL); fallbackFound {
			if !found || fallbackStart < start {
				start = fallbackStart
			}
			end, found = max(end, fallbackEnd), true
		}
	}
	return start, end, found
}

// unparsedUserinfo finds, by its text, the userinfo of a URL url.Parse
// could not read: what lies between "://" and the last "@" before any
// query or fragment, as rawURL[start:end]. textUserinfo has apt's reading
// as well, which stops at the first "/" instead. Without the structure a parse
// gives, the last "@" is the one that ends a userinfo whose password holds
// "/" or "@" itself; for a URL that is refused anyway, hiding a host along
// with the secret is the better mistake. Text with no "://" is not a URL.
func unparsedUserinfo(rawURL string) (start, end int, found bool) {
	schemeEnd := strings.Index(rawURL, "://")
	if schemeEnd < 0 {
		return 0, 0, false
	}
	start = schemeEnd + len("://")
	authorityAndPath := rawURL[start:]
	if queryStart := strings.IndexAny(authorityAndPath, "?#"); queryStart >= 0 {
		authorityAndPath = authorityAndPath[:queryStart]
	}
	at := strings.LastIndex(authorityAndPath, "@")
	if at < 0 {
		return 0, 0, false
	}
	return start, start + at, true
}

// CheckComponent reports why component cannot be an apt component, or nil.
// Capture needs it one name at a time: it reads the components of several
// copies of one source, and a name it cannot express should be left out
// rather than spoil the rest.
func CheckComponent(component string) error {
	if !componentPattern.MatchString(component) {
		return fmt.Errorf("invalid component %q (lowercase letters, digits, dot, plus, dash)", component)
	}
	return nil
}

// CheckSuite reports why suite cannot be an apt suite, or nil. An offline
// build needs it for the suites of the deb lines a lock records.
func CheckSuite(suite string) error {
	if !suitePattern.MatchString(suite) {
		return fmt.Errorf("invalid suite %q (letters, digits, dot, dash, underscore)", suite)
	}
	return nil
}

// CheckPythonIndexURL reports why indexURL cannot be the [python] index_url,
// or nil. It must be https with a host: PyPI has no package signing, so TLS
// is the only thing standing between the resolve and whatever answers, and
// the hashes that first resolve writes into the lock are then pinned
// forever. It must carry no credentials either, because a recipe is a file
// people commit and review, and, like a source URL, no query and no scheme
// in upper case.
func CheckPythonIndexURL(indexURL string) error {
	// Credentials first, for the reason CheckSourceURL gives.
	if hasURLCredentials(indexURL) {
		return fmt.Errorf("invalid python index_url %q (it carries credentials, which must not be committed in a recipe)", RedactURL(indexURL))
	}
	parsed, err := url.Parse(indexURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || strings.ContainsAny(indexURL, sourceURLMetacharacters) {
		return fmt.Errorf("invalid python index_url %q (expected https with no space or #, such as https://nexus.example.com/repository/pypi/simple)", RedactURL(indexURL))
	}
	return checkURLAsWritten("python index_url", indexURL, parsed)
}

// CheckKeyPath reports why keyPath cannot name a key file in the recipe
// directory, or nil: it must be relative and stay inside the directory.
func CheckKeyPath(keyPath string) error {
	if !insideRecipeDirectory(keyPath) {
		return fmt.Errorf("invalid key path %q (a relative path inside the recipe directory, such as keys/docker.asc)", keyPath)
	}
	return nil
}

// insideRecipeDirectory reports whether value names a file the build may
// read from beside the recipe: relative, and not a way out of the directory.
func insideRecipeDirectory(value string) bool {
	if value == "" || filepath.IsAbs(value) || strings.ContainsAny(value, "\\\x00") {
		return false
	}
	cleaned := path.Clean(filepath.ToSlash(value))
	return !strings.HasPrefix(cleaned, "/") && !strings.HasPrefix(cleaned, "../") && cleaned != ".." && cleaned != "."
}

// CheckCertificatePath reports why certificatePath cannot name a certificate
// file in the recipe directory, or nil. Same rule as a source's key, and one
// more: the file's name becomes a file name inside the image, and reaches
// the provisioning script.
func CheckCertificatePath(certificatePath string) error {
	if !insideRecipeDirectory(certificatePath) {
		return fmt.Errorf("invalid certificate path %q (a relative path inside the recipe directory, such as certs/corp-root.pem)", certificatePath)
	}
	name := CertificateName(certificatePath)
	if !certificateNamePattern.MatchString(name) || len(name) > maxCertificateNameLength {
		return fmt.Errorf("invalid certificate file name %q in %q (letters, digits, dot, dash and underscore; 1-%d characters)", name, certificatePath, maxCertificateNameLength)
	}
	return nil
}

// CertificatesDirName is where recipe directories keep certificate files,
// as keys/ holds signing keys. Nothing requires it — any relative path
// inside the recipe directory is valid — but capture and the docs use it.
const CertificatesDirName = "certs"

// CertificateName is what a certificate file is called in the image, without
// the .crt that update-ca-certificates requires: the file's base name
// without its extension, so certs/corp-root.pem becomes corp-root.
func CertificateName(certificatePath string) string {
	base := path.Base(path.Clean(filepath.ToSlash(certificatePath)))
	return strings.TrimSuffix(base, path.Ext(base))
}

// CertificateInstallFileName is the file name a certificate lands under in
// /usr/local/share/ca-certificates: the first certificate of a file keeps
// CertificateName plus .crt; later ones get -2, -3 and so on. index is
// zero-based inside that file.
func CertificateInstallFileName(certificatePath string, index int) string {
	name := CertificateName(certificatePath)
	if index == 0 {
		return name + ".crt"
	}
	return name + "-" + strconv.Itoa(index+1) + ".crt"
}

// CertificatePath returns the absolute path of a recipe's certificate file.
func CertificatePath(recipeDir, certificatePath string) string {
	return filepath.Join(recipeDir, filepath.FromSlash(certificatePath))
}

// CheckCertificateFiles checks that every certificate the recipe names
// exists under recipeDir and holds at least one certificate, one problem per
// failing file. Validate cannot do this: it has no directory.
func CheckCertificateFiles(recipeDir string, certificatePaths []string) []string {
	var problems []string
	takenFileNames := map[string]string{}
	for _, certificatePath := range certificatePaths {
		if CheckCertificatePath(certificatePath) != nil {
			continue // already reported by Validate
		}
		data, err := ReadCertificateFile(recipeDir, certificatePath)
		if err != nil {
			problems = append(problems, fmt.Sprintf("certificate %s: %v", certificatePath, err))
			continue
		}
		certificates, err := pki.ParseCertificates(data)
		if err != nil {
			problems = append(problems, fmt.Sprintf("certificate %s: %v", certificatePath, err))
			continue
		}
		for index := range certificates {
			fileName := CertificateInstallFileName(certificatePath, index)
			if owner, taken := takenFileNames[fileName]; taken {
				problems = append(problems, fmt.Sprintf("certificate %s and %s would both install as %s", owner, certificatePath, fileName))
				continue
			}
			takenFileNames[fileName] = certificatePath
		}
	}
	return problems
}

// CheckSourceKeys checks that every source's key file exists under
// recipeDir and holds an OpenPGP public key, one problem per failing
// source. Validate cannot do this: it has no directory.
func CheckSourceKeys(recipeDir string, sources []Source) []string {
	var problems []string
	for _, source := range sources {
		if CheckKeyPath(source.Key) != nil {
			continue // already reported by Validate
		}
		data, err := ReadKeyFile(recipeDir, source.Key)
		if err != nil {
			problems = append(problems, fmt.Sprintf("source %s: key file %s: %v", source.Name, source.Key, err))
			continue
		}
		if _, err := pgp.ParsePublicKey(data); err != nil {
			problems = append(problems, fmt.Sprintf("source %s: key file %s: %v", source.Name, source.Key, err))
		}
	}
	return problems
}

// KeyPath returns the absolute path of a source's key file.
func KeyPath(recipeDir string, source Source) string {
	return filepath.Join(recipeDir, filepath.FromSlash(source.Key))
}

// CheckImageName reports why name cannot be an image name, or nil. The name
// becomes a file name and a WSL distribution name.
func CheckImageName(name string) error {
	if !imageNamePattern.MatchString(name) || len(name) > maxImageNameLength {
		return fmt.Errorf("invalid image name %q (letters, digits, dot, dash, underscore; 1-%d characters)", name, maxImageNameLength)
	}
	return nil
}

// maxImageNameLength bounds the image's name, which names the output file
// and, for a disk, is the machine's host name, which Linux takes up to 64
// characters of. A longer one failed only once the image was placed.
const maxImageNameLength = 64

// hostNamePattern is a host name systemd accepts as it is: labels of
// letters, digits and dashes, neither starting nor ending with a dash,
// joined by single dots.
var hostNamePattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)*$`)

// reservedAccountNames are the users and groups an Ubuntu or Fedora base
// system already has: Debian's base-passwd, the accounts systemd and apt
// add, and Fedora's setup package. useradd --user-group refuses each of
// them minutes into a build, after the bootstrap.
var reservedAccountNames = []string{
	"_apt", "adm", "audio", "backup", "bin", "cdrom", "crontab", "daemon", "dialout", "dip", "disk", "fax",
	"floppy", "ftp", "games", "gnats", "halt", "input", "irc", "kmem", "kvm", "list", "lp", "mail", "man",
	"messagebus", "netdev", "news", "nobody", "nogroup", "operator", "plugdev", "proxy", "render", "sasl",
	"shadow", "shutdown", "src", "staff", "sudo", "sync", "sys", "syslog", "systemd-journal", "systemd-network",
	"systemd-resolve", "systemd-timesync", "tape", "tss", "tty", "users", "utmp", "uucp", "uuidd", "video",
	"voice", "wheel", "www-data",
}

// CheckUserName reports why name cannot be the image's user, or nil.
func CheckUserName(name string) error {
	if name == "root" || CheckAccountName(name) != nil {
		return fmt.Errorf("invalid user name %q (lowercase letters, digits, - and _; 1-%d chars; not root)", name, maxUserNameLength)
	}
	if slices.Contains(reservedAccountNames, name) {
		return fmt.Errorf("invalid user name %q: the base system already has a user or group of that name, and the build could not create it", name)
	}
	return nil
}

// CheckAccountName reports why name is not an account name of the shape a
// recipe's user has, or nil: the pattern and the length CheckUserName holds
// a user to, without its refusal of root and of the base system's names.
// import holds the default user an image's wsl.conf names to it, because
// that name, read out of the image, goes into a command line.
func CheckAccountName(name string) error {
	if !userNamePattern.MatchString(name) || len(name) > maxUserNameLength {
		return fmt.Errorf("invalid user name %q (lowercase letters, digits, - and _; 1-%d chars)", name, maxUserNameLength)
	}
	return nil
}

// CheckLocale reports why lang is not an acceptable locale, or nil. Whether
// the locale exists can only be checked inside the image.
func CheckLocale(lang string) error {
	if !localePattern.MatchString(lang) {
		return fmt.Errorf("invalid locale lang %q (expected e.g. en_US.UTF-8)", lang)
	}
	return nil
}

// CheckTimezone reports why timezone is not an acceptable IANA zone name, or
// nil. Whether the zone exists can only be checked inside the image.
func CheckTimezone(timezone string) error {
	if !timezonePattern.MatchString(timezone) {
		return fmt.Errorf("invalid timezone %q (expected e.g. UTC or Europe/Istanbul)", timezone)
	}
	return nil
}

// CheckPackageName reports why name is not an apt package name, or nil.
func CheckPackageName(name string) error {
	if !packageNamePattern.MatchString(name) {
		return fmt.Errorf("invalid package name %q (apt package names only; versions belong in the lock)", name)
	}
	// Apt reads a name ending in "-" as one to remove, says so in a line
	// nobody reads, and exits 0, so a typo such as "openssh-server-" would
	// build an image without the package, or without one something else
	// needs. A trailing "+" is a name of its own, such as g++.
	if strings.HasSuffix(name, "-") {
		return fmt.Errorf("invalid package name %q: apt reads a trailing \"-\" as \"remove this package\"", name)
	}
	return nil
}

// CheckRPMName reports why name is not a Fedora package name, or nil.
func CheckRPMName(name string) error {
	if !rpmNamePattern.MatchString(name) {
		return fmt.Errorf("invalid package name %q (Fedora package names only; versions belong in the lock)", name)
	}
	return nil
}

// fedoraUnsupported names what a Fedora recipe asks for that frostroot
// builds for Ubuntu only so far: extra repositories, Python packages and
// certificate authorities each need a Fedora way of their own, and a mirror
// of Ubuntu's archive is nothing a Fedora build reads.
func fedoraUnsupported(imageRecipe Recipe) []string {
	var problems []string
	if len(imageRecipe.Sources) > 0 {
		problems = append(problems, "[[sources]] are apt repositories, for Ubuntu recipes; a Fedora recipe installs from Fedora's own repositories only")
	}
	if imageRecipe.Python != nil {
		problems = append(problems, "[python] is for Ubuntu recipes so far; for a Fedora image, name Fedora's python3-* packages in [packages]")
	}
	if imageRecipe.Certificates != nil {
		problems = append(problems, "[certificates] is for Ubuntu recipes so far")
	}
	if imageRecipe.Archive != nil {
		problems = append(problems, "[archive] names a mirror of Ubuntu's archive, for Ubuntu recipes; a Fedora recipe installs from Fedora's own mirrors")
	}
	return problems
}

// targetProblems names what is wrong with the target and with what the
// recipe says that its target cannot use: [disk] in a WSL recipe, and a
// [wsl] that says anything in a disk recipe, which has no wsl.conf to write
// it to. A WSL recipe with no [wsl] table reads as one whose settings are
// all off, so an empty table and an absent one are the same here.
func targetProblems(imageRecipe Recipe) []string {
	switch imageRecipe.Target() {
	case TargetWSL:
		if imageRecipe.Disk != nil {
			return []string{fmt.Sprintf("[disk] is for disk recipes; set target = %q in [image] to build a disk image", TargetDisk)}
		}
		return nil
	case TargetDisk:
	default:
		return []string{fmt.Sprintf("invalid image.target %q (%q or %q)", imageRecipe.Image.Target, TargetWSL, TargetDisk)}
	}
	var problems []string
	if imageRecipe.WSL != (WSL{}) {
		problems = append(problems, "[wsl] is for WSL recipes: a disk image has no wsl.conf, so remove the table")
	}
	// A disk's /etc/hostname is its image's name, written as it is, and
	// systemd boots with another name than one it does not accept.
	if name := imageRecipe.Image.Name; imageNamePattern.MatchString(name) && !hostNamePattern.MatchString(name) {
		problems = append(problems, fmt.Sprintf("image name %q is a disk's host name, and a host name has no underscore, double dot, or leading or trailing dot or dash", name))
	}
	// An Ubuntu release frostroot makes no disk of: the boot chain and the
	// first boot were measured on the releases that build one. A Fedora
	// disk is not built yet, and validate said ok of a recipe build then
	// refused.
	if family, err := distro.FamilyOf(imageRecipe.Image.Distro); err == nil {
		switch family {
		case distro.Ubuntu:
			if release, err := distro.Lookup(imageRecipe.Image.Release, imageRecipe.Image.Arch); err == nil && !release.BuildsDisks() {
				problems = append(problems, fmt.Sprintf("a disk image is built for Ubuntu %s, not %s", orList(distro.DiskVersions(distro.Ubuntu)), imageRecipe.Image.Release))
			}
		case distro.Fedora:
			problems = append(problems, fmt.Sprintf("a Fedora disk image comes in a later version of frostroot; a disk image is built for Ubuntu %s", orList(distro.DiskVersions(distro.Ubuntu))))
		}
	}
	if size := imageRecipe.DiskSize(); size != "" {
		if err := CheckDiskSize(size); err != nil {
			problems = append(problems, err.Error())
		}
	}
	// CheckDiskFormat refuses every name until a format besides the raw
	// image is built, so a name given twice is refused twice. The version
	// that builds one checks for nil here, and for a name given twice.
	for _, format := range imageRecipe.DiskFormats() {
		problems = append(problems, CheckDiskFormat(format).Error())
	}
	return problems
}

// The sizes [disk] size may name, in MiB: the EFI system partition alone
// is 512 MiB, and GPT and ext4 are comfortable far beyond the largest.
const (
	minDiskSizeMiB = 1024
	maxDiskSizeMiB = 64 * 1024 * 1024
)

// DiskSizeBytes returns [disk] size in bytes: a whole number of GiB or MiB,
// "16G" or "4096M", binary as mke2fs and qemu-img read them.
func DiskSizeBytes(size string) (int64, error) {
	if !diskSizePattern.MatchString(size) {
		return 0, fmt.Errorf("invalid disk.size %q (a whole number of GiB or MiB, such as \"16G\" or \"4096M\")", size)
	}
	// The pattern allows seven digits at most, so this cannot overflow.
	mebibytes, err := strconv.ParseInt(size[:len(size)-1], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid disk.size %q: %w", size, err)
	}
	if strings.HasSuffix(size, "G") {
		mebibytes *= 1024
	}
	if mebibytes < minDiskSizeMiB || mebibytes > maxDiskSizeMiB {
		return 0, fmt.Errorf("disk.size %q is out of range: 1G to 64T, as the EFI system partition alone takes 512M", size)
	}
	return mebibytes * 1024 * 1024, nil
}

// CheckDiskSize reports why size cannot be [disk] size, or nil.
func CheckDiskSize(size string) error {
	_, err := DiskSizeBytes(size)
	return err
}

// CheckDiskFormat reports why format cannot be in [disk] formats: no format
// besides the raw image is built yet, and a recipe that asked for one
// built, exited 0 and wrote no such file. It never returns nil.
func CheckDiskFormat(format string) error {
	switch format {
	case DiskFormatQcow2, "vhdx":
		return fmt.Errorf("disk.formats: %s comes in a later version of frostroot; this one writes the raw image only, so leave formats out", format)
	}
	return fmt.Errorf("invalid disk.formats entry %q: this version of frostroot writes the raw image only, so leave formats out", format)
}

// CheckPythonPackageName reports why name is not a PyPI distribution name, or
// nil. A version specifier, an extra such as requests[socks], a URL or a path
// all fail here rather than reaching pip, because the recipe says what to
// install and the lock says which version it was.
func CheckPythonPackageName(name string) error {
	if !pythonNamePattern.MatchString(name) || len(name) > maxPythonNameLength {
		return fmt.Errorf("invalid python package name %q (PyPI names only, 1-%d characters; versions belong in the lock)", name, maxPythonNameLength)
	}
	return nil
}

// NormalizePythonName returns name as PEP 503 compares it: lowercase, with
// every run of dots, dashes and underscores folded to one dash. PyPI treats
// Flask_SQLAlchemy, flask-sqlalchemy and Flask.SQLAlchemy as one project, and
// so must the recipe, the lock and everything that matches them up.
func NormalizePythonName(name string) string {
	return strings.ToLower(pythonSeparators.ReplaceAllString(name, "-"))
}

// splitJoinedError returns the errors combined by errors.Join, or err itself
// when it is not a joined error.
func splitJoinedError(err error) []error {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		return joined.Unwrap()
	}
	return []error{err}
}

// RootUser is the one account besides the recipe's own that
// wsl.default_user may name: a lab whose tools must run as root, such as
// an editor's build that installs into /usr, starts as root, and the
// recipe's user is still made, with its home and its sudo.
const RootUser = "root"

// DefaultUser returns the account WSL logs in as.
func DefaultUser(imageRecipe Recipe) string {
	if imageRecipe.WSL.DefaultUser != "" {
		return imageRecipe.WSL.DefaultUser
	}
	return imageRecipe.User.Name
}

// orList renders choices the way a sentence offers them: "24.04", "24.04 or
// 26.04", "22.04, 24.04 or 26.04".
func orList(choices []string) string {
	switch len(choices) {
	case 0:
		return ""
	case 1:
		return choices[0]
	}
	return strings.Join(choices[:len(choices)-1], ", ") + " or " + choices[len(choices)-1]
}
