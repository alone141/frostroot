package form

import (
	"fmt"
	"slices"
	"strings"

	"frostroot/internal/distro"
	"frostroot/internal/recipe"
	"frostroot/internal/sources"
)

// Values are the answers, by field key. Input and Select answers are strings,
// Confirm answers bools, MultiSelect answers []string.
type Values map[string]any

// String returns the string answer for key, or "".
func (v Values) String(key string) string {
	text, _ := v[key].(string)
	return text
}

// Bool returns the yes/no answer for key, or false.
func (v Values) Bool(key string) bool {
	answer, _ := v[key].(bool)
	return answer
}

// Strings returns the list answer for key, or nil.
func (v Values) Strings(key string) []string {
	list, _ := v[key].([]string)
	return list
}

// Sources returns the source list stored under key, or nil.
func (v Values) Sources(key string) []recipe.Source {
	list, _ := v[key].([]recipe.Source)
	return list
}

// Clone returns a copy that shares no lists with v.
func (v Values) Clone() Values {
	cloned := make(Values, len(v))
	for key, value := range v {
		switch list := value.(type) {
		case []string:
			cloned[key] = slices.Clone(list)
		case []recipe.Source:
			cloned[key] = slices.Clone(list)
		default:
			cloned[key] = value
		}
	}
	return cloned
}

// Defaults returns the answers init starts from: a lab image on Ubuntu's
// newest release, a student user with sudo, the host's timezone, systemd
// on, no packages, no extra sources. ForFamily turns them into another
// family's.
func Defaults(host Host) Values {
	return Values{
		KeyImageName:      "lab",
		KeyDistro:         string(distro.Ubuntu),
		KeyRelease:        distro.NewestVersion(distro.Ubuntu),
		KeyUserName:       "student",
		KeySudo:           true,
		KeyTimezone:       HostTimezone(host),
		KeyLocale:         "en_US.UTF-8",
		KeySystemd:        true,
		KeyStartAsRoot:    false,
		KeyPackages:       []string{},
		KeyOtherPackages:  "",
		KeyPythonPackages: "",
		KeyCertificates:   "",
		KeySources:        []string{},
		KeyPPAs:           "",
		KeyTarget:         recipe.TargetWSL,
		KeyDiskSize:       "",
	}
}

// Target returns the target the answers are for: WSL when they name none,
// as a recipe that names none is WSL's. A name frostroot does not know is
// returned as it is, for Validate to refuse.
func Target(values Values) string {
	if target := values.String(KeyTarget); target != "" {
		return target
	}
	return recipe.TargetWSL
}

// VariantOf returns the family and the target the answers are for.
func VariantOf(values Values) Variant {
	return Variant{Family: Family(values), Target: Target(values)}
}

// Family returns the family the answers are for: Ubuntu when they name
// none, as a recipe that names none is Ubuntu's. A name frostroot does not
// know is returned as it is, for Validate to refuse.
func Family(values Values) distro.Family {
	family, err := distro.FamilyOf(values.String(KeyDistro))
	if err != nil {
		return distro.Family(values.String(KeyDistro))
	}
	return family
}

// ForFamily returns the answers as they stand for family, for a form that
// starts on it or switches to it: the release becomes the family's newest
// unless it is already one of the family's, and the catalog selections keep
// the names the family's catalog has. The rest stands; what one family asks
// and another does not, ToRecipe leaves out.
func ForFamily(values Values, family distro.Family) Values {
	switched := values.Clone()
	switched[KeyDistro] = string(family)
	if !slices.Contains(distro.SupportedVersions(family), values.String(KeyRelease)) {
		switched[KeyRelease] = distro.NewestVersion(family)
	}
	switched[KeyPackages] = catalogSelections(family, values)
	return switched
}

