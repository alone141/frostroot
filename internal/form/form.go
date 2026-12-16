// Package form describes the questions init and edit ask, independent of how
// they are shown. The full-screen interface and the line-by-line one both
// render Fields; the answers travel as Values and become a recipe through
// ToRecipe. Adding a question is adding a Field here and mapping its key in
// FromRecipe and ToRecipe.
package form

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"frostroot/internal/distro"
	"frostroot/internal/recipe"
	"frostroot/internal/sources"
)

// Kind says how a field is answered.
type Kind int

// The kinds of field.
const (
	KindInput       Kind = iota // free text
	KindSelect                  // exactly one option
	KindMultiSelect             // any number of options
	KindConfirm                 // yes or no
	KindNote                    // text to read; nothing is answered
	// KindSearch is a list of package names, found by searching an index
	// or typed. Its answer is the text a KindInput would hold: names
	// separated by spaces. An interface that cannot search asks it as one.
	KindSearch
)

// NoteField returns a field that shows text on page and asks nothing: what
// capture found, before the questions it found it for.
func NoteField(page, title, text string) Field {
	return Field{Key: "note:" + page, Page: page, Kind: KindNote, Title: title, Description: text}
}

// Option is one choice of a Select or MultiSelect field.
type Option struct {
	Value       string // what the answer is, and what the recipe stores
	Label       string // how the choice is shown; Value when empty
	Description string // one line of explanation, or empty
}

// Field is one question.
type Field struct {
	Key  string // the Values key; stable, lowercase
	Page string // fields with the same page are shown together
	// Families are the families the field is asked for; none means every
	// one. Two fields may share a key when their families differ: each
	// family asks its release, and chooses its packages, its own way.
	Families []distro.Family
	// Targets are the targets the field is asked for, recipe.TargetWSL or
	// recipe.TargetDisk; none means both. Two fields may share a key when
	// their targets differ, as the image's name is described for each.
	Targets     []string
	Title       string
	Description string // one line under the title, or empty
	Kind        Kind
	Options     []Option           // Select and MultiSelect
	Filterable  bool               // long lists: typing narrows the options
	Validate    func(string) error // Input: nil when the text is acceptable
	Placeholder string             // Input: hint shown while empty
	OpenIndex   IndexOpener        // Search: opens the index to search; nil means there is none
	// Summaries says this field's index looks descriptions up one name at
	// a time rather than publishing them. It is declared rather than
	// discovered so that the field is the same height before the index has
	// loaded as after.
	Summaries bool
	// Sourced says this field's index covers the apt sources the recipe
	// adds, so that it is opened again when they change. PyPI is one index
	// whatever the recipe adds, and a field that said otherwise would throw
	// away a download of it every time a source was ticked.
	Sourced bool
	// NotPlain says the plain interface never asks this field: the
	// full-screen form, the window and the pages do. The plain interface
	// asks the same questions in the same order whatever is added, because
	// people pipe answers into it; such a field keeps its answer from the
	// recipe, or its default, there.
	NotPlain bool
}

// ForPlain returns fields without those the plain interface never asks.
func ForPlain(fields []Field) []Field {
	var plain []Field
	for _, field := range fields {
		if !field.NotPlain {
			plain = append(plain, field)
		}
	}
	return plain
}

// Variant is what decides which questions are asked: the family and the
// target a recipe is for.
type Variant struct {
	Family distro.Family
	Target string // recipe.TargetWSL or recipe.TargetDisk
}

// Targets returns the targets a recipe can name, in the order the form
// offers them.
func Targets() []string {
	return []string{recipe.TargetWSL, recipe.TargetDisk}
}

// BuildsDisk reports whether a disk image is built for the release of
// family, which is what decides whether the form offers one: a target
// offered for a release that cannot have it would only be refused after
// every other question.
func BuildsDisk(family distro.Family, release string) bool {
	return slices.Contains(distro.DiskVersions(family), release)
}

