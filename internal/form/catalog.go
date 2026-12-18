package form

import (
	"slices"

	"frostroot/internal/distro"
)

// Entry is one package the form offers by name.
type Entry struct {
	Category    string
	Name        string // the package name, as apt or dnf takes it
	Description string // what it is for, in a few words
}

// ubuntuCatalog lists the packages init offers for Ubuntu, grouped by
// category in the order they are shown. Every name exists in all supported
// Ubuntu releases, which TestIntegrationCatalogExistsInEveryRelease checks
// against each release's archive.
var ubuntuCatalog = []Entry{
	{"C/C++", "build-essential", "gcc, g++, make and the C library headers"},
	{"C/C++", "cmake", "cross-platform build system"},
	{"C/C++", "gdb", "the GNU debugger"},
	{"C/C++", "pkg-config", "compiler and linker flags for installed libraries"},
	{"C/C++", "clang", "the LLVM C/C++ compiler"},
	{"C/C++", "clang-format", "source code formatter"},
	{"C/C++", "valgrind", "memory error detector and profiler"},
	{"C/C++", "ninja-build", "small, fast build tool CMake can drive"},
	{"C/C++", "clang-tidy", "clang-based C++ linter"},
	{"C/C++", "lldb", "the LLVM debugger"},
	{"C/C++", "ccache", "compiler cache for faster rebuilds"},
	{"C/C++", "meson", "build system that drives ninja"},
	{"C/C++", "autoconf", "configure script generator"},
	{"C/C++", "automake", "Makefile.in generator"},
	{"C/C++", "libtool", "shared library build support"},
	{"C/C++", "cppcheck", "static analysis for C and C++"},
	{"C/C++", "lcov", "code coverage reports from gcov"},
	{"C/C++", "doxygen", "documentation from source comments"},
	{"Python", "python3", "the interpreter"},
	{"Python", "python3-pip", "package installer (use a venv on 24.04 and later)"},
	{"Python", "python3-venv", "virtual environments"},
	{"Python", "ipython3", "interactive shell"},
	{"Python", "python3-dev", "headers for building C extensions"},
	{"Python", "pipx", "Python applications in their own venvs"},
	{"Python", "python3-pytest", "the pytest test framework"},
	{"Version control", "git", "distributed version control"},
	{"Version control", "git-lfs", "large file storage for git"},
	{"Version control", "tig", "text-mode interface for git"},
	{"Version control", "subversion", "Apache Subversion (svn)"},
	{"Version control", "mercurial", "Mercurial (hg)"},
	{"Editors", "vim", "Vi IMproved"},
	{"Editors", "nano", "small, friendly editor"},
	{"Editors", "emacs-nox", "Emacs without X"},
	{"Editors", "neovim", "Vim-based editor (nvim)"},
	{"Editors", "micro", "terminal editor with familiar keys"},
	{"Tools", "curl", "transfer URLs from the command line"},
	{"Tools", "wget", "download files"},
	{"Tools", "htop", "interactive process viewer"},
	{"Tools", "tmux", "terminal multiplexer"},
	{"Tools", "tree", "directory listing as a tree"},
	{"Tools", "unzip", "extract zip archives"},
	{"Tools", "jq", "command-line JSON processor"},
	{"Tools", "rsync", "fast file synchronization"},
	{"Tools", "openssh-client", "ssh, scp and sftp"},
	{"Tools", "zip", "create zip archives"},
	{"Tools", "zstd", "Zstandard compression"},
	{"Tools", "xz-utils", "xz compression"},
	{"Tools", "ripgrep", "fast recursive search (rg)"},
	{"Tools", "fd-find", "fast, friendly find (run as fdfind)"},
	{"Tools", "fzf", "fuzzy finder"},
	{"Tools", "bat", "cat with syntax highlighting (run as batcat)"},
	{"Tools", "ncdu", "disk usage browser"},
	{"Tools", "shellcheck", "shell script linter"},
	{"Tools", "strace", "trace system calls"},
	{"Tools", "lsof", "list open files"},
	{"Tools", "file", "identify file types"},
	{"Tools", "less", "pager"},
	{"Tools", "man-db", "manual pages"},
	{"Tools", "bash-completion", "programmable completion for bash"},
	{"Tools", "sqlite3", "SQLite command-line shell"},
	{"Tools", "gnupg", "GNU Privacy Guard"},
	{"Network", "iputils-ping", "ping"},
	{"Network", "net-tools", "ifconfig, netstat and route"},
	{"Network", "bind9-dnsutils", "dig and nslookup"},
	{"Network", "socat", "relay data between sockets"},
	{"Network", "openssh-server", "the ssh server"},
	{"Languages", "default-jdk", "Java development kit"},
	{"Languages", "nodejs", "JavaScript runtime"},
	{"Languages", "npm", "Node package manager"},
	{"Languages", "golang-go", "the Go compiler"},
	{"Languages", "rustc", "the Rust compiler"},
	{"Languages", "cargo", "the Rust package manager"},
	{"Languages", "maven", "Java build tool"},
	{"Languages", "ruby", "the Ruby interpreter"},
	{"Languages", "php-cli", "PHP on the command line"},
	{"Languages", "perl", "the Perl interpreter"},
	{"Libraries", "libssl-dev", "OpenSSL headers and libraries"},
	{"Libraries", "zlib1g-dev", "zlib headers and libraries"},
	{"Libraries", "libcurl4-openssl-dev", "libcurl headers and libraries"},
	{"Libraries", "libsqlite3-dev", "SQLite headers and libraries"},
	{"Libraries", "libxml2-dev", "libxml2 headers and libraries"},
	{"Libraries", "libpq-dev", "PostgreSQL client library headers"},
	{"Libraries", "libboost-all-dev", "the Boost C++ libraries"},
	{"Libraries", "libgtest-dev", "GoogleTest"},
	{"Libraries", "libgmock-dev", "GoogleMock"},
	{"Libraries", "libfmt-dev", "the fmt formatting library"},
	{"Libraries", "libspdlog-dev", "the spdlog logging library"},
	{"Libraries", "nlohmann-json3-dev", "JSON for Modern C++"},
	{"Libraries", "libyaml-cpp-dev", "YAML parser for C++"},
	{"Libraries", "libeigen3-dev", "Eigen linear algebra templates"},
}

