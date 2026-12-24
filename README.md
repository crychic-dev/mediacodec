# mediacodec

Go video, audio and container library for Crychic. Every request tries
platform hardware, then platform software, then pure Go; `Backend()` on a
decoder or encoder names the backend that took it. The platform rows below
describe upstream support at the fork point.

## Packages

All packages share the module github.com/crychic-dev/mediacodec.

- mediacodec: video encoding, decoding and packet pipelines.
- [audiocodec](audiocodec): AAC and Opus codecs.
- [mediaformat/...](mediaformat): packets, containers and elementary streams.
- [image/avif](image/avif) and [image/heif](image/heif): AVIF and HEIC files.
- [picture](picture): still pictures with the platform's image codecs, then Go's.
- [videoframe](videoframe): a still frame of a video file, with the
  platform's media stack or the Go demuxers and the codec chain.

[API guide](GUIDE.md) · [Contributing](CONTRIBUTING.md) · [Fork history](FORK.md) · [Apache-2.0](LICENSE)

## Status

✅ verified on real hardware · ⚠️ implemented, not verified yet · (blank) not available

**Video**

| Platform | Backend | Verified on | H.264 dec | H.264 enc | HEVC dec | HEVC enc | AV1 dec | AV1 enc |
| --- | --- | --- | :-: | :-: | :-: | :-: | :-: | :-: |
| [macOS](REPORT_MACOS.md) (Apple Silicon) | VideoToolbox | M3 | ✅ | ✅ | ✅ | ✅ | ✅ | |
| [iOS](REPORT_IOS.md) 15+ | VideoToolbox | iPhone SE 3 | ✅ | ✅ | ✅ | ✅ | ⚠️ | |
| [Android](REPORT_ANDROID.md) 9+ | MediaCodec | Redmi Pad SE | ✅ | ✅ | ✅ | ✅ | ⚠️ | |
| [Linux](REPORT_LINUX.md), AMD | VA-API | Radeon 890M | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ |
| [Linux](REPORT_LINUX.md), Intel | Intel VPL / VA-API | | ⚠️ | ⚠️ | ⚠️ | ⚠️ | ⚠️ | ⚠️ |
| [Linux](REPORT_LINUX.md), NVIDIA | NVDEC / NVENC | | ⚠️ | ⚠️ | ⚠️ | ⚠️ | ⚠️ | |
| [Windows](REPORT_WINDOWS.md), NVIDIA | NVDEC / NVENC | RTX 2060 Max-Q | ✅ | ✅ | ✅ | ✅ | ⚠️ | |
| [Windows](REPORT_WINDOWS.md), Intel | Media Foundation | Intel iGPU | ✅ | ✅ | ✅ | ⚠️ | ✅ | |
| [Windows](REPORT_WINDOWS.md), AMD | Media Foundation | Ryzen 4000 iGPU | ✅ | ✅ | ✅ | ✅ | ⚠️ | |
| [Windows](REPORT_WINDOWS.md), ARM64 | Media Foundation | | ⚠️ | ⚠️ | ⚠️ | ⚠️ | ⚠️ | |
| [Browser](REPORT_BROWSER.md): Chrome, Safari | WebCodecs | macOS (M3) | ✅ | ✅ | ✅ | ✅ | ✅ | |
| [Browser](REPORT_BROWSER.md): Firefox | WebCodecs | macOS (M3) | ✅ | ✅ | | | ⚠️ | |
| [Browser](REPORT_BROWSER.md): other OSes | WebCodecs | | ⚠️ | ⚠️ | ⚠️ | ⚠️ | ⚠️ | |

VP8 and VP9 decode and encode on every target through the pure-Go
`govpx` backend (github.com/thesyncim/govpx), verified on Linux amd64
against ffmpeg's libvpx. The platform backends that take whole frames
come first: MediaCodec and WebCodecs decode and encode both, Media
Foundation decodes both with the VP9 Video Extensions and encodes where an
encoder MFT is registered, and VideoToolbox decodes VP9 (macOS 11, iOS
26.2 and later). Of these only WebCodecs has run, in headless Chromium 159
on Linux with its software codecs, bit-exact against ffmpeg. VA-API, NVDEC
and Intel VPL do not handle VP8 and VP9 yet.

