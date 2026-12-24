# Build

## Targets and cgo

The library has no cgo code. Native libraries load at run time through purego (`golang.org/x/sys/windows` on Windows).

| Target | `CGO_ENABLED` | Notes |
| --- | --- | --- |
| linux/amd64, linux/arm64 | 0 | |
| windows/amd64 | 0 | NVIDIA and Media Foundation |
| windows/arm64 | 0 | Media Foundation only |
| darwin/arm64, darwin/amd64 | 0 | Apple Silicon is the supported Mac |
| ios/arm64 | 1 | purego needs the cgo runtime. Xcode clang with the SDK in `CGO_CFLAGS`/`CGO_LDFLAGS` |
| android/arm64, android/amd64 | 1 | purego's loader needs the cgo runtime. NDK clang; API 28 minimum |
| js/wasm | — | Standard Go toolchain; WebCodecs needs a secure context |

Other targets build with no platform backend and the Go codecs that apply. [scripts/crossbuild.sh](../scripts/crossbuild.sh) and [scripts/mobilebuild.sh](../scripts/mobilebuild.sh) build them ([testing](testing.md)).

## Build tags

| Tag | Effect |
| --- | --- |
| `mediacodec_nolibav` | Drops the libavcodec audio backend on Linux, so FFmpeg is never loaded. AAC decode then needs libfdk-aac |
| `mediacodec_noopenh264` | Drops the `openh264` backend |
| `mediacodec_nolibde265` | Drops the `libde265` backend and its LGPL code |
| `mediacodec_typecheck` | Type-checks the Android backends on any host; for `go vet` only |

## vet

Run `go vet -asmdecl=false ./...`. The asmdecl check does not know goasm's calling convention.

## Licences and patents

| Code | Licence | File |
| --- | --- | --- |
| This module | Apache-2.0 | [LICENSE](../LICENSE) |
| dav1d 1.5.5 | BSD-2-Clause | `video/internal/soft/dav1d/COPYING` |
| OpenH264 2.7.0 | BSD-2-Clause | `video/internal/soft/openh264/LICENSE` |
| libde265 1.1.3 | LGPL-3.0-or-later | `video/internal/soft/libde265/COPYING` |
| libc++ 22.1.8 (in libde265) | Apache-2.0 WITH LLVM-exception | `video/internal/soft/libde265/LICENSE.libcxx` |
| musl (in the generated decoders) | MIT | `video/internal/soft/dav1d/COPYRIGHT.musl` |
| goasm host runtime | MIT | `video/internal/soft/goasm/LICENSE` |
| govpx, gopus | BSD-3-Clause | Go modules |
| crychic-dev/go-mp3 (fork of hajimehoshi/go-mp3 v0.3.4) | Apache-2.0 | Go module |
| crychic-dev/vorbis (fork of jfreymuth/vorbis v1.0.2) | MIT | Go module |
| mewkiz/flac, mewkiz/pkg, mewpkg/term | Unlicense | Go modules |
| icza/bitio (in mewkiz/flac) | Apache-2.0 | Go module |

- The software H.264 and HEVC decoders are built from source and carry no patent licence.
- The library contains no AAC code; AAC runs on OS codecs or installed libraries.
- The MP3, FLAC and Vorbis decoders are compiled in.
- Attribution: [NOTICE](../NOTICE).
