#!/bin/sh
# Runs the vaapi backend end to end, without a GPU, against the fake VA
# driver in video/internal/platform/vaapi/testdata/fakedriver: the test binary is
# compiled here and run against libva and the fake driver built with gcc.
# The driver checks every buffer the backend hands it through the libva C
# headers; see fakevaapi_linux_test.go. libva is given /dev/null as its
# DRM device, which a preloaded shim (fake_drm.c) makes acceptable.
#
# By default this runs inside a docker container (or podman via
# DOCKER=podman). Pass --nix (or set NO_DOCKER=1) to build and run
# natively on Linux using nix without docker; this is also chosen
# automatically on Linux when docker is unavailable and nix is on PATH.
#
# The tests run once per driver personality:
#   packed   VA_ENC_PACKED_HEADER_* mask the encoder reports
#            (1 sequence only, as Mesa; 5 sequence and slice, as Intel; 0 none)
#   hevc     1 when the driver reports HEVC block sizes and features
#   derive   1 when vaDeriveImage works, 0 to force vaGetImage/vaPutImage
#
# TESTFLAGS is passed to the test binary (for example TESTFLAGS=-test.v).
# GO overrides the go binary (default: go).
set -eu
cd "$(dirname "$0")/.."

use_nix=${NO_DOCKER:-0}
if [ "${1:-}" = "--nix" ]; then
  use_nix=1
  shift
fi

go=${GO:-go}
docker=${DOCKER:-docker}
src=video/internal/platform/vaapi/testdata/fakedriver
# FAKE_VA_MODES overrides the personalities: "packed hevc derive" triples
# separated by semicolons.
modes=${FAKE_VA_MODES:-"1 1 1;5 0 0;0 1 0;5 1 1"}

if [ "$use_nix" = 0 ] && [ -z "${PLATFORM:-}" ] && [ "$(uname -s)" = Linux ] && ! command -v "$docker" >/dev/null 2>&1 && command -v nix >/dev/null 2>&1; then
  use_nix=1
fi

if [ "$use_nix" != 0 ]; then
  if [ "$(uname -s)" != Linux ]; then
    echo "--nix requires a Linux host" >&2
    exit 1
  fi
  case $(uname -m) in
    aarch64 | arm64) arch=arm64 ;;
    x86_64 | amd64) arch=amd64 ;;
    *) echo "unsupported host architecture" >&2; exit 1 ;;
  esac
  mkdir -p bin/fakevaapi
  CGO_ENABLED=0 GOOS=linux GOARCH=$arch "$go" test -c -o bin/fakevaapi/mediacodec.test ./video

  libva=$(nix build --no-link --print-out-paths nixpkgs#libva)
  libva_dev=$(nix build --no-link --print-out-paths nixpkgs#libva.dev)
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  mkdir -p "$tmp/drv" "$tmp/run"

  nix shell nixpkgs#gcc -c sh -c '
    gcc -O1 -Wall -Wno-unused-parameter -I"$1/include" -shared -fPIC -o "$2/fake_drv_video.so" "$3/fake_drv_video.c" &&
    gcc -O1 -Wall -shared -fPIC -o "$2/libfakedrm.so" "$3/fake_drm.c"
  ' sh "$libva_dev" "$tmp/drv" "$PWD/$src"

  testbin=$PWD/bin/fakevaapi/mediacodec.test
  status=0
  old_ifs=$IFS
  IFS=';'
  for mode in $modes; do
    IFS=$old_ifs
    set -- $mode
    echo "== packed headers $1, HEVC attributes $2, vaDeriveImage $3"
    nix shell nixpkgs#ffmpeg nixpkgs#libaom.bin -c sh -c '
      cd "$1" &&
      LD_LIBRARY_PATH="$2${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}" \
      LD_PRELOAD="$3/libfakedrm.so" \
      FAKE_VA_PACKED="$4" FAKE_VA_HEVC_ATTRS="$5" FAKE_VA_DERIVE="$6" \
      FAKE_VA_LOG="$7" \
      LIBVA_DRIVERS_PATH="$3" LIBVA_DRIVER_NAME=fake \
      MEDIACODEC_VAAPI_DEVICE=/dev/null MEDIACODEC_BACKENDS=vaapi \
      MEDIACODEC_TEST_FAKE_VAAPI=1 \
      "$8" -test.count=1 -test.run FakeVAAPI $9
    ' sh "$tmp/run" "$libva/lib" "$tmp/drv" "$1" "$2" "$3" "$tmp/fake-va.log" "$testbin" "${TESTFLAGS:-}" || status=1
  done
  exit $status
fi

image=mediacodec-vafake
# PLATFORM (for example linux/amd64) runs the container, and so the test
# binary, on another architecture than the host's through emulation.
platform=
if [ -n "${PLATFORM:-}" ]; then
  platform="--platform $PLATFORM"
  image=$image-$(echo "$PLATFORM" | tr '/' '-')
fi

$docker build -q $platform -t "$image" "$src" >/dev/null
case $($docker run --rm $platform "$image" uname -m) in
  aarch64 | arm64) arch=arm64 ;;
  x86_64 | amd64) arch=amd64 ;;
  *) echo "unsupported container architecture" >&2; exit 1 ;;
esac
mkdir -p bin/fakevaapi
CGO_ENABLED=0 GOOS=linux GOARCH=$arch "$go" test -c -o bin/fakevaapi/mediacodec.test ./video

status=0
old_ifs=$IFS
IFS=';'
for mode in $modes; do
  IFS=$old_ifs
  set -- $mode
  echo "== packed headers $1, HEVC attributes $2, vaDeriveImage $3"
  $docker run --rm $platform \
    -v "$PWD/bin/fakevaapi:/work/bin:ro" -v "$PWD/$src:/work/src:ro" \
    -e FAKE_VA_PACKED="$1" -e FAKE_VA_HEVC_ATTRS="$2" -e FAKE_VA_DERIVE="$3" \
    -e FAKE_VA_LOG=/tmp/fake-va.log \
    -e LIBVA_DRIVERS_PATH=/tmp/drv -e LIBVA_DRIVER_NAME=fake \
    -e MEDIACODEC_VAAPI_DEVICE=/dev/null -e MEDIACODEC_BACKENDS=vaapi \
    -e MEDIACODEC_TEST_FAKE_VAAPI=1 \
    "$image" sh -c '
      mkdir -p /tmp/drv /tmp/run &&
      gcc -O1 -Wall -Wno-unused-parameter -shared -fPIC -o /tmp/drv/fake_drv_video.so /work/src/fake_drv_video.c &&
      gcc -O1 -Wall -shared -fPIC -o /tmp/drv/libfakedrm.so /work/src/fake_drm.c &&
      cd /tmp/run &&
      LD_PRELOAD=/tmp/drv/libfakedrm.so /work/bin/mediacodec.test -test.count=1 -test.run FakeVAAPI $1
    ' sh "${TESTFLAGS:-}" || status=1
done
exit $status
