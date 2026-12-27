#!/bin/sh
# Builds the Ezno adapter inside containers (DESIGN.md 3.2, Build), so that no
# dependency code runs on the host.
#
#   build.sh <docker|podman> <empty work directory>
#
# Writes <work>/adapter/bin/ezno-adapter, a static Linux binary. The fetch
# step has the network and runs no dependency code; the build step runs build
# scripts and macros and has no network. Neither gets the checkout, the
# runner's environment or a token.
set -eu
[ $# -eq 2 ] || { echo "usage: $0 <docker|podman> <work directory>" >&2; exit 2; }
runtime=$1
src=$(cd "$(dirname "$0")" && pwd)
mkdir -p "$2"
work=$(cd "$2" && pwd)
# rustc 1.89.0 on Debian bookworm, pinned by digest.
image=docker.io/library/rust@sha256:d7fc7de78bb8c1469933aeecbf801314d30d7d6e9f0578bba4cfa285bfa37fe6

mkdir "$work/src" "$work/cargo" "$work/target" "$work/adapter" "$work/adapter/bin"
cp -R "$src/Cargo.toml" "$src/Cargo.lock" "$src/src" "$work/src/"

sandbox() {
	"$runtime" run --rm --user "$(id -u):$(id -g)" $userns \
		--read-only --cap-drop ALL --security-opt no-new-privileges \
		--pids-limit 512 --memory 4g --memory-swap 4g \
		--tmpfs /tmp:size=1g -e HOME=/tmp -e CARGO_HOME=/cargo \
		-v "$work/src:/src:ro" -w /src "$@"
}
# Rootless podman maps the caller's uid only with keep-id.
userns=
[ "$runtime" != podman ] || userns=--userns=keep-id

sandbox -v "$work/cargo:/cargo" "$image" cargo fetch --locked
# Static, so that it runs in the adapter's image; --target keeps the flag off
# the build scripts and macros.
sandbox --network none -v "$work/cargo:/cargo" -v "$work/target:/target" "$image" sh -c '
	host=$(rustc -vV | sed -n "s/^host: //p")
	cargo test --locked --offline -j 4 --target-dir /target &&
	RUSTFLAGS="-C target-feature=+crt-static" cargo build --release --locked --offline \
		-j 4 --target-dir /target --target "$host" &&
	cp "/target/$host/release/ezno-adapter" /target/ezno-adapter'

# Only a regular file with one link leaves the build directory.
bin=$work/target/ezno-adapter
[ -f "$bin" ] && [ ! -L "$bin" ] && [ -z "$(find "$bin" -links +1)" ] ||
	{ echo "build.sh: no plain binary at $bin" >&2; exit 1; }
cp "$bin" "$work/adapter/bin/ezno-adapter"