// WithoutDisk returns the target question as asked of a release no disk
// image is built for: without the disk image, and saying why it is
// missing.
func WithoutDisk(target Field) Field {
	target.Options = slices.DeleteFunc(slices.Clone(target.Options), func(option Option) bool {
		return option.Value == recipe.TargetDisk
	})
	target.Description = "A disk image is built for Ubuntu " + strings.Join(distro.DiskVersions(distro.Ubuntu), " or ")
	return target
}

// AskedFor reports whether the field is a question of variant: of its
// family and of its target.
func (f Field) AskedFor(variant Variant) bool {
	return f.askedForFamily(variant.Family) && f.askedForTarget(variant.Target)
}

func (f Field) askedForFamily(family distro.Family) bool {
	return len(f.Families) == 0 || slices.Contains(f.Families, family)
}

func (f Field) askedForTarget(target string) bool {
	return len(f.Targets) == 0 || slices.Contains(f.Targets, target)
}

// Fixed says which of the two choices that decide the other questions are
// made before the form opens. A fixed choice is not asked, and only the
// questions of what it chose remain.
type Fixed struct{ Family, Target bool }

// FieldsFor returns the questions left when the fixed choices are chosen's:
// without the question that makes a fixed choice, and without the fields of
// another family or target than the one it made. With both fixed, it is
// what the plain interface asks, which never asks either, because people
// pipe answers into it; capture's form fixes both too, and init's fixes the
// family with --distro and the target with --target.
func FieldsFor(fields []Field, chosen Variant, fixed Fixed) []Field {
	var asked []Field
	for _, field := range fields {
		switch {
		case field.Key == KeyDistro && fixed.Family, field.Key == KeyTarget && fixed.Target:
		case fixed.Family && !field.askedForFamily(chosen.Family):
		case fixed.Target && !field.askedForTarget(chosen.Target):
		default:
			asked = append(asked, field)
		}
	}
	return asked
}

// currentChoiceRules are the select fields whose answer a recipe may hold
// without the form offering it, each with the recipe's rule for it. The
// form offers the zones of zone1970.tab and twenty locales; a recipe may
// name any zone tzdata has, Etc/UTC or a link such as Europe/Amsterdam,
// and any locale glibc builds, and capture reads them off a machine.
var currentChoiceRules = map[string]func(string) error{
	KeyTimezone: recipe.CheckTimezone,
	KeyLocale:   recipe.CheckLocale,
}

// KeepCurrentChoices returns fields with the answer initial holds for a
// timezone or locale offered first among its options, marked as the
// current one, when the options lack it and the recipe's rule accepts it.
// Without it, edit and capture could not keep such a value: the plain
// interface refused it as unknown, and the full-screen select had no
// option to show it by and answered its first instead. fields is not
// changed.
func KeepCurrentChoices(fields []Field, initial Values) []Field {
	kept := slices.Clone(fields)
	for index, field := range kept {
		rule, isRuled := currentChoiceRules[field.Key]
		current := initial.String(field.Key)
		if field.Kind != KindSelect || !isRuled || current == "" || rule(current) != nil {
			continue
		}
		if slices.ContainsFunc(field.Options, func(option Option) bool { return option.Value == current }) {
			continue
		}
		kept[index].Options = slices.Concat([]Option{{Value: current, Label: current + " (current)"}}, field.Options)
	}
	return kept
}

// DisplayLabel returns the option's display text: Label, or Value when there
// is none.
func (o Option) DisplayLabel() string {
	if o.Label != "" {
		return o.Label
	}
	return o.Value
}

