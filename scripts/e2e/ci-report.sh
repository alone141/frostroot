#!/usr/bin/env bash
# Runs a scenario the way the e2e workflow runs it, and reports it where a
# reader of the workflow can see it: annotations, the job's summary, and a
# small result file the workflow's report job gathers. Usable by hand too:
# without GITHUB_ACTIONS it prints what it would annotate.
#
# usage: scripts/e2e/ci-report.sh run [--allow-skip WHY] LABEL NAME
#        scripts/e2e/ci-report.sh record LABEL VERDICT LINE [FAIL-LINE...]
#        scripts/e2e/ci-report.sh step TITLE COMMAND [ARG...]
#        scripts/e2e/ci-report.sh summary DIR
#
# run runs scripts/e2e/run.sh NAME, with the environment it was given, and
# once more when the first run is INCONCLUSIVE (exit 3: the archive moved
# under it); both verdicts are reported. LABEL names the run, such as
# "offline-identical E2E_RELEASE=26.04", since one scenario runs in several
# environments. It writes $E2E_CI_OUT/results/<label>.txt, at most 2 KiB:
# the label, the verdict and its line, the first run's verdict when there
# were two, and the FAIL lines. When the scenario did not pass it also
# annotates each of the first 8 FAIL lines and the last 25 lines of its log,
# and copies the lab's small text files (*.out, *.err, *.log, *.txt, *.json,
# *.ctrlc and the driver's *.png, each under 1 MiB, two levels deep at most,
# never an image or a tarball) to $E2E_CI_OUT/files/<label>/ for the
# workflow to upload. It exits 0 for PASS and 1 otherwise: a SKIP is a test
# nobody ran, and fails. --allow-skip WHY is the one exception, for a
# scenario the runner may not be able to run at all: its SKIP exits 0, is
# recorded as "SKIP (allowed)" and is annotated as a warning with WHY.
#
# record writes the result file of a check that is not a scenario, such as
# the guest image's rebuild, in the same form: VERDICT is PASS, FAIL or
# "SKIP (allowed)", LINE says what happened, and each FAIL-LINE is
# annotated. It exits 0 for PASS and the allowed SKIP, 1 otherwise.
#
# step runs COMMAND with its output kept, and passes it through; when it
# fails it annotates TITLE with the output's last 25 lines, so that a setup
# step that fails is read without the log. It exits with COMMAND's status.
#
# summary reads every result file under DIR and writes one table of them to
# the job's summary, one notice with every row, and an error for each run
# that did not pass, with its FAIL lines: at most 10 annotations, the most
# a step shows. It exits 1 when any run did not pass (the allowed SKIP
# aside) or when DIR holds no result.
#
# $E2E_CI_OUT defaults to $FROSTROOT_E2E_ROOT/ci, and FROSTROOT_E2E_ROOT to
# the scenarios' own default.
set -uo pipefail

here=$(cd "$(dirname "$0")" && pwd)
root=${FROSTROOT_E2E_ROOT:-/var/tmp/frostroot-e2e-$(id -u)}
out=${E2E_CI_OUT:-$root/ci}

usage() {
	sed -n '2,/^set /{/^#/s/^# \{0,1\}//p}' "$0" >&2
	exit 2
}

# escape_data TEXT prints TEXT as a workflow command's message: %, carriage
# return and newline encoded.
escape_data() {
	local text=$1
	text=${text//'%'/'%25'}
	text=${text//$'\r'/'%0D'}
	text=${text//$'\n'/'%0A'}
	printf '%s' "$text"
}

# escape_property TEXT prints TEXT as a workflow command's property, such as
# a title: a colon and a comma encoded too.
escape_property() {
	local text
	text=$(escape_data "$1")
	text=${text//':'/'%3A'}
	text=${text//','/'%2C'}
	printf '%s' "$text"
}

# annotate LEVEL TITLE MESSAGE writes one annotation, or prints it when not
# in a workflow.
annotate() {
	if [ "${GITHUB_ACTIONS:-}" = true ]; then
		printf '::%s title=%s::%s\n' "$1" "$(escape_property "$2")" "$(escape_data "$3")"
	else
		printf '[%s] %s: %s\n' "$1" "$2" "$3"
	fi
}

# summarize TEXT appends TEXT to the job's summary, or prints it.
summarize() {
	if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
		printf '%s\n' "$1" >> "$GITHUB_STEP_SUMMARY"
	else
		printf '%s\n' "$1"
	fi
}

# slug TEXT prints TEXT as a file name: letters, digits, dots and dashes.
slug() {
	printf '%s' "$1" | tr -c 'A-Za-z0-9.-' '-' | sed 's/--*/-/g; s/^-//; s/-$//'
}

# verdict_line LOG NAME prints the scenario's verdict line in its log, the
# last one, or nothing.
verdict_line() {
	grep -E "^(PASS|FAIL|INCONCLUSIVE|SKIP) $2[ :(]" "$1" 2> /dev/null | tail -n 1
}

# verdict_of STATUS prints the verdict an exit status means.
verdict_of() {
	case "$1" in
	0) echo PASS ;;
	3) echo INCONCLUSIVE ;;
	4) echo SKIP ;;
	*) echo FAIL ;;
	esac
}

# run_once NAME LOG runs the scenario and keeps run.sh's log of it as LOG.
# It prints the exit status: run.sh's own is 0 or 1, so the scenario's is
# read from the log run.sh writes, $root/NAME.log, and its verdict line.
run_once() {
	local name=$1 keep=$2 status line
	bash "$here/run.sh" "$name"
	status=$?
	cp "$root/$name.log" "$keep" 2> /dev/null || : > "$keep"
	line=$(verdict_line "$keep" "$name")
	case "$line" in
	PASS*) status=0 ;;
	INCONCLUSIVE*) status=3 ;;
	SKIP*) status=4 ;;
	FAIL*) status=1 ;;
	*) [ "$status" -eq 0 ] && status=1 ;; # no verdict line is no pass
	esac
	return "$status"
}

