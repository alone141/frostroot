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
//
// A new entry goes at the end, in a category after the ones before it.
// The plain interface takes a catalog entry by its number, and people pipe
// its answers in: an entry put in the middle would change what the numbers
// after it mean, and an old answer would choose other packages without a
// word. The first 32 entries are those of 0.17.7, in its order.
var ubuntuCatalog = []Entry{
	{"C/C++", "build-essential", "gcc, g++, make and the C library headers"},
	{"C/C++", "cmake", "cross-platform build system"},
	{"C/C++", "gdb", "the GNU debugger"},
	{"C/C++", "pkg-config", "compiler and linker flags for installed libraries"},
	{"C/C++", "clang", "the LLVM C/C++ compiler"},
	{"C/C++", "clang-format", "source code formatter"},
	{"C/C++", "valgrind", "memory error detector and profiler"},
	{"C/C++", "ninja-build", "small, fast build tool CMake can drive"},
	{"Python", "python3", "the interpreter"},
	{"Python", "python3-pip", "package installer (use a venv on 24.04 and later)"},
	{"Python", "python3-venv", "virtual environments"},
	{"Python", "ipython3", "interactive shell"},
	{"Version control", "git", "distributed version control"},
	{"Version control", "git-lfs", "large file storage for git"},
	{"Editors", "vim", "Vi IMproved"},
	{"Editors", "nano", "small, friendly editor"},
	{"Editors", "emacs-nox", "Emacs without X"},
	{"Tools", "curl", "transfer URLs from the command line"},
	{"Tools", "wget", "download files"},
	{"Tools", "htop", "interactive process viewer"},
	{"Tools", "tmux", "terminal multiplexer"},
	{"Tools", "tree", "directory listing as a tree"},
	{"Tools", "unzip", "extract zip archives"},
	{"Tools", "jq", "command-line JSON processor"},
	{"Tools", "rsync", "fast file synchronization"},
	{"Tools", "openssh-client", "ssh, scp and sftp"},
	{"Languages", "default-jdk", "Java development kit"},
	{"Languages", "nodejs", "JavaScript runtime"},
	{"Languages", "npm", "Node package manager"},
	{"Languages", "golang-go", "the Go compiler"},
	{"Languages", "rustc", "the Rust compiler"},
	{"Languages", "cargo", "the Rust package manager"},
	{"C/C++ tools", "clang-tidy", "clang-based C++ linter"},
	{"C/C++ tools", "lldb", "the LLVM debugger"},
	{"C/C++ tools", "ccache", "compiler cache for faster rebuilds"},
	{"C/C++ tools", "meson", "build system that drives ninja"},
	{"C/C++ tools", "autoconf", "configure script generator"},
	{"C/C++ tools", "automake", "Makefile.in generator"},
	{"C/C++ tools", "libtool", "shared library build support"},
	{"C/C++ tools", "cppcheck", "static analysis for C and C++"},
	{"C/C++ tools", "lcov", "code coverage reports from gcov"},
	{"C/C++ tools", "doxygen", "documentation from source comments"},
	{"C/C++ libraries", "libssl-dev", "OpenSSL headers and libraries"},
	{"C/C++ libraries", "zlib1g-dev", "zlib headers and libraries"},
	{"C/C++ libraries", "libcurl4-openssl-dev", "libcurl headers and libraries"},
	{"C/C++ libraries", "libsqlite3-dev", "SQLite headers and libraries"},
	{"C/C++ libraries", "libxml2-dev", "libxml2 headers and libraries"},
	{"C/C++ libraries", "libpq-dev", "PostgreSQL client library headers"},
	{"C/C++ libraries", "libboost-all-dev", "the Boost C++ libraries"},
	{"C/C++ libraries", "libgtest-dev", "GoogleTest"},
	{"C/C++ libraries", "libgmock-dev", "GoogleMock"},
	{"C/C++ libraries", "libfmt-dev", "the fmt formatting library"},
	{"C/C++ libraries", "libspdlog-dev", "the spdlog logging library"},
	{"C/C++ libraries", "nlohmann-json3-dev", "JSON for Modern C++"},
	{"C/C++ libraries", "libyaml-cpp-dev", "YAML parser for C++"},
	{"C/C++ libraries", "libeigen3-dev", "Eigen linear algebra templates"},
	{"Python tools", "python3-dev", "headers for building C extensions"},
	{"Python tools", "pipx", "Python applications in their own venvs"},
	{"Python tools", "python3-pytest", "the pytest test framework"},
	{"Version control tools", "tig", "text-mode interface for git"},
	{"Version control tools", "subversion", "Apache Subversion (svn)"},
	{"Version control tools", "mercurial", "Mercurial (hg)"},
	{"More editors", "neovim", "Vim-based editor (nvim)"},
	{"More editors", "micro", "terminal editor with familiar keys"},
	{"Command line", "zip", "create zip archives"},
	{"Command line", "zstd", "Zstandard compression"},
	{"Command line", "xz-utils", "xz compression"},
	{"Command line", "ripgrep", "fast recursive search (rg)"},
	{"Command line", "fd-find", "fast, friendly find (run as fdfind)"},
	{"Command line", "fzf", "fuzzy finder"},
	{"Command line", "bat", "cat with syntax highlighting (run as batcat)"},
	{"Command line", "ncdu", "disk usage browser"},
	{"Command line", "shellcheck", "shell script linter"},
	{"Command line", "strace", "trace system calls"},
	{"Command line", "lsof", "list open files"},
	{"Command line", "file", "identify file types"},
	{"Command line", "less", "pager"},
	{"Command line", "man-db", "manual pages"},
	{"Command line", "bash-completion", "programmable completion for bash"},
	{"Command line", "sqlite3", "SQLite command-line shell"},
	{"Command line", "gnupg", "GNU Privacy Guard"},
	{"Network", "iputils-ping", "ping"},
	{"Network", "net-tools", "ifconfig, netstat and route"},
	{"Network", "bind9-dnsutils", "dig and nslookup"},
	{"Network", "socat", "relay data between sockets"},
	{"Network", "openssh-server", "the ssh server"},
	{"More languages", "maven", "Java build tool"},
	{"More languages", "ruby", "the Ruby interpreter"},
	{"More languages", "php-cli", "PHP on the command line"},
	{"More languages", "perl", "the Perl interpreter"},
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
// release's own index. New entries go at the end, as Ubuntu's do; the
// first 33 are those of 0.17.7, in its order.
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
	{"Python", "python3", "the interpreter, venv included"},
	{"Python", "python3-pip", "package installer"},
	{"Python", "python3-ipython", "interactive shell"},
	{"Version control", "git", "distributed version control"},
	{"Version control", "git-lfs", "large file storage for git"},
	{"Editors", "vim-enhanced", "Vi IMproved"},
	{"Editors", "nano", "small, friendly editor"},
	{"Editors", "emacs-nw", "Emacs without X"},
	{"Tools", "curl", "transfer URLs from the command line"},
	{"Tools", "wget2-wget", "download files: wget, from wget2"},
	{"Tools", "htop", "interactive process viewer"},
	{"Tools", "tmux", "terminal multiplexer"},
	{"Tools", "tree", "directory listing as a tree"},
	{"Tools", "unzip", "extract zip archives"},
	{"Tools", "jq", "command-line JSON processor"},
	{"Tools", "rsync", "fast file synchronization"},
	{"Tools", "openssh-clients", "ssh, scp and sftp"},
	{"Languages", "java-25-openjdk-devel", "OpenJDK 25 development kit"},
	{"Languages", "nodejs24-bin", "JavaScript runtime: node, Node.js 24"},
	{"Languages", "nodejs24-npm-bin", "Node package manager: npm and npx"},
	{"Languages", "golang", "the Go compiler"},
	{"Languages", "rust", "the Rust compiler"},
	{"Languages", "cargo", "the Rust package manager"},
	{"C/C++ tools", "lldb", "the LLVM debugger"},
	{"C/C++ tools", "ccache", "compiler cache for faster rebuilds"},
	{"C/C++ tools", "meson", "build system that drives ninja"},
	{"C/C++ tools", "autoconf", "configure script generator"},
	{"C/C++ tools", "automake", "Makefile.in generator"},
	{"C/C++ tools", "libtool", "shared library build support"},
	{"C/C++ tools", "cppcheck", "static analysis for C and C++"},
	{"C/C++ tools", "lcov", "code coverage reports from gcov"},
	{"C/C++ tools", "doxygen", "documentation from source comments"},
	{"C/C++ libraries", "openssl-devel", "OpenSSL headers and libraries"},
	{"C/C++ libraries", "zlib-ng-compat-devel", "zlib headers and libraries"},
	{"C/C++ libraries", "libcurl-devel", "libcurl headers and libraries"},
	{"C/C++ libraries", "sqlite-devel", "SQLite headers and libraries"},
	{"C/C++ libraries", "libxml2-devel", "libxml2 headers and libraries"},
	{"C/C++ libraries", "libpq-devel", "PostgreSQL client library headers"},
	{"C/C++ libraries", "boost-devel", "the Boost C++ libraries"},
	{"C/C++ libraries", "gtest-devel", "GoogleTest"},
	{"C/C++ libraries", "gmock-devel", "GoogleMock"},
	{"C/C++ libraries", "fmt-devel", "the fmt formatting library"},
	{"C/C++ libraries", "spdlog-devel", "the spdlog logging library"},
	{"C/C++ libraries", "json-devel", "JSON for Modern C++"},
	{"C/C++ libraries", "yaml-cpp-devel", "YAML parser for C++"},
	{"C/C++ libraries", "eigen3-devel", "Eigen linear algebra templates"},
	{"Python tools", "python3-devel", "headers for building C extensions"},
	{"Python tools", "pipx", "Python applications in their own venvs"},
	{"Python tools", "python3-pytest", "the pytest test framework"},
	{"Version control tools", "tig", "text-mode interface for git"},
	{"Version control tools", "subversion", "Apache Subversion (svn)"},
	{"Version control tools", "mercurial", "Mercurial (hg)"},
	{"More editors", "neovim", "Vim-based editor (nvim)"},
	{"More editors", "micro", "terminal editor with familiar keys"},
	{"Command line", "zip", "create zip archives"},
	{"Command line", "zstd", "Zstandard compression"},
	{"Command line", "xz", "xz compression"},
	{"Command line", "ripgrep", "fast recursive search (rg)"},
	{"Command line", "fd-find", "fast, friendly find (fd)"},
	{"Command line", "fzf", "fuzzy finder"},
	{"Command line", "bat", "cat with syntax highlighting"},
	{"Command line", "ncdu", "disk usage browser"},
	{"Command line", "ShellCheck", "shell script linter"},
	{"Command line", "strace", "trace system calls"},
	{"Command line", "lsof", "list open files"},
	{"Command line", "file", "identify file types"},
	{"Command line", "less", "pager"},
	{"Command line", "man-db", "manual pages"},
	{"Command line", "bash-completion", "programmable completion for bash"},
	{"Command line", "sqlite", "SQLite command-line shell"},
	{"Command line", "gnupg2", "GNU Privacy Guard"},
	{"Network", "iputils", "ping"},
	{"Network", "net-tools", "ifconfig, netstat and route"},
	{"Network", "bind-utils", "dig and nslookup"},
	{"Network", "socat", "relay data between sockets"},
	{"Network", "openssh-server", "the ssh server"},
	{"More languages", "maven", "Java build tool"},
	{"More languages", "ruby", "the Ruby interpreter"},
	{"More languages", "php-cli", "PHP on the command line"},
	{"More languages", "perl", "the Perl interpreter"},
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