// The keys of the fields, which are also the keys of Values.
const (
	KeyImageName      = "image_name"
	KeyRelease        = "release"
	KeyUserName       = "user_name"
	KeySudo           = "sudo"
	KeyTimezone       = "timezone"
	KeyLocale         = "locale"
	KeySystemd        = "systemd"
	KeyStartAsRoot    = "start_as_root" // [wsl] default_user = "root"; the plain interface never asks it
	KeyPackages       = "packages"
	KeyOtherPackages  = "other_packages"
	KeyPythonPackages = "python_packages" // free text: PyPI names, separated by spaces or commas
	KeySources        = "sources"         // catalog source names
	KeyPPAs           = "ppas"            // free text: owner/name, separated by spaces or commas
	KeyCertificates   = "certificates"    // free text: PEM files beside the recipe, separated by spaces or commas
	// keyOriginalInclude is not a field: edit keeps the recipe's package
	// order here so an unchanged recipe is written back as it was.
	keyOriginalInclude = "original_include"
	// keyOriginalSources is not a field either: the recipe's sources as they
	// were, so hand-written ones survive an edit and the order is kept.
	keyOriginalSources = "original_sources"
	// keyOriginalRelease is the Ubuntu release those original sources were
	// written for, so an unedited catalog row can be resolved for a new one.
	keyOriginalRelease = "original_release"
	// keyOriginalCertificates is not a field either: certificate paths the
	// free-text field cannot hold, because a space or a comma in them would
	// split them, carried through an edit untouched.
	keyOriginalCertificates = "original_certificates"
	// keyPythonIndexURL is not a field either: [python] index_url is written
	// by hand, and the form must give it back unchanged rather than drop it
	// the first time someone runs frostroot edit.
	keyPythonIndexURL = "python_index_url"
	// KeyArchiveURL is not a field either: [archive] url, the mirror of
	// Ubuntu's archive the recipe names. No question asks it, so that answers
	// piped into the plain interface mean what they meant: init --mirror and
	// edit --mirror set it, and edit gives back what the recipe had.
	KeyArchiveURL = "archive_url"
	// KeyDistro is the family, such as "ubuntu": the full-screen form asks
	// it first thing, and the questions after it are that family's.
	KeyDistro = "distro"
	// keyOriginalDistro is not a field: [image] distro as the recipe wrote
	// it, so that a recipe which names its family keeps naming it, and one
	// that names none is written back without the line.
	keyOriginalDistro = "original_distro"
	// KeyTarget is the target, recipe.TargetWSL or recipe.TargetDisk: the
	// full-screen form asks it on the Image page, and the questions after
	// it are that target's.
	KeyTarget = "target"
	// keyOriginalTarget is not a field: [image] target as the recipe wrote
	// it, which keyOriginalDistro is to the family.
	keyOriginalTarget = "original_target"
	// KeyDiskSize is [disk] size, "" for the content and room to spare.
	KeyDiskSize = "disk_size"
)

// The pages fields are grouped on, in order.
const (
	// PageCaptured comes first and holds only what capture has to say; a
	// page with no fields is not shown, so init and edit never see it.
	PageCaptured = "Captured"
	PageImage    = "Image"
	PageUser     = "User"
	PageSystem   = "System"
	// PageDisk is a disk recipe's: its size and its formats.
	PageDisk = "Disk"
	// PageSources comes before PagePackages so that the packages of the
	// sources it adds are packages the picker can find: the index is opened
	// when the picker is reached, and it can only cover repositories the
	// answers already name. A recipe that adds none passes the page with
	// two keystrokes.
	PageSources  = "Sources"
	PagePackages = "Packages"
	PageTrust    = "Trust"
)

// Pages returns the page titles in order.
func Pages() []string {
	return []string{PageCaptured, PageImage, PageUser, PageSystem, PageDisk, PageSources, PagePackages, PageTrust}
}

// Host is what the form reads from the machine it runs on.
type Host struct {
	// ReadFile reads a file; os.ReadFile in production. It supplies the
	// timezone list and the host's own timezone.
	ReadFile func(name string) ([]byte, error)
	// WindowsTimezone returns the name of this Windows machine's timezone,
	// its registry key such as "Turkey Standard Time"; HostTimezone maps it
	// to an IANA zone. nil off Windows, where /etc/timezone decides, and ""
	// or an error leaves the decision to /etc/timezone too.
	WindowsTimezone func() (string, error)
	// RecipeDir is where the recipe lives, so that a field naming files
	// beside it can check them as they are typed; "" checks paths only.
	RecipeDir string
	// OpenIndex opens the package index of a release for the field that
	// searches it; nil means the form has none, and asks for names only.
	OpenIndex IndexOpener
	// OpenPythonIndex opens the PyPI project names for the field that
	// searches them; nil means the form has none. The release is passed and
	// ignored: PyPI is one index, whatever Ubuntu the image is.
	OpenPythonIndex IndexOpener
}

