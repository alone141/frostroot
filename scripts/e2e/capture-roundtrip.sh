#!/usr/bin/env bash
# proves: frostroot capture, pointed at an image frostroot built, writes a recipe that validates and asks for what the original asked for, and for what a set of Ubuntu's brought in
# needs: the network, mmdebstrap, ubuntu-keyring, user namespaces
# takes: about 15 minutes: two online builds and two captures
#
# capture reads dpkg's status, apt's sources and the configuration of a
# real system, and the unit tests can only fake those files. An image
# frostroot built is a real system whose answers are known: the packages
# asked for, the release and the user.
# shellcheck source=scripts/e2e/lib.sh
source "$(dirname "$0")/lib.sh"

e2e_begin capture-roundtrip
e2e_require_ubuntu
e2e_require_bootstrap
e2e_build_frostroot
lab=$LAB/lab
tarball=$lab/$(e2e_tarball e2e-capture)
e2e_recipe "$lab" e2e-capture "$E2E_RELEASE" "git jq"

e2e_run build "$lab" "$FROSTROOT" build --plain
e2e_expect_status 0 build
e2e_unpack "$tarball" "$LAB/root"
e2e_check "the unpacked image has dpkg's status" test -s "$LAB/root/var/lib/dpkg/status"

# Every question answered with its default, which is what the image said.
mkdir -p "$LAB/captured"
yes '' | head -n 100 > "$LAB/answers.txt"
E2E_STDIN=$LAB/answers.txt e2e_run capture "$LAB/captured" "$FROSTROOT" capture --plain --root "$LAB/root"
e2e_expect_status 0 capture
recipe=$LAB/captured/frostroot.toml
e2e_check "capture wrote a recipe" test -s "$recipe"
e2e_check "and its report of what a recipe cannot carry" test -s "$LAB/captured/frostroot-capture.md"
e2e_check "the recipe asks for git" e2e_matches "$recipe" '^include = \[.*"git"'
e2e_check "and for jq" e2e_matches "$recipe" '^include = \[.*"jq"'
e2e_check "for the same release" e2e_has_line "$recipe" "release = \"$E2E_RELEASE\""
e2e_check "and for the same user" e2e_has_line "$recipe" 'name = "student"'

e2e_run validate "$LAB/captured" "$FROSTROOT" validate
e2e_expect_status 0 validate

# An Ubuntu somebody installed is made of sets, and apt marks what a set
# brings in as automatic. A recipe names no set, so capture has to list
# those packages by name, or rsync is in no recipe captured from a stock
# machine. An image built with ubuntu-standard has dpkg's own Depends and
# Recommends lines for one, and apt's own marks.
sets=$LAB/sets
e2e_recipe "$sets" e2e-capture-sets "$E2E_RELEASE" "ubuntu-standard"
e2e_run build-sets "$sets" "$FROSTROOT" build --plain
e2e_expect_status 0 build-sets
e2e_unpack "$sets/$(e2e_tarball e2e-capture-sets)" "$LAB/sets-root"
e2e_check "the image built with ubuntu-standard has apt's automatic marks" test -s "$LAB/sets-root/var/lib/apt/extended_states"
mkdir -p "$LAB/captured-sets"
E2E_STDIN=$LAB/answers.txt e2e_run capture-sets "$LAB/captured-sets" "$FROSTROOT" capture --plain --root "$LAB/sets-root"
e2e_expect_status 0 capture-sets
setsRecipe=$LAB/captured-sets/frostroot.toml
e2e_check "its recipe asks for rsync, which only the set brought in" e2e_matches "$setsRecipe" '^include = \[.*"rsync"'
e2e_check "and for wget" e2e_matches "$setsRecipe" '^include = \[.*"wget"'
e2e_check "and names no set" e2e_lacks "$setsRecipe" '"ubuntu-standard"'
e2e_check "the report says what came with the set" e2e_contains "$LAB/captured-sets/frostroot-capture.md" 'of those came with ubuntu-standard: '
e2e_run validate-sets "$LAB/captured-sets" "$FROSTROOT" validate
e2e_expect_status 0 validate-sets
e2e_end
