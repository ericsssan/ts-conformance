#!/bin/sh
# Builds tsrs-test from the pinned tsrs release inside containers
# (DESIGN.md 3.2, Build), so that no tsrs or dependency code runs on the host.
#
#   build.sh <docker|podman> <empty work directory>
#
# Writes <work>/adapter/bin/tsrs-test, the empty list it reads under
# <work>/adapter/src, and <work>/checker-version. The fetch
# step has the network and runs no build scripts; the build step runs them
# and has no network. Neither gets the checkout, the runner's environment or
# a token.
set -eu
[ $# -eq 2 ] || { echo "usage: $0 <docker|podman> <work directory>" >&2; exit 2; }
runtime=$1
mkdir -p "$2"
work=$(cd "$2" && pwd)

# The release and the commit its tag names. The image has the Rust version of
# the release's rust-toolchain.toml; change them together.
tag=v7.1.0
commit=a65767fabed748f84e7293abfa4c853a02f560be
rust=1.100.1
# rustc 1.100.1 on Debian bookworm (the run image), pinned by digest.
image=docker.io/library/rust@sha256:ee8a3230f0354f37138a93947f3e75893448215e160623e125340aa2da114b1d
cmake=3.31.12
case $(uname -m) in
	x86_64) arch=x86_64 sha=0dc2e9a6860f06bf10bd8fadc03e35d9eeb4df46e33763a7e480e987758f385c ;;
	arm64 | aarch64) arch=aarch64 sha=83f8fd91d2038a56556e1400390fcfe42f79602940c494f6c6f1cdae7f9e7f40 ;;
	*) echo "build.sh: no cmake for $(uname -m)" >&2; exit 1 ;;
esac

mkdir "$work/src" "$work/cargo" "$work/target" "$work/tools" "$work/adapter" "$work/adapter/bin"

sandbox() {
	"$runtime" run --rm --user "$(id -u):$(id -g)" $userns \
		--read-only --cap-drop ALL --security-opt no-new-privileges \
		--pids-limit 2048 --memory 14g --memory-swap 14g \
		--tmpfs /tmp:size=2g -e HOME=/tmp -e CARGO_HOME=/cargo \
		-e RUSTUP_TOOLCHAIN=$rust "$@"
}
# Rootless podman maps the caller's uid only with keep-id.
userns=
[ "$runtime" != podman ] || userns=--userns=keep-id

# The commit is checked, so the source is what the pin names. .cargo
# directories could name commands for cargo to run, so they are removed
# (DESIGN.md 3.2).
sandbox -v "$work/src:/src" -w /src -v "$work/cargo:/cargo" -v "$work/tools:/tools" \
	-e COMMIT=$commit -e CMAKE=$cmake -e ARCH=$arch -e SHA=$sha "$image" sh -euc '
	export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null GIT_TERMINAL_PROMPT=0
	git init -q .
	git -c fetch.fsckObjects=true fetch -q --depth 1 https://github.com/oxc-project/tsrs.git "$COMMIT"
	git -c core.autocrlf=false checkout -q --detach FETCH_HEAD
	[ "$(git rev-parse HEAD)" = "$COMMIT" ]
	find . -name vendor -prune -o -name .cargo -prune -exec rm -rf {} +
	curl -fsSL --proto "=https" --retry 3 -o /tmp/cmake.tar.gz \
		"https://github.com/Kitware/CMake/releases/download/v$CMAKE/cmake-$CMAKE-linux-$ARCH.tar.gz"
	echo "$SHA  /tmp/cmake.tar.gz" | sha256sum -c -
	tar -xzf /tmp/cmake.tar.gz -C /tools --strip-components=1
	cargo fetch --locked'

# tsrs-test reads testdata/known-differences.txt under the directory it was
# compiled in, so compile where the run sandbox mounts the adapter.
sandbox --network none -v "$work/src:/adapter/src:ro" -w /adapter/src -v "$work/cargo:/cargo" -v "$work/tools:/tools:ro" \
	-v "$work/target:/target" "$image" sh -euc '
	export PATH="/tools/bin:$PATH"
	cargo build --release --locked --offline -j 4 --target-dir /target -p tsrs_testrunner --bin tsrs-test
	# cargo hardlinks the binary; the copy has one link.
	cp /target/release/tsrs-test /target/tsrs-test-copy'

# Only a regular file with one link leaves the build directory.
bin=$work/target/tsrs-test-copy
[ -f "$bin" ] && [ ! -L "$bin" ] && [ -z "$(find "$bin" -links +1)" ] ||
	{ echo "build.sh: no plain binary at $bin" >&2; exit 1; }
cp "$bin" "$work/adapter/bin/tsrs-test"
# The list names differences from baselines, which the run has none of, so
# it is empty. The crate directory is there for the ".." in the path.
mkdir -p "$work/adapter/src/crates/tsrs_testrunner" "$work/adapter/src/testdata"
: >"$work/adapter/src/testdata/known-differences.txt"
echo "$tag ($(echo $commit | cut -c1-8))" >"$work/checker-version"
