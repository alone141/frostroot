#!/usr/bin/env bash
# proves: a recipe that names a mirror in [archive], with an internal source over HTTPS and a private authority, is written by init --plain --mirror and built, edited, vendored and rebuilt offline twice with no other flag and no request to any host but the mirror and the source; an unsigned one-pocket mirror is used unverified, with the two lines on stderr, and the two offline images are the same bytes; a stopped mirror, a release it lacks and a package nobody has each get their message and exit 1
# needs: the network (once, to fill the mirror), mmdebstrap, ubuntu-keyring, user namespaces, apt-ftparchive (apt-utils), gpg, openssl, python3
# takes: about 50 minutes: an online build and vendor to fill the mirror, then an online build from it, vendor, two offline builds, and a build that fails after the essential set
#
# The journey of docs/superpowers/plans/2026-12-02-frostroot-airgapped-apt.md,
# on loopback. Preparing it uses the network: a small recipe is built and
# vendored the ordinary way, and its pool becomes an unsigned mirror with
# one pocket, made by apt-ftparchive, as the spec's spike made its mirrors.
# One package of the pool, $internalPackage, is moved out of the mirror
# into a second repository, signed with a key the scenario makes and served
# over HTTPS with a certificate the scenario's authority signs, so that the
# image can only have it from the recipe's source.
#
# The run that follows has http_proxy and https_proxy pointed at a proxy
# that refuses every request and writes it down, and no_proxy naming
# 127.0.0.1 and localhost. Go never sends loopback through a proxy, and apt
# honours no_proxy, so anything frostroot or apt asks of any other host is
# refused and lands in the proxy's log, which must stay empty (the spec's
# spike 4). No root and no network namespace are needed for that.
#
# The messages and the lines the feature writes are the spec's,
# docs/superpowers/specs/2026-12-02-frostroot-mirrors.md, and are kept in
# the variables below, with @MIRROR@, @SOURCE@, @SUITE@ and @PACKAGE@ for
# what the run decides, so that a wording settled in the code is one edit
# here.
# shellcheck source=scripts/e2e/lib.sh
source "$(dirname "$0")/lib.sh"

# What init --plain --mirror writes into the recipe.
expectedArchiveTable='[archive]'
expectedArchiveURLLine='url = "@MIRROR@"'
# What build says on stderr of an unsigned mirror with one pocket, and what
# build --offline repeats.
expectedUnverifiedLine='frostroot: archive: @MIRROR@, used unverified (frostroot.toml names no key for it)'
expectedNoSecurityLine='frostroot: the mirror has no @SUITE@-security: this image gets no security updates from it'
# What the lock records of the mirror.
expectedLockMirrorLine="mirror = '@MIRROR@'"
expectedLockUnverifiedLine='mirror_unverified = true'
# The archive's one line in the image's apt sources, and the source's.
expectedImageArchiveLine='deb [trusted=yes] @MIRROR@ @SUITE@ main restricted universe multiverse'
expectedImageSourceLine='deb [signed-by=/etc/apt/keyrings/frostroot-internal.gpg] @SOURCE@ @SUITE@ main'
# The troubles, each on stderr with exit 1. The spec's wording for a
# missing package has no final period and the plan's has one, so only the
# text before it is held to.
expectedUnreachableMessage='frostroot: cannot reach the mirror @MIRROR@ (connection refused). frostroot.toml names it under [archive].'
expectedNoReleaseMessage='frostroot: the mirror has no @SUITE@: @MIRROR@/dists/@SUITE@/Release answered 404. Mirror that release, or choose one the mirror has.'
expectedMissingPackageMessage="frostroot: neither the mirror nor the recipe's sources have: @PACKAGE@"

# The package the source serves and the mirror lacks, the file it installs,
# and a package no repository has.
internalPackage=hello
internalFile=./usr/bin/hello
absentPackage=frostroot-e2e-absent