# copy_lab NAME DEST copies the lab's small text files, and the driver's
# screenshots, to DEST.
copy_lab() {
	local lab=$root/$1 dest=$2 file count=0
	mkdir -p "$dest"
	[ -d "$lab" ] || return 0
	while IFS= read -r -d '' file; do
		count=$((count + 1))
		[ "$count" -le 300 ] || break
		mkdir -p "$dest/$(dirname "${file#"$lab"/}")"
		cp "$file" "$dest/${file#"$lab"/}"
	done < <(find "$lab" -maxdepth 2 -type f -size -1024k \( -name '*.out' -o -name '*.err' -o -name '*.log' -o -name '*.txt' -o -name '*.json' -o -name '*.ctrlc' -o -name 'fail-*.png' \) -print0 2> /dev/null)
}

# write_result LABEL NAME VERDICT LINE FIRST WHY FAILS writes the result
# file, at most 2 KiB, and the job summary's section for one run. FAILS is
# the failed checks, one per line.
write_result() {
	local label=$1 name=$2 verdict=$3 line=$4 first=$5 why=$6 fails=$7
	mkdir -p "$out/results"
	{
		echo "label=$label"
		echo "scenario=$name"
		echo "verdict=$verdict"
		echo "line=$line"
		[ -z "$first" ] || echo "first=$first"
		[ -z "$why" ] || echo "why=$why"
		[ -z "$fails" ] || printf '%s\n' "$fails" | sed 's/^/fail=/'
	} | head -c 2048 > "$out/results/$(slug "$label").txt"

	summarize "### $label: $verdict"
	summarize ""
	[ -z "$first" ] || summarize "- first run: \`$first\`, so it ran again"
	[ -z "$why" ] || summarize "- **not run on this runner**: $why"
	summarize "- \`$line\`"
	if [ -n "$fails" ]; then
		summarize ""
		summarize '```'
		summarize "$(printf '%s\n' "$fails" | head -n 30)"
		summarize '```'
	fi
	summarize ""
}

command_record() {
	[ "$#" -ge 3 ] || usage
	local label=$1 verdict=$2 line=$3 failure why=""
	shift 3
	case "$verdict" in
	PASS | FAIL) ;;
	"SKIP (allowed)") why=$line ;;
	*) usage ;;
	esac
	write_result "$label" "$label" "$verdict" "$line" "" "$why" "$(printf '%s\n' "$@" | sed '/^$/d')"
	case "$verdict" in
	PASS) return 0 ;;
	"SKIP (allowed)")
		annotate warning "$label NOT RUN on this runner" "$line"
		return 0
		;;
	esac
	if [ "$#" -eq 0 ]; then
		annotate error "$label" "$line"
	fi
	for failure in "${@:1:8}"; do
		annotate error "$label" "$failure"
	done
	return 1
}

command_step() {
	[ "$#" -ge 2 ] || usage
	local title=$1 status kept
	shift
	mkdir -p "$out/steps"
	kept=$out/steps/$(slug "$title").log
	"$@" 2>&1 | tee "$kept"
	status=${PIPESTATUS[0]}
	if [ "$status" -ne 0 ]; then
		annotate error "$title failed (exit $status)" "$(tail -n 25 "$kept" | cut -c 1-400)"
	fi
	return "$status"
}