AV1 decodes in hardware on a GPU with an AV1 decoder (Apple M3, Radeon RX
6000, Intel Tiger Lake, GeForce RTX 30 and newer). Elsewhere on Linux,
macOS, Windows, Android and iOS for amd64 and arm64, the `dav1d` backend
decodes 8-bit 4:2:0 AV1 in software: dav1d 1.5.5 compiled to Go assembly
with [goasm](https://github.com/crychic-dev/goasm), no cgo and no library
needed. It is bit-exact with ffmpeg's libdav1d on Linux amd64 and on arm64
under qemu. AV1 encoding is wired up on VA-API only; Apple Silicon has no
AV1 encoder.

On the same targets, two more Go assembly backends decode 8-bit 4:2:0:

- `openh264` (OpenH264 2.7.0, BSD-2-Clause) decodes progressive H.264
  Baseline, Main and High, including Constrained Baseline and B slices.
  Patches fix B slices: three fixes from the open
  [openh264#4045](https://github.com/cisco/openh264/pull/4045), and one that
  keeps a B_8x8 macroblock's list flags after a spatial direct sub-macroblock.
  Build with `-tags mediacodec_noopenh264` to omit it.
- `libde265` (1.1.3, LGPL-3.0-or-later) decodes HEVC Main, including
  B pictures, multi-slice pictures and HEIC items. A patch fixes SAO on
  chroma after the first slice
  ([libde265#547](https://github.com/strukturag/libde265/issues/547)). Build with
  `-tags mediacodec_nolibde265` to omit this backend and its LGPL code.

The library builds both software decoders from source. They carry no
patent licence. See [NOTICE](NOTICE) and the generation scripts
[scripts/gen-openh264.sh](scripts/gen-openh264.sh) and
[scripts/gen-libde265.sh](scripts/gen-libde265.sh).

**Audio** (package [`audiocodec`](audiocodec))

| Platform | Backend | AAC dec | AAC enc | Opus dec | Opus enc |
| --- | --- | :-: | :-: | :-: | :-: |
| [macOS](REPORT_MACOS.md), [iOS](REPORT_IOS.md) | AudioToolbox | ✅ | ✅ | ✅ | ✅ |
| [Android](REPORT_ANDROID.md) | MediaCodec | ✅ | ✅ | ✅ | ✅ |
| [Linux](REPORT_LINUX.md) | libavcodec, libfdk-aac, libopus (when installed) | ✅ | ✅ | ✅ | ✅ |
| [Windows](REPORT_WINDOWS.md) | Media Foundation | ✅ | ✅ | ⚠️ | |
| [Browser](REPORT_BROWSER.md) (macOS) | WebCodecs | ✅ | ✅ (not Firefox) | ✅ | ✅ |
| Every target | gopus (pure Go) | | | ✅ | ✅ |

The Opus encoder controls (application, signal, in-band FEC, DTX, packet
loss, complexity) and decoder loss recovery work on libopus and gopus.
WebCodecs takes the controls other than DTX that the browser knows
(Chrome all five, Firefox complexity, packet loss and FEC, Safari none),
MediaCodec complexity 1 to 10. A backend declines the rest and the
selection moves on.

**Pictures** (package [`picture`](picture); decode, and JPEG and PNG encode)

| Platform | Backend | Verified on | Decode | Encode |
| --- | --- | --- | :-: | :-: |
| macOS, iOS | ImageIO | | ⚠️ | ⚠️ |
| Android 11+ | AImageDecoder, AndroidBitmap_compress | | ⚠️ | ⚠️ |
| Linux | glycin (when installed) | NixOS, glycin 2.2.3 | ✅ | ✅ |
| Windows | WIC | | ⚠️ | ⚠️ |
| Browser: Chrome | WebCodecs | Chromium 159, Linux, headless | ✅ | ✅ |
| Every platform | Go (AVIF and HEIC through the video decoders) | Linux | ✅ | ✅ |

On Linux, AAC needs libavcodec or libfdk-aac; on Ubuntu,
`sudo apt install ubuntu-restricted-extras` installs both. The build tag
`mediacodec_nolibav` leaves the libavcodec backend out of the binary, so
it never loads FFmpeg; AAC then needs libfdk-aac. The details
(devices, drivers, measurements, known quirks of each backend) are in the
per-platform reports linked above.