// The families and targets of the fields only one asks.
var (
	ubuntuOnly = []distro.Family{distro.Ubuntu}
	fedoraOnly = []distro.Family{distro.Fedora}
	wslOnly    = []string{recipe.TargetWSL}
	diskOnly   = []string{recipe.TargetDisk}
)

// Fields returns every question of every family, in the order they are
// asked: the family's own after the question that chooses it. FieldsFor
// picks one family's.
func Fields(host Host) []Field {
	return []Field{
		{
			Key: KeyImageName, Page: PageImage, Kind: KindInput, Targets: wslOnly,
			Title:       "Image name",
			Description: "Names the tarball and the WSL distribution",
			Placeholder: "lab",
			Validate:    recipe.CheckImageName,
		},
		{
			Key: KeyImageName, Page: PageImage, Kind: KindInput, Targets: diskOnly,
			Title:       "Image name",
			Description: "Names the disk image's files",
			Placeholder: "lab",
			Validate:    recipe.CheckImageName,
		},
		{
			Key: KeyDistro, Page: PageImage, Kind: KindSelect,
			Title:   "Distribution",
			Options: familyOptions(),
		},
		{
			Key: KeyRelease, Page: PageImage, Kind: KindSelect, Families: ubuntuOnly,
			Title:   "Ubuntu release",
			Options: releaseOptions(distro.Ubuntu),
		},
		{
			Key: KeyRelease, Page: PageImage, Kind: KindSelect, Families: fedoraOnly,
			Title:   "Fedora release",
			Options: releaseOptions(distro.Fedora),
		},
		{
			Key: KeyTarget, Page: PageImage, Kind: KindSelect,
			Title:   "Target",
			Options: targetOptions(),
		},
		{
			Key: KeyUserName, Page: PageUser, Kind: KindInput, Targets: wslOnly,
			Title:       "User name",
			Description: "The account WSL logs in as; it owns /home/<name>",
			Placeholder: "student",
			Validate:    recipe.CheckUserName,
		},
		{
			Key: KeyUserName, Page: PageUser, Kind: KindInput, Targets: diskOnly,
			Title:       "User name",
			Description: "The account you log in as; its password is set at the first boot",
			Placeholder: "student",
			Validate:    recipe.CheckUserName,
		},
		{
			Key: KeySudo, Page: PageUser, Kind: KindConfirm,
			Title:       "Passwordless sudo",
			Description: "Right for a lab image; a hardened server would say no",
		},
		{
			Key: KeyTimezone, Page: PageSystem, Kind: KindSelect, Filterable: true,
			Title: "Timezone",
			// The full-screen list starts in filter mode, where the filter
			// box takes the title's place, so the description names the
			// question too.
			Description: "Timezone: type to filter, for example \"ist\" for Europe/Istanbul, then Enter",
			Options:     timezoneOptions(host),
		},
		{
			Key: KeyLocale, Page: PageSystem, Kind: KindSelect,
			Title:   "Locale",
			Options: localeOptions(),
		},
		{
			Key: KeySystemd, Page: PageSystem, Kind: KindConfirm, Targets: wslOnly,
			Title:       "Boot with systemd",
			Description: "Needed for services, snapd and most tutorials",
		},
		{
			Key: KeyStartAsRoot, Page: PageSystem, Kind: KindConfirm, Targets: wslOnly, NotPlain: true,
			Title:       "Start as root",
			Description: "What an editor runs in it then has root's rights; your user is still made",
		},
		{
			Key: KeyDiskSize, Page: PageDisk, Kind: KindInput, Targets: diskOnly,
			Title:       "Disk size",
			Description: "The image file's size, such as 16G; empty sizes it to fit. Either way the root grows to fill the disk at the first boot",
			Placeholder: "to fit",
			Validate:    checkDiskSizeAnswer,
		},
		{
			Key: KeySources, Page: PageSources, Kind: KindMultiSelect, Families: ubuntuOnly,
			Title:       "Third-party apt sources",
			Description: "Repositories besides Ubuntu's archive; their signing keys are fetched and checked when the recipe is written",
			Options:     sourceOptions(),
		},
		{
			Key: KeyPPAs, Page: PageSources, Kind: KindInput, Families: ubuntuOnly,
			Title:       "Other PPAs",
			Description: "Launchpad PPAs as owner/name, separated by spaces or commas",
			Placeholder: "none",
			Validate:    checkPPAList,
		},
		{
			Key: KeyPackages, Page: PagePackages, Kind: KindMultiSelect, Filterable: true, Families: ubuntuOnly,
			Title:       "Packages",
			Description: "Space selects, Enter continues, / filters",
			Options:     catalogOptions(distro.Ubuntu),
		},
		{
			Key: KeyOtherPackages, Page: PagePackages, Kind: KindSearch, Families: ubuntuOnly,
			Title:       "Other packages",
			Description: "type to search the archive and the sources above, or a name; Space adds",
			Placeholder: "none",
			Validate:    checkPackageList,
			OpenIndex:   host.OpenIndex,
			Sourced:     true,
		},
		{
			Key: KeyPythonPackages, Page: PagePackages, Kind: KindSearch, Families: ubuntuOnly,
			Title:       "Python packages",
			Description: "type to search PyPI, or a name; installed into the image's virtual environment",
			Placeholder: "none",
			Validate:    checkPythonPackageList,
			OpenIndex:   host.OpenPythonIndex,
			Summaries:   true,
		},
		// Fedora's packages come from Fedora's own repositories, and its
		// Python packages are Fedora's python3-* ones: there is no PyPI field.
		{
			Key: KeyPackages, Page: PagePackages, Kind: KindMultiSelect, Filterable: true, Families: fedoraOnly,
			Title:       "Packages",
			Description: "Space selects, Enter continues, / filters",
			Options:     catalogOptions(distro.Fedora),
		},
		{
			Key: KeyOtherPackages, Page: PagePackages, Kind: KindSearch, Families: fedoraOnly,
			Title:       "Other packages",
			Description: "type to search Fedora's packages, or a name; Space adds",
			Placeholder: "none",
			Validate:    checkRPMList,
			OpenIndex:   host.OpenIndex,
		},
		{
			Key: KeyCertificates, Page: PageTrust, Kind: KindInput, Families: ubuntuOnly,
			Title:       "Certificate authorities",
			Description: "PEM files next to the recipe, separated by spaces or commas. The image trusts them, and so does the build: what a network that inspects TLS needs",
			Placeholder: "none",
			Validate:    checkCertificateList(host),
		},
	}
}

