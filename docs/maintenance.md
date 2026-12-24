# Maintenance

## Fork

- Forked from [shibukawa/hwmediacodec](https://github.com/shibukawa/hwmediacodec) v0.6.0 (a9baf9a). Developed on branch `crychic` as module `github.com/crychic-dev/mediacodec`.
- Upstream fixes are taken with `git cherry-pick -x`.
- Licence stays Apache-2.0.

## Design decisions

- **Selection**: platform hardware, then platform software, then codecs in the binary. Any open failure moves on; only a cancelled context stops the chain ([selection](selection.md)).
- **FFI**: native APIs load at run time through purego (`golang.org/x/sys/windows` on Windows). No hand-written C bridge. cgo only where purego's loader needs it: Android and iOS.
- **Software fallbacks**: Go codecs (govpx, gopus, gomp3, goflac, govorbis) and C decoders compiled to Go assembly (dav1d, OpenH264, libde265). No FFmpeg runtime dependency.
- **Audio**: AAC only through OS codecs or installed libraries, never bundled. Opus through the platform, libopus, or gopus. MP3, FLAC and Vorbis through the platform, then Go.

## Regenerating the Go assembly

The generated files under `internal/dav1d/cdav1d`, `internal/openh264/copenh264` and `internal/libde265/cde265` are committed. Each script pins the source tarball by SHA-256 and the goasm checkout by tree hash, and fails on any other tree.

| Script | Source | goasm tree | Extra input |
| --- | --- | --- | --- |
| `scripts/gen-dav1d.sh [-check] GOASM [TARBALL]` | dav1d 1.5.5 | `ac1a6857d1a5…` (`goasm_tree` in the script) | `LLVM_BIN`: LLVM 22.1.8 |
| `scripts/gen-openh264.sh [-check] GOASM [TARBALL]` | OpenH264 2.7.0 | `46d1d02d07aa…` (`tree` in `gen-cxx.sh`) | LLVM from `GOASM/scripts/llvm-bin.sh` |
| `scripts/gen-libde265.sh [-check] GOASM [TARBALL]` | libde265 1.1.3 | same | `LIBCXX`: libc++ 22 `include/c++/v1` |

- `-check` regenerates into a temporary directory and fails unless the committed files match.
- To move goasm, update the pinned tree hash and regenerate.
- `internal/goasm/host` must equal goasm's `host/`; the scripts check or copy it.
- `GEN_JOBS` sets parallelism (default 8).

## Copied decoders

Two Go decoders are copied into the module because they needed fixes. The first commit of each copy changes only import paths and what `go vet` reports; `git log -p` on the directory shows every change since.

| Copy | Source | Changes |
| --- | --- | --- |
| `audiocodec/internal/gomp3/internal` | go-mp3 v0.3.4, `internal/` | MPEG-2.5 bands and rates; intensity stereo from the right channel's positions into both channels, MPEG-2 intensity scale factors and ratios; stereo processing before the short-block reorder, as ffmpeg does; MPEG-2 mixed-block scale factors; 8 kHz short-block region; a frame whose bit reservoir is missing decodes to silence; float output in the stream's channels |
| `audiocodec/internal/govorbis/internal/vorbis` | jfreymuth/vorbis v1.0.2 | A floor without partitions reads no class, which 5.1 streams (their LFE floor) need |

To move a copy, compare the new upstream release with the copy's first commit and carry the changes over. The vorbis fix is not in upstream `master` (2026-03-30).

## Patches

Applied from `internal/<name>/patches/` with `git apply` before generation.

| Patch | Fixes | Upstream |
| --- | --- | --- |
| `openh264/0001-b-slice-fixes-from-pr4045` | B_Skip inner deblocking strength, bi-predicted 4x4 temporary offset, temporal direct reference cache under CAVLC | [cisco/openh264#4045](https://github.com/cisco/openh264/pull/4045), open, not in 2.7.0 |
| `openh264/0002-direct-sub8x8-keeps-mb-lists` | A spatial direct sub-macroblock of B_8x8 cleared the macroblock's list flags, so colocated prediction differed from ffmpeg | Own fix |
| `libde265/0001-contextmodel-no-stringstream` | Replaces `std::stringstream` in a debug helper | Build fix for goasm |
| `libde265/0002-cabac-asm-off-by-macro` | Adds `DE265_NO_CABAC_ASM` to disable x86 inline assembly | Build fix for goasm |
| `libde265/0003-sao-chroma-slice-address` | SAO looked up the slice of chroma CTBs at chroma coordinates, breaking later slices | [strukturag/libde265#547](https://github.com/strukturag/libde265/issues/547) |