// catalogSelections returns the names chosen in family's catalog: those
// the answers select that the catalog has, in their order. A name chosen in
// another family's catalog is not one of them, even when it is a package of
// this family too; the catalog shows what it offers.
func catalogSelections(family distro.Family, values Values) []string {
	selected := []string{}
	for _, name := range values.Strings(KeyPackages) {
		if InCatalog(family, name) {
			selected = append(selected, name)
		}
	}
	return selected
}

// FromRecipe returns the answers that describe imageRecipe, for edit.
// Packages in the family's catalog become selections; the rest go to the
// free-text field. Sources likewise: catalog entries become selections, PPAs
// go to the PPA field, and anything else is kept as it is. The recipe's own
// order is remembered so ToRecipe can keep it.
func FromRecipe(imageRecipe recipe.Recipe) Values {
	family, err := distro.FamilyOf(imageRecipe.Image.Distro)
	if err != nil {
		family = distro.Family(imageRecipe.Image.Distro) // Validate refuses it
	}
	catalogNames, otherNames := SplitPackages(family, imageRecipe.Packages.Include)
	catalogSources, ppas := SplitSources(imageRecipe.Sources)
	simpleCertificates, exoticCertificates := splitCertificatePaths(imageRecipe.CertificatePaths())
	timezone := imageRecipe.Locale.Timezone
	if timezone == "" {
		timezone = "UTC"
	}
	locale := imageRecipe.Locale.Lang
	if locale == "" {
		locale = "en_US.UTF-8"
	}
	return Values{
		KeyImageName:            imageRecipe.Image.Name,
		KeyDistro:               string(family),
		KeyRelease:              imageRecipe.Image.Release,
		KeyUserName:             imageRecipe.User.Name,
		KeySudo:                 imageRecipe.User.Sudo,
		KeyTimezone:             timezone,
		KeyLocale:               locale,
		KeySystemd:              imageRecipe.WSL.Systemd,
		KeyPackages:             catalogNames,
		KeyOtherPackages:        strings.Join(otherNames, " "),
		KeyPythonPackages:       strings.Join(imageRecipe.PythonPackages(), " "),
		KeySources:              catalogSources,
		KeyPPAs:                 strings.Join(ppas, " "),
		KeyCertificates:         strings.Join(simpleCertificates, " "),
		keyOriginalInclude:      slices.Clone(imageRecipe.Packages.Include),
		keyOriginalSources:      slices.Clone(imageRecipe.Sources),
		keyOriginalRelease:      imageRecipe.Image.Release,
		keyOriginalCertificates: exoticCertificates,
		keyPythonIndexURL:       imageRecipe.PythonIndexURL(),
		KeyArchiveURL:           imageRecipe.ArchiveURL(),
		KeyStartAsRoot:          imageRecipe.WSL.DefaultUser == recipe.RootUser,
		keyOriginalDistro:       imageRecipe.Image.Distro,
		KeyTarget:               imageRecipe.Target(),
		keyOriginalTarget:       imageRecipe.Image.Target,
		KeyDiskSize:             imageRecipe.DiskSize(),
	}
}