// fedoraCatalog is the same list for Fedora, in the same categories, as
// Fedora names the packages: gcc, gcc-c++ and make where Ubuntu has
// build-essential, the -bin packages that put node and npm on PATH rather
// than node-24 and npm-24, and Java 25 rather than java-latest-openjdk,
// which is OpenJDK 27's early-access build on Fedora 44. venv is part of
// Fedora's python3 and has no package, and clang-tidy is in
// clang-tools-extra. The rest follow Fedora's names: -devel where Ubuntu
// has -dev, ShellCheck, iputils for ping, bind-utils for dig, and
// zlib-ng-compat-devel, which is Fedora's zlib. Every name is a package in
// every Fedora release the table knows, which
// TestIntegrationFedoraCatalogExistsInEveryRelease checks against each
// release's own index.
var fedoraCatalog = []Entry{
	{"C/C++", "gcc", "the GNU C compiler, with make and C headers"},
	{"C/C++", "gcc-c++", "the GNU C++ compiler"},
	{"C/C++", "make", "GNU make"},
	{"C/C++", "cmake", "cross-platform build system"},
	{"C/C++", "gdb", "the GNU debugger"},
	{"C/C++", "pkgconf-pkg-config", "pkg-config: library build flags"},
	{"C/C++", "clang", "the LLVM C/C++ compiler"},
	{"C/C++", "clang-tools-extra", "clang-format, clang-tidy, clangd"},
	{"C/C++", "valgrind", "memory error detector and profiler"},
	{"C/C++", "ninja-build", "small, fast build tool CMake can drive"},
	{"C/C++", "lldb", "the LLVM debugger"},
	{"C/C++", "ccache", "compiler cache for faster rebuilds"},
	{"C/C++", "meson", "build system that drives ninja"},
	{"C/C++", "autoconf", "configure script generator"},
	{"C/C++", "automake", "Makefile.in generator"},
	{"C/C++", "libtool", "shared library build support"},
	{"C/C++", "cppcheck", "static analysis for C and C++"},
	{"C/C++", "lcov", "code coverage reports from gcov"},
	{"C/C++", "doxygen", "documentation from source comments"},
	{"Python", "python3", "the interpreter, venv included"},
	{"Python", "python3-pip", "package installer"},
	{"Python", "python3-ipython", "interactive shell"},
	{"Python", "python3-devel", "headers for building C extensions"},
	{"Python", "pipx", "Python applications in their own venvs"},
	{"Python", "python3-pytest", "the pytest test framework"},
	{"Version control", "git", "distributed version control"},
	{"Version control", "git-lfs", "large file storage for git"},
	{"Version control", "tig", "text-mode interface for git"},
	{"Version control", "subversion", "Apache Subversion (svn)"},
	{"Version control", "mercurial", "Mercurial (hg)"},
	{"Editors", "vim-enhanced", "Vi IMproved"},
	{"Editors", "nano", "small, friendly editor"},
	{"Editors", "emacs-nw", "Emacs without X"},
	{"Editors", "neovim", "Vim-based editor (nvim)"},
	{"Editors", "micro", "terminal editor with familiar keys"},
	{"Tools", "curl", "transfer URLs from the command line"},
	{"Tools", "wget2-wget", "download files: wget, from wget2"},
	{"Tools", "htop", "interactive process viewer"},
	{"Tools", "tmux", "terminal multiplexer"},
	{"Tools", "tree", "directory listing as a tree"},
	{"Tools", "unzip", "extract zip archives"},
	{"Tools", "jq", "command-line JSON processor"},
	{"Tools", "rsync", "fast file synchronization"},
	{"Tools", "openssh-clients", "ssh, scp and sftp"},
	{"Tools", "zip", "create zip archives"},
	{"Tools", "zstd", "Zstandard compression"},
	{"Tools", "xz", "xz compression"},
	{"Tools", "ripgrep", "fast recursive search (rg)"},
	{"Tools", "fd-find", "fast, friendly find (fd)"},
	{"Tools", "fzf", "fuzzy finder"},
	{"Tools", "bat", "cat with syntax highlighting"},
	{"Tools", "ncdu", "disk usage browser"},
	{"Tools", "ShellCheck", "shell script linter"},
	{"Tools", "strace", "trace system calls"},
	{"Tools", "lsof", "list open files"},
	{"Tools", "file", "identify file types"},
	{"Tools", "less", "pager"},
	{"Tools", "man-db", "manual pages"},
	{"Tools", "bash-completion", "programmable completion for bash"},
	{"Tools", "sqlite", "SQLite command-line shell"},
	{"Tools", "gnupg2", "GNU Privacy Guard"},
	{"Network", "iputils", "ping"},
	{"Network", "net-tools", "ifconfig, netstat and route"},
	{"Network", "bind-utils", "dig and nslookup"},
	{"Network", "socat", "relay data between sockets"},
	{"Network", "openssh-server", "the ssh server"},
	{"Languages", "java-25-openjdk-devel", "OpenJDK 25 development kit"},
	{"Languages", "nodejs24-bin", "JavaScript runtime: node, Node.js 24"},
	{"Languages", "nodejs24-npm-bin", "Node package manager: npm and npx"},
	{"Languages", "golang", "the Go compiler"},
	{"Languages", "rust", "the Rust compiler"},
	{"Languages", "cargo", "the Rust package manager"},
	{"Languages", "maven", "Java build tool"},
	{"Languages", "ruby", "the Ruby interpreter"},
	{"Languages", "php-cli", "PHP on the command line"},
	{"Languages", "perl", "the Perl interpreter"},
	{"Libraries", "openssl-devel", "OpenSSL headers and libraries"},
	{"Libraries", "zlib-ng-compat-devel", "zlib headers and libraries"},
	{"Libraries", "libcurl-devel", "libcurl headers and libraries"},
	{"Libraries", "sqlite-devel", "SQLite headers and libraries"},
	{"Libraries", "libxml2-devel", "libxml2 headers and libraries"},
	{"Libraries", "libpq-devel", "PostgreSQL client library headers"},
	{"Libraries", "boost-devel", "the Boost C++ libraries"},
	{"Libraries", "gtest-devel", "GoogleTest"},
	{"Libraries", "gmock-devel", "GoogleMock"},
	{"Libraries", "fmt-devel", "the fmt formatting library"},
	{"Libraries", "spdlog-devel", "the spdlog logging library"},
	{"Libraries", "json-devel", "JSON for Modern C++"},
	{"Libraries", "yaml-cpp-devel", "YAML parser for C++"},
	{"Libraries", "eigen3-devel", "Eigen linear algebra templates"},
}

