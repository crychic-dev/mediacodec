# Testing

Tests compare against ffmpeg and ffprobe and skip when those, the hardware or a backend are missing. Run from the module root.

| Command | Covers | Needs |
| --- | --- | --- |
| `CGO_ENABLED=0 go test ./...` | Everything the machine has | ffmpeg, ffprobe |
| `go vet -asmdecl=false ./...` | vet ([why](build.md#vet)) | |
| `MEDIACODEC_BACKENDS=vaapi go test -count=1 .` | One video backend; any name from [selection](selection.md#environment-variables) | |
| `MEDIACODEC_AUDIO_BACKENDS=gopus go test ./audio` | One audio backend | |
| `./scripts/vaapi_fake_driver_test.sh` | VA-API against a fake VA driver that checks every submitted buffer; VP8, VP9 and AV1 submissions match ffmpeg's byte for byte | docker or podman; `--nix` for nix on Linux |
| `./scripts/browser_test.sh [args]` | WebCodecs in a headless browser; default: `video`, `audio`, `internal/testkit/containertest` | Chrome, Chromium or Edge (`MEDIACODEC_BROWSER` for another), ffmpeg |
| `./scripts/browser_test.sh ./picture` | `picture` in the browser | same |
| `./scripts/glycin_test.sh` | `picture` with glycin from nixpkgs | nix, ffmpeg |
| `./scripts/crossbuild.sh` | `CGO_ENABLED=0` builds of every target | |
| `./scripts/mobilebuild.sh` | cgo builds for iOS and Android, Android type-check | Xcode; `ANDROID_NDK_HOME` |
| `./scripts/gen-dav1d.sh -check GOASM` | Generated dav1d matches the pinned sources ([maintenance](maintenance.md)) | goasm checkout, `LLVM_BIN` |

## Conformance

- Decoders: ffmpeg-generated streams, frame checksums against ffmpeg's NV12 output, display order, size changes, flush and resume.
- Encoders: round trips decoded by ffmpeg, checked by PSNR, keyframe placement, rate control.
- Containers: ffprobe packet comparisons, remux and decode checks.

## Browser variables

| Variable | Effect |
| --- | --- |
| `MEDIACODEC_BROWSER` | Browser binary |
| `MEDIACODEC_BROWSER_ARGS` | Extra browser arguments |
| `MEDIACODEC_BROWSER_HEADED` | Show the window |
| `MEDIACODEC_BROWSER_LOG` | Print the browser log |

## Fuzzing

| Target | Package |
| --- | --- |
| `FuzzGoH26x` | root (openh264, libde265) |
| `FuzzDecode` | `video/internal/soft/dav1d`, `picture` |
| `FuzzAnimation` | `picture` |
| `FuzzParseSequenceAndFrame` | `internal/parse/av1` |
| `FuzzDemuxer` | `container/webm` |
| `FuzzJPEGOrientation` | `picture/internal/core` |

Example: `go test -fuzz FuzzGoH26x -run '^$' .`

## Hardware reports

See [CONTRIBUTING](../CONTRIBUTING.md).
