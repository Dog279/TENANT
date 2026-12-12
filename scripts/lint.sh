#!/bin/sh
# The static checks of CLAUDE.md's rules 7 and 10, as the Security workflow
# runs them. Run it before pushing: a CI run costs money.
#
#   sh scripts/lint.sh           check
#   sh scripts/lint.sh -update   drop from the baseline what has been handled
#
# staticcheck must find nothing (staticcheck.conf says which checks). errcheck
# must find no unchecked error that scripts/errcheck-baseline.txt does not
# list: the baseline is the errors nobody checked when the rule came in, and
# it only gets shorter. Handle a new one, or discard it in the open with
# `_ =`.
#
# What errcheck is not asked about, so that the rule is one people can keep:
#   - writing with fmt.Fprint, Fprintf and Fprintln (scripts/errcheck-exclude.txt);
#   - a deferred Close or Rollback. It is meant as the backstop behind a
#     checked one, and nothing here checks that one is there: a file that is
#     written and only closed by defer loses its last error unseen;
#   - test files.
#
# Both tools read the tree as each operating system Tenant is built for sees
# it, whichever one this runs on. Code under a build tag of the project's own
# (procprotecttest and the like) is not read. The versions are pinned so that
# a new release of a tool cannot fail a build nobody changed.
#
# ponytail: a baseline line is a file and a statement, without its line
# number, so a second unchecked copy of a listed statement in the same file is
# not seen. Count them if that ever hides one.
set -eu
cd "$(dirname "$0")/.."

case "${1:-}" in
"" | -update) ;;
*)
	echo "usage: sh scripts/lint.sh [-update]" >&2
	exit 2
	;;
esac

bin=$(go env GOBIN)
[ -n "$bin" ] || bin=$(go env GOPATH)/bin
# need NAME MODULE-PATH VERSION: install the tool unless that version is there
# already (go install asks the module proxy even then).
need() {
	go version -m "$bin/$1" 2>/dev/null | grep -q "[[:space:]]$3[[:space:]]" || go install "$2@$3"
}
need staticcheck honnef.co/go/tools/cmd/staticcheck v0.8.2 # 2026.2.2
need errcheck github.com/kisielk/errcheck v1.30.0

fail=0
"$bin/staticcheck" -matrix ./... <<'MATRIX' || fail=1
linux: GOOS=linux
darwin: GOOS=darwin
windows: GOOS=windows
MATRIX

baseline=scripts/errcheck-baseline.txt
raw=$(mktemp) cut=$(mktemp) found=$(mktemp) listed=$(mktemp)
trap 'rm -f "$raw" "$cut" "$found" "$listed"' EXIT
for os in linux darwin windows; do
	# errcheck exits 1 when it finds something, and 2 when it could not run.
	GOOS=$os "$bin/errcheck" -ignoretests -exclude scripts/errcheck-exclude.txt ./... >>"$raw" || [ $? -eq 1 ]
done
# A finding becomes "file<TAB>statement": its line number goes, because lines
# move, and so does a comment after the statement, because comments change.
# One step at a time, so that a step that fails stops the script.
tab=$(printf '\t')
sed -E -e "s/:[0-9]+:[0-9]+:[[:space:]]*/$tab/" -e 's/[[:space:]]+\/\/.*$//' "$raw" >"$cut"
grep -vE "${tab}defer .*\.(Close|Rollback)\(\)\$" "$cut" >"$raw" || [ $? -eq 1 ]
LC_ALL=C sort -u "$raw" >"$found"
# The baseline is sorted here too: comm needs it so, and a line moved by hand
# should not fail the check.
LC_ALL=C sort -u "$baseline" >"$listed"

if [ "${1:-}" = -update ]; then
	LC_ALL=C comm -12 "$found" "$listed" >"$raw"
	cat "$raw" >"$baseline"
	cat "$raw" >"$listed"
fi
new=$(LC_ALL=C comm -23 "$found" "$listed")
if [ -n "$new" ]; then
	printf '%s\n' "unchecked errors that $baseline does not list:" "$new"
	fail=1
fi
exit $fail