// checkCertificateList validates a free-text list of certificate files:
// the path rule always, and, when the host says where the recipe is, that
// each file is there and holds a certificate. A private key pasted in
// place of one is worth saying before the summary, not by build.
func checkCertificateList(host Host) func(string) error {
	return func(text string) error {
		paths := splitPackageList(text)
		for _, path := range paths {
			if err := recipe.CheckCertificatePath(path); err != nil {
				return err
			}
		}
		if host.RecipeDir == "" {
			return nil
		}
		if problems := recipe.CheckCertificateFiles(host.RecipeDir, paths); len(problems) > 0 {
			return errors.New(problems[0])
		}
		return nil
	}
}

// sourceOptions renders the source catalog as MultiSelect options.
func sourceOptions() []Option {
	var options []Option
	for _, entry := range sources.Catalog() {
		options = append(options, Option{
			Value:       entry.Name,
			Label:       entry.Title + "  " + entry.Description,
			Description: entry.Category,
		})
	}
	return options
}

// checkPPAList validates a free-text list of PPAs. An empty list is fine.
// Two PPAs whose source names would be the same are refused here: the
// recipe holds one source per name, so the second would otherwise be
// dropped on the way to the summary without anything being said.
func checkPPAList(text string) error {
	byName := map[string]string{}
	for _, ppa := range splitPackageList(text) {
		owner, name, err := sources.ParsePPA(ppa)
		if err != nil {
			return err
		}
		sourceName := sources.PPA(owner, name).Name
		identity := owner + "/" + name
		if other, taken := byName[sourceName]; taken && other != identity {
			return fmt.Errorf("%s and %s would both be called %q; the recipe can hold only one, so keep one of them", other, identity, sourceName)
		}
		byName[sourceName] = identity
	}
	return nil
}

