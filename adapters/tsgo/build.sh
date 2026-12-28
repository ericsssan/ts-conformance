#!/bin/sh
# Builds the tsgo adapter, the Tier 2 span dumper, inside containers with
# tools/span-dumper/build.sh.
#
#   build.sh <docker|podman> <empty work directory>
#
# Writes <work>/adapter/bin/tsgo-adapter. The fetch step has the network; the
# build step has none. The harness records the pin as the version.
set -eu
[ $# -eq 2 ] || { echo "usage: $0 <docker|podman> <work directory>" >&2; exit 2; }
runtime=$1
repo=$(cd "$(dirname "$0")/../.." && pwd)
mkdir -p "$2"
work=$(cd "$2" && pwd)
# The pinned compiler needs a newer Go than the harness: Go 1.26 on Debian
# bookworm, pinned by digest.
image=docker.io/library/golang@sha256:d82c8c8dab5c865232fec0667bc1d1e7796800739ec1cac0c9ba88dd744adeb0

mkdir "$work/scratch" "$work/scratch/tmp" "$work/adapter" "$work/adapter/bin"
cp -R "$repo/tools/span-dumper" "$work/tools"

sandbox() {
	"$runtime" run --rm --user "$(id -u):$(id -g)" $userns \
		--read-only --cap-drop ALL --security-opt no-new-privileges \
		--pids-limit 2048 --memory 8g --memory-swap 8g \
		--tmpfs /tmp:size=1g -e HOME=/tmp -e GOTMPDIR=/scratch/tmp \
		-v "$work/tools:/tools:ro" -v "$work/scratch:/scratch" -w /scratch "$@"
}
userns=
[ "$runtime" != podman ] || userns=--userns=keep-id

sandbox "$image" sh /tools/build.sh fetch /scratch
sandbox --network none "$image" sh /tools/build.sh build /scratch

bin=$work/scratch/span-dumper
[ -f "$bin" ] && [ ! -L "$bin" ] && [ -z "$(find "$bin" -links +1)" ] ||
	{ echo "build.sh: no plain binary at $bin" >&2; exit 1; }
cp "$bin" "$work/adapter/bin/tsgo-adapter"
