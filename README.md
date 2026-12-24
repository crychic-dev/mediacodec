# mediacodec

Video, audio, picture and container codecs for Go, built for Crychic.
Each request tries the platform's hardware codec, then its software codec, then a codec compiled into the binary.
Desktop builds need no cgo.

[API reference](https://pkg.go.dev/github.com/crychic-dev/mediacodec) · [Apache-2.0](LICENSE) · [NOTICE](NOTICE)

## Packages

| Package | Job | Docs |
| --- | --- | --- |
| `mediacodec` | H.264, HEVC, AV1, VP8, VP9 decode and encode | [video](docs/video.md), [selection](docs/selection.md) |
| `audiocodec` | AAC and Opus decode and encode; MP3, FLAC, Vorbis, PCM decode | [audio](docs/audio.md) |
| `mediaformat/...` | MP4, WebM/Matroska, Ogg, MP3, FLAC, WAV, ADTS, IVF, Annex-B | [containers](docs/containers.md) |
| `picture`, `image/avif`, `image/heif` | Still pictures, AVIF, HEIC | [pictures](docs/pictures.md) |
| `videoframe` | One still frame of a video file | [frames](docs/frames.md) |
| `player` | Plays a file for a UI's own audio output and display | [player](docs/player.md) |

## Capability matrix

✅ verified on real hardware · 🧪 tested only through simulation (fake VA driver, qemu, headless browser) · ⚠️ compiled and unit-tested only · — not available

### Video decode

| Backend | Platform | H.264 | HEVC | AV1 | VP8 | VP9 |
| --- | --- | :-: | :-: | :-: | :-: | :-: |
| VideoToolbox | macOS | ✅ | ✅ | ✅ [1] | — | ⚠️ [2] |
| VideoToolbox | iOS 15+ | ✅ | ✅ | ⚠️ [1] | — | ⚠️ [2] |
| MediaCodec | Android 9+ | ✅ | ✅ | ⚠️ | ⚠️ | ⚠️ |
| VA-API | Linux, AMD | ✅ | ✅ | ✅ [1] | 🧪 | ✅ |
| VA-API | Linux, Intel | 🧪 | 🧪 | 🧪 | 🧪 | 🧪 |
| Intel VPL | Linux | ⚠️ | ⚠️ | ⚠️ | ⚠️ | ⚠️ |
| NVDEC | Linux | ⚠️ | ⚠️ | ⚠️ | ⚠️ | ⚠️ |
| NVDEC | Windows amd64 | ✅ | ✅ | ⚠️ | ⚠️ | ⚠️ |
| Media Foundation | Windows amd64 | ✅ | ✅ [4] | ✅ [4] | ⚠️ [4] | ⚠️ [4] |
| Media Foundation | Windows arm64 | ⚠️ | ⚠️ | ⚠️ | ⚠️ | ⚠️ |
| WebCodecs | Chrome | ✅ | ✅ | ✅ | 🧪 | 🧪 |
| WebCodecs | Safari | ✅ | ✅ | ✅ [5] | ⚠️ | ⚠️ |
| WebCodecs | Firefox | ✅ | ⚠️ [6] | ⚠️ | 🧪 | 🧪 |
| openh264, libde265, dav1d | amd64, arm64 [7] | ✅ | ✅ | ✅ | — | — |
| govpx | every target | — | — | — | ✅ | ✅ |

### Video encode

| Backend | Platform | H.264 | HEVC | AV1 | VP8 | VP9 |
| --- | --- | :-: | :-: | :-: | :-: | :-: |
| VideoToolbox | macOS, iOS 15+ | ✅ | ✅ | — | — | — |
| MediaCodec | Android 9+ | ✅ | ✅ | — | ⚠️ | ⚠️ |
| VA-API | Linux, AMD | ✅ | ✅ | ✅ [3] | — | 🧪 |
| VA-API | Linux, Intel | 🧪 | 🧪 | ⚠️ | — | 🧪 |
| Intel VPL | Linux | ⚠️ | ⚠️ | — | — | ⚠️ |
| NVENC | Linux | ⚠️ | ⚠️ | — | — | — |
| NVENC | Windows amd64 | ✅ | ✅ | — | — | — |
| Media Foundation | Windows amd64 | ✅ | ✅ | — | ⚠️ | ⚠️ |
| Media Foundation | Windows arm64 | ⚠️ | ⚠️ | — | ⚠️ | ⚠️ |
| WebCodecs | Chrome | ✅ | ✅ | — | 🧪 | 🧪 |
| WebCodecs | Safari | ✅ | ✅ | — | ⚠️ | ⚠️ |
| WebCodecs | Firefox | ✅ | — | — | 🧪 | 🧪 |
| govpx | every target | — | — | — | ✅ | ✅ |

### Native decoder output

Frames that stay in GPU memory, with `WithNativeOutput` ([video](docs/video.md#native-frames)).

| Backend | Platform | Kind | Status |
| --- | --- | --- | :-: |
| VA-API | Linux | DMA-BUF | ✅ AMD, 🧪 |
| VideoToolbox | macOS, iOS | IOSurface | ⚠️ |
| Media Foundation | Windows | shared D3D11 texture | ⚠️ |
| MediaCodec | Android | AHardwareBuffer | ⚠️ |
| NVDEC | Linux, Windows amd64 | CUDA device memory | ⚠️ |
| WebCodecs | browsers | VideoFrame | 🧪 |

### Audio

| Backend | Platform | AAC dec | AAC enc | Opus dec | Opus enc | MP3 dec | FLAC dec | Vorbis dec |
| --- | --- | :-: | :-: | :-: | :-: | :-: | :-: | :-: |
| AudioToolbox | macOS, iOS | ✅ | ✅ | ✅ | ✅ | ⚠️ | ⚠️ | — |
| MediaCodec | Android 9+ | ✅ | ✅ | ✅ | ✅ | ⚠️ | ⚠️ | ⚠️ |
| libavcodec, fdk-aac, libopus | Linux [8] | ✅ | ✅ | ✅ | ✅ | — | — | — |
| Media Foundation | Windows | ✅ | ✅ | ⚠️ [9] | — | ⚠️ | ⚠️ | — |
| WebCodecs | Chrome | ✅ | ✅ | ✅ | ✅ | 🧪 | 🧪 | — [10] |
| WebCodecs | Safari | ✅ | ✅ | ✅ | ✅ | ⚠️ | ⚠️ | — [10] |
| WebCodecs | Firefox | ✅ | — | ✅ | ✅ | ⚠️ | ⚠️ | — [10] |
| gopus | every target | — | — | ✅ | ✅ | — | — | — |
| gomp3, goflac, govorbis | every target | — | — | — | — | ✅ | ✅ | ✅ |

WAV samples (8 to 32-bit integer, 32-bit float) decode on every target through the `pcm` backend.

### Pictures and frames

| Package | Backend | Platform | Status |
| --- | --- | --- | :-: |
| `picture` | imageio, wic, aimagedecoder | macOS/iOS, Windows, Android 11+ | ⚠️ |
| `picture` | glycin | Linux [8] | ✅ |
| `picture` | webcodecs | Chrome | 🧪 |
| `picture` | go | every target | ✅ |
| `videoframe` | avfoundation, mediaextractor, mediafoundation | macOS/iOS, Android, Windows | ⚠️ |
| `videoframe` | gstreamer | Linux [8] | ✅ |
| `videoframe` | mediacodec (Go demuxers) | every target | ✅ |

`picture` animation playback has the same status per backend; WIC plays GIF only and AImageDecoder needs Android 12 ([pictures](docs/pictures.md#animations)).

1. Hardware AV1 decode needs an AV1 engine (Apple M3, A17 Pro, AMD RX 6000, Intel Tiger Lake, NVIDIA RTX 30 or newer); elsewhere dav1d decodes.
2. Profile 0 on macOS 11+ and iOS 26.2+.
3. AMD VCN 4 encodes only sizes aligned to 64x16 and at least 128x128.
4. Needs the HEVC, AV1 or VP9 Video Extensions package from the Microsoft Store.
5. Safari offers AV1 to some page loads only; `Probe` reports what the page got.
6. Only with `dom.media.webcodecs.h265.enabled`.
7. Linux, macOS, Windows, Android, iOS; absent in the browser. See [go-fallbacks](docs/go-fallbacks.md).
8. Uses the libraries when installed.
9. Only where an Opus decoder is installed.
10. Declined: Chrome drops samples at the start of a Vorbis stream; `govorbis` decodes it.

Limits per backend: [video](docs/video.md#backend-limits), [audio](docs/audio.md#backend-limits).

## Quick start

```go
d, _ := mp4.Open("in.mp4")
src := d.Video().PacketSource()
dec, err := mediacodec.NewDecoder(ctx, src.Codec(), mediacodec.WithTimeScale(src.TimeScale()))
if err != nil {
	return err // matches mediacodec.ErrUnsupported
}
frames := mediacodec.NewDecodeReader(dec, src)
for f, err := frames.ReadFrame(ctx); err == nil; f, err = frames.ReadFrame(ctx) {
	f.Release() // f.Planes holds NV12; dec.Backend().Name names the backend
}
```

With error handling: `ExampleNewDecodeReader` in [example_test.go](example_test.go).

## Documentation

| Topic | Page |
| --- | --- |
| Backend selection, environment variables, errors | [selection](docs/selection.md) |
| Video, audio | [video](docs/video.md), [audio](docs/audio.md) |
| Containers and pipelines | [containers](docs/containers.md) |
| Pictures, frames | [pictures](docs/pictures.md), [frames](docs/frames.md) |
| Playback | [player](docs/player.md) |
| Codecs compiled into the binary | [go-fallbacks](docs/go-fallbacks.md) |
| Build tags, cgo, licences | [build](docs/build.md) |
| Tests, maintenance | [testing](docs/testing.md), [maintenance](docs/maintenance.md) |