// ToRecipe turns answers into a recipe of their family and target. Fedora's
// has no apt sources, Python packages, certificate authorities or [archive],
// whatever
// answers to them an edit of an Ubuntu recipe carried into the switch, and
// keeps only the selections its own catalog offers. A WSL recipe has [wsl]
// and no [disk], and a disk recipe the other way round, whatever the
// switch between them carried. The caller still runs recipe.Validate on it
// before writing: the form checks each answer, this checks their
// combination.
func ToRecipe(values Values) recipe.Recipe {
	family := Family(values)
	userName := values.String(KeyUserName)
	imageRecipe := recipe.Recipe{
		Image: recipe.Image{Name: values.String(KeyImageName), Distro: recipeDistro(values), Release: values.String(KeyRelease), Arch: distro.SupportedArch, Target: recipeTarget(values)},
		User:  recipe.User{Name: userName, Sudo: values.Bool(KeySudo)},
		Locale: recipe.Locale{
			Lang:     values.String(KeyLocale),
			Timezone: values.String(KeyTimezone),
		},
		Packages: recipe.Packages{
			Include: MergePackages(catalogSelections(family, values), values.String(KeyOtherPackages), values.Strings(keyOriginalInclude)),
		},
	}
	if Target(values) == recipe.TargetDisk {
		imageRecipe.Disk = diskTable(values)
	} else {
		defaultUser := userName
		if values.Bool(KeyStartAsRoot) {
			defaultUser = recipe.RootUser
		}
		imageRecipe.WSL = recipe.WSL{Systemd: values.Bool(KeySystemd), DefaultUser: defaultUser}
	}
	if family == distro.Fedora {
		return imageRecipe
	}
	imageRecipe.Sources = mergeAnswerSources(values)
	imageRecipe.Python = pythonTable(values.String(KeyPythonPackages), values.String(keyPythonIndexURL))
	imageRecipe.Certificates = certificatesTable(certificatePaths(values))
	if Target(values) != recipe.TargetDisk {
		imageRecipe.Archive = archiveTable(values.String(KeyArchiveURL))
	}
	return imageRecipe
}

// archiveTable returns the [archive] table for a mirror's URL, or nil when
// there is none: a recipe that names no mirror keeps no table, and is
// written without one. A disk image is not built from the recipe's mirror
// yet, so a disk recipe has none either, and --mirror is only where its
// form's index comes from, as it was before there was a table.
func archiveTable(archiveURL string) *recipe.Archive {
	if archiveURL == "" {
		return nil
	}
	return &recipe.Archive{URL: archiveURL}
}

// recipeDistro is what [image] distro says: nothing for Ubuntu, so that an
// Ubuntu recipe init writes or edit rewrites is the bytes it always was,
// unless the recipe already named its family, which it then keeps doing.
func recipeDistro(values Values) string {
	name := values.String(KeyDistro)
	if name == string(distro.Ubuntu) && values.String(keyOriginalDistro) == "" {
		return ""
	}
	return name
}

// recipeTarget is what [image] target says: nothing for WSL, so that a WSL
// recipe init writes or edit rewrites is the bytes it always was, unless
// the recipe already named its target, which it then keeps doing.
func recipeTarget(values Values) string {
	name := values.String(KeyTarget)
	if name == recipe.TargetWSL && values.String(keyOriginalTarget) == "" {
		return ""
	}
	return name
}

// diskTable returns a disk recipe's [disk] table. It is always written, so
// that the recipe shows where the disk's settings go even when it takes
// every default. It names no formats: the raw image is the only one built
// so far.
func diskTable(values Values) *recipe.Disk {
	return &recipe.Disk{Size: values.String(KeyDiskSize)}
}

// certificatePaths returns every certificate the answers name: those the
// field could not hold, carried through, then those typed into it.
func certificatePaths(values Values) []string {
	return slices.Concat(values.Strings(keyOriginalCertificates), splitPackageList(values.String(KeyCertificates)))
}

// splitCertificatePaths divides certificate paths into those the free-text
// field can hold and those it cannot: a space or a comma in a path would
// split it, so such a path is carried through an edit rather than shown.
func splitCertificatePaths(paths []string) (simple, exotic []string) {
	for _, path := range paths {
		if strings.ContainsAny(path, " ,\t\n\r") {
			exotic = append(exotic, path)
		} else {
			simple = append(simple, path)
		}
	}
	return simple, exotic
}

// pythonTable returns the [python] table for an answer, or nil when it names
// no package: a recipe that asks for nothing keeps no table.
func pythonTable(answer, indexURL string) *recipe.Python {
	packages := splitPackageList(answer)
	if len(packages) == 0 {
		return nil
	}
	// index_url is written by hand and has no field of its own, so the form
	// gives back what the recipe had. A table with no packages keeps none of
	// it: there is nothing left for an index to resolve.
	return &recipe.Python{Include: packages, IndexURL: indexURL}
}

