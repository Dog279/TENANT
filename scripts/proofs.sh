#!/bin/sh
# proofs.sh: has the Gobra verifier check the verified cores
# (docs/VERIFIED-CORES.md). The Proofs job in CI runs exactly this.
#
#   sh scripts/proofs.sh               every directory in PACKAGES
#   sh scripts/proofs.sh internal/x    the directories named
#
# It needs Docker with a Linux engine, and nothing else: Gobra, its Java and
# its solver come in the image. The repository is mounted read-only and the
# container has no network.
set -eu

# Gobra's own image at release v26.09, by digest: a tag can be moved to other
# content, a digest cannot. To take a newer release, change the tag and the
# digest together, run this script, and say so in docs/VERIFIED-CORES.md.
IMAGE="ghcr.io/viperproject/gobra:v26.09@sha256:5e96431b06c2e6209aa767df9153bb4cf8b2620598598f1d7d3f3a74c09c14f9"

# Every directory that holds a core. internal/archtest (TestVerifiedCores)
# fails when this list and its own list of cores differ.
PACKAGES="cmd/tenant internal/approval internal/fleet internal/logs/store internal/plugins/desktop internal/sandbox internal/selfupdate"

# A proof that does not hold often gets no answer at all: the solver runs
# until something stops it. So each directory has a time limit in seconds, and
# reaching it is a failure. The slowest directory takes about a minute.
LIMIT="${PROOFS_LIMIT:-600}"

if [ $# -gt 0 ]; then
	PACKAGES="$*"
fi

# The folder Docker mounts. Git Bash on Windows has to hand Docker a Windows
# path (pwd -W) and must not rewrite the paths inside the container.
root=$(cd "$(dirname "$0")/.." && { pwd -W 2>/dev/null || pwd; })
export MSYS_NO_PATHCONV=1

failed=""
for p in $PACKAGES; do
	echo "== $p"
	# In a directory Gobra reads the files that carry its header and no other.
	# With none it stops with "no sources found". Say here what that means.
	if ! grep -q -s -E '//[[:space:]]*\+gobra' "$root/$p"/*.go "$root/$p"/*.gobra; then
		echo "proofs: $p has no file with the Gobra header: nothing would be checked." >&2
		failed="$failed $p"
		continue
	fi
	code=0
	docker run --rm --network none -v "$root:/work:ro" --entrypoint timeout "$IMAGE" "$LIMIT" \
		java -Xss128m -jar /gobra/gobra.jar -p "/work/$p" --onlyFilesWithHeader || code=$?
	case $code in
	0) ;;
	124)
		echo "proofs: $p: no answer in $LIMIT seconds. That is how a claim that does not hold usually shows: read it as not proven." >&2
		failed="$failed $p"
		;;
	125 | 126 | 127)
		echo "proofs: $p: Docker could not run the image (exit $code). Nothing was checked." >&2
		failed="$failed $p"
		;;
	*)
		echo "proofs: $p: not proven (exit $code)." >&2
		failed="$failed $p"
		;;
	esac
done

if [ -n "$failed" ]; then
	echo "proofs: FAILED:$failed" >&2
	exit 1
fi
echo "proofs: every core is verified."