command_run() {
	local allowSkip="" label name file log first="" status line verdict fails
	if [ "${1:-}" = --allow-skip ]; then
		[ "$#" -ge 2 ] || usage
		allowSkip=$2
		shift 2
	fi
	[ "$#" -eq 2 ] || usage
	label=$1 name=$2
	file=$(slug "$label")
	mkdir -p "$out/results" "$out/logs" && chmod 755 "$out" 2> /dev/null
	log=$out/logs/$file.log

	run_once "$name" "$log"
	status=$?
	if [ "$status" -eq 3 ]; then
		first=$(verdict_line "$log" "$name")
		mv "$log" "$out/logs/$file.first.log"
		echo "=== $label was INCONCLUSIVE; running it once more"
		run_once "$name" "$log"
		status=$?
	fi
	verdict=$(verdict_of "$status")
	line=$(verdict_line "$log" "$name")
	[ -n "$line" ] || line="$verdict $name: no verdict line; the scenario ended without one"
	fails=$(grep -E '^  FAIL  ' "$log" 2> /dev/null)
	if [ "$verdict" = SKIP ] && [ -n "$allowSkip" ]; then
		verdict="SKIP (allowed)"
	else
		allowSkip=""
	fi
	write_result "$label" "$name" "$verdict" "$line" "$first" "$allowSkip" "$(printf '%s\n' "$fails" | sed 's/^  FAIL  //')"

	case "$verdict" in
	PASS)
		[ -z "$first" ] || annotate notice "$label passed on its second run" "first: $first"
		return 0
		;;
	"SKIP (allowed)")
		annotate warning "$label NOT RUN on this runner" "$allowSkip: $line"
		return 0
		;;
	esac
	# At most 8 FAIL lines and the log's end: 9 of the 10 a step shows.
	if [ -n "$fails" ]; then
		printf '%s\n' "$fails" | head -n 8 | while IFS= read -r failure; do
			annotate error "$label" "${failure#  FAIL  }"
		done
	else
		annotate error "$label" "$line"
	fi
	annotate error "$label: the end of its log" "$(tail -n 25 "$log" | cut -c 1-400)"
	copy_lab "$name" "$out/files/$file"
	cp "$log" "$out/files/$file/run.log" 2> /dev/null
	[ ! -f "$out/logs/$file.first.log" ] || cp "$out/logs/$file.first.log" "$out/files/$file/first-run.log"
	return 1
}

# field FILE KEY prints the value of KEY in a result file.
field() {
	sed -n "s/^$2=//p" "$1" | head -n 1
}

command_summary() {
	[ "$#" -eq 1 ] || usage
	local dir=$1 file verdict line checks seconds rows="" failed=0 total=0 errors=0 overflow=""
	local -a files=()
	while IFS= read -r -d '' file; do
		files+=("$file")
	done < <(find "$dir" -type f -name '*.txt' -print0 2> /dev/null | sort -z)
	summarize "## End-to-end scenarios"
	summarize ""
	summarize "| Run | Verdict | Checks | Time | First run |"
	summarize "|---|---|---|---|---|"
	for file in "${files[@]}"; do
		grep -q '^label=' "$file" || continue
		total=$((total + 1))
		verdict=$(field "$file" verdict)
		line=$(field "$file" line)
		checks=$(printf '%s' "$line" | sed -n -E 's/.* ([0-9]+ of )?([0-9]+) checks.*/\1\2/p')
		seconds=$(printf '%s' "$line" | sed -n -E 's/.* (in|after) ([0-9]+) s.*/\2 s/p')
		summarize "| $(field "$file" label) | $verdict | ${checks:--} | ${seconds:--} | $(field "$file" first) |"
		rows+="$verdict  $(field "$file" label): ${checks:--} checks, ${seconds:--}"$'\n'
		case "$verdict" in
		PASS) ;;
		"SKIP (allowed)")
			rows+="    not run on this runner: $(field "$file" why)"$'\n'
			;;
		*)
			failed=$((failed + 1))
			if [ "$errors" -lt 8 ]; then
				annotate error "$(field "$file" label): $verdict" "$line"$'\n'"$(sed -n 's/^fail=//p' "$file" | head -n 8)"
				errors=$((errors + 1))
			else
				overflow+="$(field "$file" label): $verdict"$'\n'
			fi
			;;
		esac
	done
	summarize ""
	if [ "$total" -eq 0 ]; then
		annotate error "no scenario reported" "no result file under $dir: every scenario job failed before it could write one, or none ran"
		return 1
	fi
	[ -z "$overflow" ] || annotate error "and more runs that did not pass" "$overflow"
	annotate notice "e2e: $((total - failed)) of $total runs passed" "$rows"
	[ "$failed" -eq 0 ]
}

case "${1:-}" in
run)
	shift
	command_run "$@"
	;;
record)
	shift
	command_record "$@"
	;;
step)
	shift
	command_step "$@"
	;;
summary)
	shift
	command_summary "$@"
	;;
*) usage ;;
esac
