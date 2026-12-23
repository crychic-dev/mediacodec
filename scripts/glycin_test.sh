#!/bin/sh
# Runs the picture package's tests with glycin from nixpkgs: libglycin-2
# on LD_LIBRARY_PATH and its loaders on XDG_DATA_DIRS, which glycin reads
# when the process starts. Arguments go to "go test" (default:
# ./picture/...). Needs nix; put ffmpeg on PATH for the reference
# comparisons.
set -eu
cd "$(dirname "$0")/.."
lib=$(nix build --no-link --print-out-paths nixpkgs#libglycin)
loaders=$(nix build --no-link --print-out-paths nixpkgs#glycin-loaders)
[ $# -gt 0 ] || set -- ./picture/...
LD_LIBRARY_PATH="$lib/lib${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}" \
XDG_DATA_DIRS="$loaders/share${XDG_DATA_DIRS:+:$XDG_DATA_DIRS}" \
  go test -count=1 "$@"
