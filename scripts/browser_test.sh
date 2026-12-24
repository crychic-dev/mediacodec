#!/bin/sh
# Runs "go test" for GOOS=js GOARCH=wasm in a real browser, where the
# WebCodecs backend has something to drive, with ffmpeg on this machine as
# the oracle (see internal/testkit/browserexec). Arguments go to "go test"; without
# any, the conformance tests of the root package, of audiocodec and of the
# codecs in containers (internal/testkit/containertest) run.
#
#   scripts/browser_test.sh
#   scripts/browser_test.sh -run 'Decode' -v .
#   MEDIACODEC_BROWSER_HEADED=1 scripts/browser_test.sh
#   MEDIACODEC_BROWSER=/Applications/Firefox.app/Contents/MacOS/firefox scripts/browser_test.sh
#
# Needs: Chrome, Chromium or Edge (or MEDIACODEC_BROWSER; Firefox works,
# with fewer tests passing, see docs/video.md), ffmpeg and
# ffprobe. Whether the codecs behind WebCodecs are hardware ones is the
# browser's answer; a headless browser on a machine without a GPU has
# none, and the hardware tests skip.
set -eu
cd "$(dirname "$0")/.."
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
# "go test" looks for go_js_wasm_exec on PATH to run a js/wasm test binary.
go build -o "$WORK/go_js_wasm_exec" ./internal/testkit/browserexec
[ $# -gt 0 ] || set -- . ./audiocodec ./internal/testkit/containertest
PATH="$WORK:$PATH" CGO_ENABLED=0 GOOS=js GOARCH=wasm go test -count=1 "$@"
