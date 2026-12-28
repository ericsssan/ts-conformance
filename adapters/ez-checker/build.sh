#!/bin/sh
# Builds the ez-checker adapter and fetches the pinned ez-checker release.
#
#   build.sh <docker|podman> <empty work directory>
#
# Writes <work>/adapter/bin/{ez-checker-adapter,ez-checker} for Linux and
# <work>/checker-version. The adapter is this repository's own code and is
# built on the host. ez-checker is downloaded, checked against the sha256
# below and never run here.
set -eu
[ $# -eq 2 ] || { echo "usage: $0 <docker|podman> <work directory>" >&2; exit 2; }
repo=$(cd "$(dirname "$0")/../.." && pwd)
mkdir -p "$2"
work=$(cd "$2" && pwd)

# The release and the commit its tag names. Change these and the hashes
# together.
tag=v0.2.0
commit=1e8fc70f
case $(uname -m) in
	x86_64) arch=x64 goarch=amd64 sha=9703ea6eec82a6fea5eacc8640cf1e53724aca7b4f8a799cf7f876f198769f27 ;;
	arm64 | aarch64) arch=arm64 goarch=arm64 sha=5b1632c8e62d0c6b2756f0bf15ba9c49af0bbc83856f2eae0da7f124b2182bb5 ;;
	*) echo "build.sh: no release for $(uname -m)" >&2; exit 1 ;;
esac
name=ez-checker-$tag-linux-$arch

mkdir "$work/download" "$work/adapter" "$work/adapter/bin"
curl -fsSL --proto '=https' --retry 3 -o "$work/download/$name.tar.gz" \
	"https://github.com/ericsssan/ez-checker/releases/download/$tag/$name.tar.gz"
if command -v sha256sum >/dev/null; then sum=sha256sum; else sum='shasum -a 256'; fi
[ "$($sum <"$work/download/$name.tar.gz" | cut -d' ' -f1)" = "$sha" ] ||
	{ echo "build.sh: $name.tar.gz does not match its pinned sha256" >&2; exit 1; }
tar -xzf "$work/download/$name.tar.gz" -C "$work/download" "$name/ez-checker"
bin=$work/download/$name/ez-checker
[ -f "$bin" ] && [ ! -L "$bin" ] ||
	{ echo "build.sh: no plain binary at $bin" >&2; exit 1; }
cp "$bin" "$work/adapter/bin/ez-checker"

(cd "$repo" && CGO_ENABLED=0 GOOS=linux GOARCH=$goarch \
	go build -p 4 -trimpath -o "$work/adapter/bin/ez-checker-adapter" ./adapters/ez-checker)
echo "$tag ($commit)" >"$work/checker-version"