// certificatesTable returns the [certificates] table for the paths, or nil
// when there are none: a recipe that names no authority keeps no table.
func certificatesTable(certificatePaths []string) *recipe.Certificates {
	if len(certificatePaths) == 0 {
		return nil
	}
	return &recipe.Certificates{Include: certificatePaths}
}

// releaseSuite returns the code name of a release, or the release text
// itself when it is not one frostroot knows; Validate reports that.
func releaseSuite(release string) string {
	if known, err := distro.Lookup(release, distro.SupportedArch); err == nil {
		return known.Suite
	}
	return release
}

// startsAs is what the summary's User line adds for a recipe that starts as
// root, and nothing otherwise, so that every other summary reads as it did.
func startsAs(imageRecipe recipe.Recipe) string {
	if imageRecipe.WSL.DefaultUser == recipe.RootUser {
		return ", starts as root"
	}
	return ""
}

// Summary describes the answers in a few lines, for the page before the
// recipe is written. It is read from the recipe the answers make, so that
// it says what will be written: a Fedora image has no sources line, and no
// Python or certificates either, as its questions had none.
func Summary(values Values) string {
	imageRecipe := ToRecipe(values)
	family := Family(values)
	sudo := "no sudo"
	if imageRecipe.User.Sudo {
		sudo = "passwordless sudo"
	}
	systemd := "systemd off"
	if imageRecipe.WSL.Systemd {
		systemd = "systemd on"
	}
	packagesText := "none"
	if len(imageRecipe.Packages.Include) > 0 {
		packagesText = strings.Join(imageRecipe.Packages.Include, " ")
	}
	lines := []string{
		fmt.Sprintf("Image     %s, %s %s %s", imageRecipe.Image.Name, family.Name(), imageRecipe.Image.Release, distro.SupportedArch),
		fmt.Sprintf("User      %s, %s%s", imageRecipe.User.Name, sudo, startsAs(imageRecipe)),
		fmt.Sprintf("System    %s, %s, %s", imageRecipe.Locale.Timezone, imageRecipe.Locale.Lang, systemd),
	}
	// A WSL recipe's lines are what they were before there were disks.
	if imageRecipe.Target() == recipe.TargetDisk {
		lines[0] += ", disk image"
		lines[2] = fmt.Sprintf("System    %s, %s", imageRecipe.Locale.Timezone, imageRecipe.Locale.Lang)
		size := imageRecipe.DiskSize()
		if size == "" {
			size = "sized to fit"
		}
		lines = append(lines, fmt.Sprintf("Disk      %s, raw; the root grows to fill its disk", size))
	}
	// In the order the questions were asked, so the recap can be read
	// against the answers just given.
	if family != distro.Fedora {
		if archiveURL := imageRecipe.ArchiveURL(); archiveURL != "" {
			lines = append(lines, fmt.Sprintf("Archive   %s, used unverified", archiveURL))
		}
		sourcesText := "Ubuntu's archive only"
		if imageRecipe.ArchiveURL() != "" {
			sourcesText = "the archive's mirror only"
		}
		if len(imageRecipe.Sources) > 0 {
			var names []string
			for _, source := range imageRecipe.Sources {
				names = append(names, sources.Describe(source))
			}
			sourcesText = strings.Join(names, ", ")
		}
		lines = append(lines, fmt.Sprintf("Sources   %s", sourcesText))
	}
	lines = append(lines, fmt.Sprintf("Packages  %s", packagesText))
	if pythonPackages := imageRecipe.PythonPackages(); len(pythonPackages) > 0 {
		lines = append(lines, fmt.Sprintf("Python    %s", strings.Join(pythonPackages, " ")))
	}
	if paths := imageRecipe.CertificatePaths(); len(paths) > 0 {
		lines = append(lines, fmt.Sprintf("Certs     %s", strings.Join(paths, " ")))
	}
	return strings.Join(lines, "\n")
}

