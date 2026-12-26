#!/bin/sh
set -eu

usage() {
    echo "usage: sh tools/span-dumper/build.sh fetch|build /absolute/scratch-directory" >&2
    exit 2
}
[ "$#" -eq 2 ] || usage
phase=$1
scratch=$2
case "$scratch" in /*) ;; *) usage ;; esac
tools=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
checkout="$scratch/typescript"
pin=1e4744d68260a7cb91b62b12edc3f6a2187faaf1
# tests/lib holds the declaration files some test cases compile against
# (react.d.ts and others), from the pin's tsc/_submodules/TypeScript gitlink,
# as corpus.lock's submodule_commit.
lib_checkout="$scratch/typescript-tests"
lib_pin=4d4f005c8541e0255a9d8791205fdce326e462bc

# Use the existing local Go toolchain. Dependencies are verified using the
# go.sum from the pinned checkout and the public checksum database.
export GOMAXPROCS=4 GOTOOLCHAIN=local GOWORK=off GOENV=off GOFLAGS=
export GOPRIVATE= GONOPROXY= GONOSUMDB= GOINSECURE= GOSUMDB=sum.golang.org
export GOMODCACHE="$scratch/modules" GOCACHE="$scratch/build-cache"

unset $(git rev-parse --local-env-vars)
export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null GIT_TERMINAL_PROMPT=0
export GIT_TEMPLATE_DIR=

case "$phase" in
    fetch)
        mkdir "$checkout"
        git init -q "$checkout"
        cd "$checkout"
        git config core.autocrlf false
        git config fetch.fsckObjects true
        git remote add origin https://github.com/microsoft/TypeScript.git
        git fetch --depth 1 --filter=blob:none origin "$pin"
        [ "$(git rev-parse FETCH_HEAD)" = "$pin" ]
        git sparse-checkout set --no-cone '/tsc/go.mod' '/tsc/go.sum' '/tsc/internal/'
        git checkout --detach "$pin"
        cd tsc
        GOPROXY=https://proxy.golang.org go mod download
        GOPROXY=off go mod verify
        git diff --exit-code HEAD -- go.mod go.sum
        [ "$(git rev-parse "$pin:tsc/_submodules/TypeScript")" = "$lib_pin" ]
        mkdir "$lib_checkout"
        git init -q "$lib_checkout"
        cd "$lib_checkout"
        git config core.autocrlf false
        git config fetch.fsckObjects true
        git remote add origin https://github.com/microsoft/TypeScript.git
        git fetch --depth 1 --filter=blob:none origin "$lib_pin"
        [ "$(git rev-parse FETCH_HEAD)" = "$lib_pin" ]
        git sparse-checkout set --no-cone '/tests/lib/'
        git checkout --detach "$lib_pin"
        ;;
    build)
        cd "$checkout"
        [ "$(git rev-parse HEAD)" = "$pin" ]
        # Never lazy-fetch source during the build. The checkout deliberately
        # excludes testdata, the test corpus, and the .types answers.
        export GIT_NO_LAZY_FETCH=1 GOPROXY=off
        git diff --exit-code HEAD
        untracked=$(git ls-files --others)
        if [ -n "$untracked" ]; then
            echo "compiler checkout must be clean" >&2
            exit 1
        fi
        walker=tsc/internal/testutil/tsbaseline/type_symbol_baseline.go
        entry=tsc/internal/testutil/tsbaseline/tsconformance_dump_test.go
        protocol=tsc/internal/testutil/tsbaseline/tsconformance_protocol_test.go
        util=tsc/internal/testutil/harnessutil
        libs=$util/tsconformance_lib
        [ ! -e "$entry" ] && [ ! -e "$protocol" ] && [ ! -e "$libs" ]
        [ "$(git -C "$lib_checkout" rev-parse HEAD)" = "$lib_pin" ]
        git -C "$lib_checkout" diff --exit-code HEAD
        # dash needs explicit signal handlers to run the EXIT cleanup.
        trap 'cd "$checkout"; rm -rf "$entry" "$protocol" "$libs"; git restore -- "$walker" "$util/harnessutil.go" tsc/internal/repo/paths.go' EXIT
        trap 'exit 129' HUP
        trap 'exit 130' INT
        trap 'exit 143' TERM
        git apply --unidiff-zero "$tools/walker.patch" "$tools/harnessutil.patch"
        cp -R "$lib_checkout/tests/lib" "$libs"
        cp "$tools/dump_test.go.txt" "$entry"
        cp "$tools/protocol_test.go.txt" "$protocol"
        cd tsc
        go mod verify
        CGO_ENABLED=0 go test -p 4 -mod=readonly -c -o "$scratch/span-dumper" ./internal/testutil/tsbaseline
        ;;
    *) usage ;;
esac