// catalogOf returns a family's catalog itself, for reading; none for a
// family frostroot does not know.
func catalogOf(family distro.Family) []Entry {
	switch family {
	case distro.Ubuntu:
		return ubuntuCatalog
	case distro.Fedora:
		return fedoraCatalog
	}
	return nil
}

// Catalog returns every entry of a family's catalog in display order.
func Catalog(family distro.Family) []Entry { return slices.Clone(catalogOf(family)) }

// Categories returns the category names of a family's catalog in display
// order.
func Categories(family distro.Family) []string {
	var categories []string
	for _, entry := range catalogOf(family) {
		if !slices.Contains(categories, entry.Category) {
			categories = append(categories, entry.Category)
		}
	}
	return categories
}

// InCatalog reports whether packageName is an entry of a family's catalog.
func InCatalog(family distro.Family, packageName string) bool {
	return slices.ContainsFunc(catalogOf(family), func(entry Entry) bool { return entry.Name == packageName })
}

// SplitPackages divides a recipe's package list into the names a family's
// catalog offers and the rest, each in the order the list had them.
func SplitPackages(family distro.Family, include []string) (catalogNames, otherNames []string) {
	for _, packageName := range include {
		if InCatalog(family, packageName) {
			catalogNames = append(catalogNames, packageName)
		} else {
			otherNames = append(otherNames, packageName)
		}
	}
	return catalogNames, otherNames
}

// catalogOptions renders a family's catalog as MultiSelect options.
func catalogOptions(family distro.Family) []Option {
	catalog := catalogOf(family)
	options := make([]Option, 0, len(catalog))
	for _, entry := range catalog {
		options = append(options, Option{
			Value:       entry.Name,
			Label:       entry.Name + "  " + entry.Description,
			Description: entry.Category,
		})
	}
	return options
}