// familyOptions lists the families frostroot builds, in the order the
// table gives them.
// targetOptions are the targets, each with what it makes.
func targetOptions() []Option {
	return []Option{
		{Value: recipe.TargetWSL, Label: "WSL", Description: "a tarball for wsl --import"},
		{Value: recipe.TargetDisk, Label: "Disk image", Description: "boots a PC or a VM, with Secure Boot"},
	}
}

// checkDiskSizeAnswer accepts an empty answer, which sizes the disk to fit,
// and otherwise what [disk] size accepts.
func checkDiskSizeAnswer(text string) error {
	if text == "" {
		return nil
	}
	return recipe.CheckDiskSize(text)
}

func familyOptions() []Option {
	var options []Option
	for _, family := range distro.Families() {
		options = append(options, Option{Value: string(family), Label: family.Name()})
	}
	return options
}

// releaseOptions lists the releases of a family that frostroot builds,
// marking an Ubuntu one past its standard support.
func releaseOptions(family distro.Family) []Option {
	var options []Option
	for _, version := range distro.SupportedVersions(family) {
		if family != distro.Ubuntu {
			options = append(options, Option{Value: version, Label: family.Name() + " " + version})
			continue
		}
		release, err := distro.Lookup(version, distro.SupportedArch)
		if err != nil {
			continue // SupportedVersions only lists what Lookup knows
		}
		option := Option{Value: version, Label: fmt.Sprintf("Ubuntu %s LTS (%s)", version, release.Suite)}
		if release.EndOfLife {
			option.Description = "past standard support: security fixes only with Ubuntu Pro"
		}
		options = append(options, option)
	}
	return options
}

// checkPackageList validates a free-text list of apt package names
// separated by spaces or commas. An empty list is fine.
func checkPackageList(text string) error {
	return checkNames(text, recipe.CheckPackageName)
}

// checkRPMList is the same for Fedora's package names, which may hold
// capitals and underscores (NetworkManager, perl-File-Temp): the rule a
// Fedora recipe's are validated by.
func checkRPMList(text string) error {
	return checkNames(text, recipe.CheckRPMName)
}

// checkNames reports the first name in text that check refuses.
func checkNames(text string, check func(string) error) error {
	for _, packageName := range splitPackageList(text) {
		if err := check(packageName); err != nil {
			return err
		}
	}
	return nil
}

// checkPythonPackageList reports the first PyPI name in text that a recipe
// cannot hold, or two names that are one project. recipe.Validate compares
// names as PEP 503 does, so flask-sqlalchemy beside flask.sqlalchemy was
// refused after the form's confirmation, with nothing written and the
// answers gone; here the answer can still be changed.
func checkPythonPackageList(text string) error {
	spellings := map[string]string{}
	for _, packageName := range splitPackageList(text) {
		if err := recipe.CheckPythonPackageName(packageName); err != nil {
			return err
		}
		normalized := recipe.NormalizePythonName(packageName)
		if earlier, listed := spellings[normalized]; listed {
			if earlier == packageName {
				return fmt.Errorf("%s is listed twice", packageName)
			}
			return fmt.Errorf("%s and %s are one PyPI project; keep one of them", earlier, packageName)
		}
		spellings[normalized] = packageName
	}
	return nil
}

// splitPackageList splits package names on commas and whitespace, as people
// type them for apt install.
func splitPackageList(text string) []string {
	return strings.FieldsFunc(text, func(character rune) bool {
		return character == ',' || character == ' ' || character == '\t' || character == '\n' || character == '\r'
	})
}