// SplitSources divides a recipe's sources into catalog entry names, PPAs
// as "owner/name", and the rest (hand-written sources), each in recipe
// order.
func SplitSources(recipeSources []recipe.Source) (catalogNames, ppas []string) {
	for _, source := range recipeSources {
		if _, isCatalog := sources.Lookup(source.Name); isCatalog {
			catalogNames = append(catalogNames, source.Name)
		} else if owner, name, isPPA := sources.PPAOf(source.URL); isPPA && source.Name == sources.PPA(owner, name).Name {
			ppas = append(ppas, owner+"/"+name)
		}
	}
	return catalogNames, ppas
}

func mergeAnswerSources(values Values) []recipe.Source {
	return MergeSources(values.Strings(KeySources), values.String(KeyPPAs), values.Sources(keyOriginalSources), releaseSuite(values.String(keyOriginalRelease)), releaseSuite(values.String(KeyRelease)))
}

// MergeSources returns the source list a recipe should carry: the
// hand-written sources of the original recipe, the selected catalog entries
// resolved for the release, and the PPAs typed, once each by name. Sources
// that were in the original recipe keep their place and their fields (a
// catalog entry the user edited by hand stays as edited); new ones follow.
// originalSuite is the code name those original sources were written for;
// an unedited catalog row is resolved again for releaseSuite.
func MergeSources(selected []string, ppasText string, original []recipe.Source, originalSuite, releaseSuite string) []recipe.Source {
	var wanted []recipe.Source
	for _, name := range selected {
		if entry, isCatalog := sources.Lookup(name); isCatalog {
			wanted = append(wanted, entry.Source(releaseSuite))
		}
	}
	for _, ppa := range splitPackageList(ppasText) {
		if owner, name, err := sources.ParsePPA(ppa); err == nil {
			wanted = append(wanted, sources.PPA(owner, name))
		}
	}
	wantedByName := map[string]bool{}
	for _, source := range wanted {
		wantedByName[source.Name] = true
	}
	var merged []recipe.Source
	listed := map[string]bool{}
	for _, source := range original {
		entry, isCatalog := sources.Lookup(source.Name)
		owner, name, isPPA := sources.PPAOf(source.URL)
		isRecognized := isCatalog || (isPPA && source.Name == sources.PPA(owner, name).Name)
		if (isRecognized && !wantedByName[source.Name]) || listed[source.Name] {
			continue // deselected, or a duplicate
		}
		if isCatalog && originalSuite != "" && source.Equal(entry.Source(originalSuite)) {
			listed[source.Name] = true
			merged = append(merged, entry.Source(releaseSuite))
			continue
		}
		listed[source.Name] = true
		merged = append(merged, source)
	}
	for _, source := range wanted {
		if !listed[source.Name] {
			listed[source.Name] = true
			merged = append(merged, source)
		}
	}
	return merged
}

// MergePackages returns the package list a recipe should carry: every
// selected catalog package and every name typed in otherPackages, once each.
// Names that were in originalInclude keep their original order, so editing a
// recipe without touching its packages leaves the list as it was; new names
// follow in selection order.
func MergePackages(selected []string, otherPackages string, originalInclude []string) []string {
	wanted := map[string]bool{}
	for _, packageName := range selected {
		wanted[packageName] = true
	}
	for _, packageName := range splitPackageList(otherPackages) {
		wanted[packageName] = true
	}
	merged := []string{}
	listed := map[string]bool{}
	add := func(packageName string) {
		if wanted[packageName] && !listed[packageName] {
			listed[packageName] = true
			merged = append(merged, packageName)
		}
	}
	for _, packageName := range originalInclude {
		add(packageName)
	}
	for _, packageName := range selected {
		add(packageName)
	}
	for _, packageName := range splitPackageList(otherPackages) {
		add(packageName)
	}
	return merged
}