# codename RELEASE prints the Ubuntu release's code name.
codename() {
	case "$1" in
	20.04) echo focal ;;
	22.04) echo jammy ;;
	24.04) echo noble ;;
	26.04) echo resolute ;;
	*) return 1 ;;
	esac
}

# expected TEMPLATE prints one of the expected lines above, filled in.
expected() {
	local text=$1
	text=${text//@MIRROR@/$mirrorURL}
	text=${text//@SOURCE@/$sourceURL}
	text=${text//@SUITE@/$suite}
	text=${text//@PACKAGE@/$absentPackage}
	printf '%s' "$text"
}

e2e_begin mirror
e2e_require_ubuntu
e2e_require_wsl_target
e2e_require_bootstrap
e2e_require apt-ftparchive gpg gpgconf openssl python3 xz gzip
suite=$(codename "$E2E_RELEASE") || e2e_abort "no code name known for Ubuntu $E2E_RELEASE"
# A release the mirror will not have.
otherRelease=26.04
if [ "$E2E_RELEASE" = 26.04 ]; then
	otherRelease=24.04
fi
otherSuite=$(codename "$otherRelease")
e2e_build_frostroot

servers=()
export GNUPGHOME=$LAB/gnupg
trap 'kill "${servers[@]}" 2> /dev/null; gpgconf --kill gpg-agent 2> /dev/null' EXIT

# The servers: a static one, over HTTPS when given a certificate, that logs
# each request as http.server does; and the refusing proxy. Each writes the
# port it was given into a file once it listens.
mkdir -p "$LAB/bin"
cat > "$LAB/bin/serve.py" << 'PY'
import functools, http.server, os, ssl, sys

directory, port_file = sys.argv[1:3]
handler = functools.partial(http.server.SimpleHTTPRequestHandler, directory=directory)
server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), handler)
if len(sys.argv) > 3:
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    context.load_cert_chain(sys.argv[3], sys.argv[4])
    server.socket = context.wrap_socket(server.socket, server_side=True)
with open(port_file + ".tmp", "w") as out:
    out.write(str(server.server_address[1]))
os.rename(port_file + ".tmp", port_file)
server.serve_forever()
PY
cat > "$LAB/bin/refusing-proxy.py" << 'PY'
import http.server, os, sys

port_file, log_file = sys.argv[1:3]


class Refuse(http.server.BaseHTTPRequestHandler):
    def refuse(self):
        with open(log_file, "a", encoding="utf-8") as log:
            log.write(f"{self.command} {self.path}\n")
        self.send_response(403, "refused by the e2e scenario's proxy")
        self.send_header("Content-Length", "0")
        self.send_header("Connection", "close")
        self.end_headers()

    do_GET = do_HEAD = do_POST = do_PUT = do_CONNECT = refuse

    def log_message(self, *args):
        pass


server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Refuse)
with open(port_file + ".tmp", "w") as out:
    out.write(str(server.server_address[1]))
os.rename(port_file + ".tmp", port_file)
server.serve_forever()
PY

# start NAME PROGRAM ARG... starts a server, its output in $LAB/NAME.log,
# and waits for its port: $startedPort, and its process: $startedPID.
start() {
	local name=$1 program=$2
	shift 2
	python3 -I "$LAB/bin/$program" "$@" > "$LAB/$name.log" 2>&1 &
	startedPID=$!
	servers+=("$startedPID")
	for _ in $(seq 50); do
		[ -s "$LAB/$name.port" ] && break
		sleep 0.2
	done
	[ -s "$LAB/$name.port" ] || e2e_abort "the $name server did not start; see $LAB/$name.log"
	startedPort=$(cat "$LAB/$name.port")
}

# --- Preparing, with the network ---------------------------------------------

# The authority the recipe ships, and the certificate it signs for the
# source's server. The preparing recipe names it too, so that the pool
# holds every package the run's recipe installs.
caName=scenario-ca.pem
e2e_certificate "frostroot e2e Mirror Scenario Root CA" "$LAB/ca.key" "$LAB/$caName" ||
	e2e_abort "openssl could not make the scenario's authority"
openssl req -newkey rsa:2048 -nodes -subj "/CN=localhost" -keyout "$LAB/source.key" -out "$LAB/source.csr" > /dev/null 2>&1 ||
	e2e_abort "openssl could not make the source server's key"
printf '%s\n' "subjectAltName=DNS:localhost" "basicConstraints=critical,CA:FALSE" \
	"keyUsage=critical,digitalSignature,keyEncipherment" "extendedKeyUsage=serverAuth" > "$LAB/source.ext"
openssl x509 -req -in "$LAB/source.csr" -CA "$LAB/$caName" -CAkey "$LAB/ca.key" -CAcreateserial -days 2 \
	-extfile "$LAB/source.ext" -out "$LAB/source.pem" > /dev/null 2>&1 ||
	e2e_abort "openssl could not sign the source server's certificate"

prep=$LAB/prepare
mkdir -p "$prep/certs"
cp "$LAB/$caName" "$prep/certs/"
e2e_recipe "$prep" e2e-mirror-prepare "$E2E_RELEASE" "$internalPackage" "" "[certificates]
include = [\"certs/$caName\"]"
e2e_run prepare-build "$prep" "$FROSTROOT" build --plain "${e2eTrustFlags[@]}"
e2e_expect_status 0 prepare-build
e2e_run prepare-vendor "$prep" "$FROSTROOT" vendor --plain "${e2eTrustFlags[@]}"
e2e_expect_status 0 prepare-vendor
pool=$prep/vendor/debs
internalDebs=("$pool/${internalPackage}"_*.deb)
[ -f "${internalDebs[0]}" ] || e2e_abort "the vendored pool has no $internalPackage"

# The mirror: every package of the pool but the internal one, one pocket,
# one component, a Release and no signature, as apt-ftparchive writes it.
www=$LAB/www
mirrorRoot=$www/ubuntu
mkdir -p "$mirrorRoot/pool/main" "$mirrorRoot/dists/$suite/main/binary-amd64"
for deb in "$pool"/*.deb; do
	case "$deb" in
	"${internalDebs[0]}") ;;
	*) ln "$deb" "$mirrorRoot/pool/main/" || e2e_abort "could not link $deb into the mirror" ;;
	esac
done
# publish ROOT SUITE writes ROOT's index of its pool/main for SUITE, and
# that suite's Release.
publish() {
	local root=$1 suite=$2 packages=$1/dists/$2/main/binary-amd64/Packages
	(cd "$root" && apt-ftparchive packages pool/main > "$packages") || return 1
	xz -k "$packages" || return 1
	gzip -k -n "$packages" || return 1
	apt-ftparchive \
		-o APT::FTPArchive::Release::Suite="$suite" \
		-o APT::FTPArchive::Release::Codename="$suite" \
		-o APT::FTPArchive::Release::Components=main \
		-o APT::FTPArchive::Release::Architectures=amd64 \
		release "$root/dists/$suite" > "$LAB/Release.tmp" || return 1
	mv "$LAB/Release.tmp" "$root/dists/$suite/Release"
}
publish "$mirrorRoot" "$suite" || e2e_abort "apt-ftparchive could not make the mirror"
e2e_check "the mirror has no InRelease, only an unsigned Release" test ! -e "$mirrorRoot/dists/$suite/InRelease" -a -s "$mirrorRoot/dists/$suite/Release"
e2e_check "the mirror lacks $internalPackage" test ! -e "$mirrorRoot/pool/main/$(basename "${internalDebs[0]}")"

# The source: the internal package alone, signed with the scenario's key.
mkdir -m 700 "$GNUPGHOME"
gpg --batch --passphrase '' --quick-gen-key "frostroot e2e internal source <internal@e2e.invalid>" rsa3072 sign never > "$LAB/gpg.log" 2>&1 ||
	e2e_abort "gpg could not make the source's key; see $LAB/gpg.log"
sourceWWW=$LAB/www-source
sourceRoot=$sourceWWW/internal
mkdir -p "$sourceRoot/pool/main" "$sourceRoot/dists/$suite/main/binary-amd64"
cp "${internalDebs[0]}" "$sourceRoot/pool/main/"
publish "$sourceRoot" "$suite" || e2e_abort "apt-ftparchive could not make the source"
gpg --batch --yes --clearsign -o "$sourceRoot/dists/$suite/InRelease" "$sourceRoot/dists/$suite/Release" >> "$LAB/gpg.log" 2>&1 ||
	e2e_abort "gpg could not sign the source's InRelease; see $LAB/gpg.log"
gpg --batch --yes -abs -o "$sourceRoot/dists/$suite/Release.gpg" "$sourceRoot/dists/$suite/Release" >> "$LAB/gpg.log" 2>&1 ||
	e2e_abort "gpg could not sign the source's Release; see $LAB/gpg.log"

start mirror serve.py "$www" "$LAB/mirror.port"
mirrorPID=$startedPID
mirrorURL=http://127.0.0.1:$startedPort/ubuntu
start source serve.py "$sourceWWW" "$LAB/source.port" "$LAB/source.pem" "$LAB/source.key"
sourceURL=https://localhost:$startedPort/internal
start proxy refusing-proxy.py "$LAB/proxy.port" "$LAB/proxy-requests.log"
proxyURL=http://127.0.0.1:$startedPort
: > "$LAB/proxy-requests.log"
echo "  mirror: $mirrorURL"
echo "  source: $sourceURL"
echo "  refusing proxy: $proxyURL"

# --- The run, with the refusing proxy ----------------------------------------

export http_proxy=$proxyURL https_proxy=$proxyURL HTTP_PROXY=$proxyURL HTTPS_PROXY=$proxyURL
export no_proxy=127.0.0.1,localhost NO_PROXY=127.0.0.1,localhost
unset all_proxy ALL_PROXY ftp_proxy FTP_PROXY

lab=$LAB/lab
recipe=$lab/frostroot.toml
lock=$lab/frostroot.lock
tarball=$lab/$(e2e_tarball e2e-mirror)
mkdir -p "$lab/certs" "$lab/keys"
cp "$LAB/$caName" "$lab/certs/"
gpg --export internal@e2e.invalid > "$lab/keys/internal.gpg" || e2e_abort "gpg could not export the source's key"

# init --plain's questions, in the order internal/cli/init_test.go lists
# them: name, release, user, sudo, timezone, locale, systemd, catalog
# sources, PPAs, packages, other packages, Python packages, certificates,
# and whether to write. An empty answer takes the default.
printf '%s\n' e2e-mirror "$E2E_RELEASE" student y UTC en_US.UTF-8 y "" "" "" "$internalPackage" "" "certs/$caName" y \
	> "$LAB/init-answers.txt"
E2E_STDIN=$LAB/init-answers.txt e2e_run init "$lab" "$FROSTROOT" init --plain --mirror "$mirrorURL"
e2e_expect_status 0 init
if ! e2e_has_line "$recipe" "$expectedArchiveTable"; then
	e2e_abort "init --plain --mirror wrote no $expectedArchiveTable into $recipe; the run cannot go on without it"
fi
e2e_check "init wrote the mirror's URL under $expectedArchiveTable" e2e_has_line "$recipe" "$(expected "$expectedArchiveURLLine")"

# The source, added by hand, as the README tells someone with an internal
# repository.
printf '\n[[sources]]\nname = "internal"\nurl = "%s"\nkey = "keys/internal.gpg"\n' "$sourceURL" >> "$recipe"
e2e_run validate "$lab" "$FROSTROOT" validate
e2e_expect_status 0 validate

e2e_run build "$lab" "$FROSTROOT" build --plain
e2e_expect_status 0 build
e2e_check "build says on stderr that the mirror is used unverified" e2e_has_line "$LAB/build.err" "$(expected "$expectedUnverifiedLine")"
e2e_check "build says on stderr that the mirror has no $suite-security" e2e_has_line "$LAB/build.err" "$(expected "$expectedNoSecurityLine")"
e2e_check "and neither line is on stdout" e2e_lacks_match "$LAB/build.out" 'used unverified|gets no security updates'
e2e_check "the lock names the mirror" e2e_has_line "$lock" "$(expected "$expectedLockMirrorLine")"
e2e_check "the lock records that it was used unverified" e2e_has_line "$lock" "$expectedLockUnverifiedLine"
e2e_check "the lock describes the source" e2e_has_line "$lock" "url = '$sourceURL'"
e2e_check "the lock has $internalPackage from the source" e2e_contains "$lock" "source = 'internal'"
entries=$(e2e_entries "$tarball")
e2e_check "the image has $internalPackage, which only the source has" e2e_has_line "$entries" "$internalFile"

# Every apt source in the image names the scenario's hosts and no other.
e2e_unpack "$tarball" "$LAB/image" ./etc/apt
find "$LAB/image/etc/apt" -type f \( -name sources.list -o -name '*.list' -o -name '*.sources' \) -exec cat {} + \
	> "$LAB/image-sources.txt" 2> /dev/null
grep -oE '[a-z+]+://[^/ ]+' "$LAB/image-sources.txt" | sort -u > "$LAB/image-hosts.txt"
grep -vxF -e "${mirrorURL%/ubuntu}" -e "${sourceURL%/internal}" "$LAB/image-hosts.txt" > "$LAB/image-other-hosts.txt"
e2e_check "the image has apt sources to read" test -s "$LAB/image-hosts.txt"
e2e_check "they name only the mirror and the source" test -f "$LAB/image-other-hosts.txt" -a ! -s "$LAB/image-other-hosts.txt"
e2e_check "the image's archive line is the mirror's, unverified" e2e_has_line "$LAB/image-sources.txt" "$(expected "$expectedImageArchiveLine")"
e2e_check "the image's line for the source keeps its key" e2e_has_line "$LAB/image-sources.txt" "$(expected "$expectedImageSourceLine")"
e2e_check "the image names no pocket the mirror lacks" e2e_lacks_match "$LAB/image-sources.txt" " $suite-(updates|security) "
e2e_check "the mirror was asked for its Release" e2e_contains "$LAB/mirror.log" "\"GET /ubuntu/dists/$suite/Release HTTP/1.1\" 200"
e2e_check "and served the packages" e2e_matches "$LAB/mirror.log" '"GET /ubuntu/pool/main/[^ ]+\.deb HTTP/1\.1" 200'
e2e_check "the source served $internalPackage" e2e_matches "$LAB/source.log" "\"GET /internal/pool/main/${internalPackage}_[^ ]+\\.deb HTTP/1\\.1\" 200"

yes '' | head -n 100 > "$LAB/edit-answers.txt"
E2E_STDIN=$LAB/edit-answers.txt e2e_run edit "$lab" "$FROSTROOT" edit --plain
e2e_expect_status 0 edit
e2e_check "edit keeps the mirror" e2e_has_line "$recipe" "$(expected "$expectedArchiveURLLine")"
e2e_check "and the source" e2e_has_line "$recipe" "url = \"$sourceURL\""

e2e_run vendor "$lab" "$FROSTROOT" vendor --plain
e2e_expect_status 0 vendor
e2e_check "vendor fetched $internalPackage from the source" test -f "$lab/vendor/debs/$(basename "${internalDebs[0]}")"
lockBefore=$(e2e_sha "$lock")
mirrorRequests=$(wc -l < "$LAB/mirror.log")

e2e_run offline1 "$lab" "$FROSTROOT" build --offline --plain
e2e_expect_status 0 offline1
e2e_check "an offline build repeats that the mirror is unverified" e2e_has_line "$LAB/offline1.err" "$(expected "$expectedUnverifiedLine")"
first=$(e2e_sha "$tarball")
mv "$tarball" "$LAB/offline1.tar.gz"
e2e_run offline2 "$lab" "$FROSTROOT" build --offline --plain
e2e_expect_status 0 offline2
second=$(e2e_sha "$tarball")
echo "  offline 1: $first"
echo "  offline 2: $second"
e2e_check "two offline rebuilds are byte-identical" test -n "$first" -a "$first" = "$second"
e2e_check "the rebuilds left the lock as it was" test "$lockBefore" = "$(e2e_sha "$lock")"
e2e_check "the rebuilds asked the mirror nothing" test "$mirrorRequests" -eq "$(wc -l < "$LAB/mirror.log")"
e2e_check "the refusing proxy was asked nothing" test -f "$LAB/proxy-requests.log" -a ! -s "$LAB/proxy-requests.log"

# --- The troubles -------------------------------------------------------------

# trouble NAME copies the run's recipe and the files it names into a lab
# of its own, without the lock, and prints the lab.
trouble() {
	local dir=$LAB/$1
	mkdir -p "$dir"
	cp -r "$recipe" "$lab/certs" "$lab/keys" "$dir/"
	echo "$dir"
}

# A package no repository has: apt says so after the essential set.
dir=$(trouble absent)
sed -i "s/^include = \[\"$internalPackage\"\]\$/include = [\"$internalPackage\", \"$absentPackage\"]/" "$dir/frostroot.toml"
e2e_check "the recipe now asks for $absentPackage" e2e_contains "$dir/frostroot.toml" "\"$absentPackage\""
e2e_run absent "$dir" "$FROSTROOT" build --plain
e2e_check "a package nobody has fails the build with exit 1" test "$e2eStatus" -eq 1
e2e_check "and is named, with where frostroot looked" e2e_contains "$LAB/absent.err" "$(expected "$expectedMissingPackageMessage")"
e2e_check "and apt's own words are still there" e2e_contains "$LAB/absent.err" "Unable to locate package $absentPackage"
e2e_check "and no lock was written" test ! -e "$dir/frostroot.lock"

# A release the mirror lacks: asked before mmdebstrap starts.
dir=$(trouble release)
sed -i "s/^release = \"$E2E_RELEASE\"\$/release = \"$otherRelease\"/" "$dir/frostroot.toml"
e2e_check "the recipe now names $otherRelease" e2e_has_line "$dir/frostroot.toml" "release = \"$otherRelease\""
e2e_run release "$dir" "$FROSTROOT" build --plain
e2e_check "a release the mirror lacks fails the build with exit 1" test "$e2eStatus" -eq 1
e2e_check "and says which, and where it looked" e2e_contains "$LAB/release.err" "$(suite=$otherSuite expected "$expectedNoReleaseMessage")"
e2e_check "and no lock was written" test ! -e "$dir/frostroot.lock"

# The mirror stopped.
dir=$(trouble stopped)
kill "$mirrorPID" 2> /dev/null
wait "$mirrorPID" 2> /dev/null
e2e_run stopped "$dir" "$FROSTROOT" build --plain
e2e_check "a mirror that does not answer fails the build with exit 1" test "$e2eStatus" -eq 1
e2e_check "and says it cannot be reached" e2e_contains "$LAB/stopped.err" "$(expected "$expectedUnreachableMessage")"
e2e_check "and no lock was written" test ! -e "$dir/frostroot.lock"

e2e_check "the refusing proxy was asked nothing, troubles included" test -f "$LAB/proxy-requests.log" -a ! -s "$LAB/proxy-requests.log"
if [ -s "$LAB/proxy-requests.log" ]; then
	echo "  the refusing proxy was asked for:"
	sort "$LAB/proxy-requests.log" | uniq -c | head -20 | sed 's/^/        /'
fi
e2e_end
