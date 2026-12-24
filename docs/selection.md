# Backend selection

## Chain

`NewDecoder` and `NewEncoder` return the first backend that opens:

| Pass | Tries | Skipped by |
| --- | --- | --- |
| 1 | Platform backends, hardware engines only | — |
| 2 | Platform backends with the OS software codecs allowed (Media Foundation software MFTs, VideoToolbox software, Android `c2.android.*`, browser software codecs) | `WithHardwareOnly()` |
| 3 | Codecs in the binary: govpx, dav1d, openh264, libde265 ([go-fallbacks](go-fallbacks.md)) | `WithHardwareOnly()` |

Platform backends in order:

| Platform | Backends |
| --- | --- |
| Linux | `nvidia`, `vpl`, `vaapi` |
| Windows amd64 | `nvidia`, `mediafoundation` |
| Windows arm64 | `mediafoundation` |
| macOS, iOS | `videotoolbox` |
| Android | `mediacodec` |
| Browser (`js/wasm`) | `webcodecs` |
| Other targets | none |

- Any open failure moves on to the next attempt. A cancelled context stops the chain.
- A backend that cannot honour a requested option (profile, rate control, Opus control) declines.
- `audiocodec`, `picture` and `videoframe` use the same rule: platform backends, then Go. They have no hardware-only pass.

## Environment variables

| Variable | Effect |
| --- | --- |
| `MEDIACODEC_BACKENDS` | Video backends to use, comma-separated, in order. The order applies within each pass. Unknown names are ignored. Names: `nvidia`, `vpl`, `vaapi`, `mediafoundation`, `videotoolbox`, `mediacodec`, `webcodecs`, `govpx`, `dav1d`, `openh264`, `libde265` |
| `MEDIACODEC_AUDIO_BACKENDS` | Same for `audiocodec`: `libopus`, `libavcodec`, `fdk-aac`, `audiotoolbox`, `mediafoundation`, `mediacodec`, `webcodecs`, `gopus`, `gomp3`, `goflac`, `govorbis`, `pcm` |
| `MEDIACODEC_IMAGE_BACKENDS` | Same for `picture`: `imageio`, `wic`, `aimagedecoder`, `glycin`, `webcodecs`, `go` |
| `MEDIACODEC_FRAME_BACKENDS` | Same for `videoframe`: `avfoundation`, `mediaextractor`, `mediafoundation`, `gstreamer`, `mediacodec` |
| `MEDIACODEC_VAAPI_DEVICE` | Render node for VA-API. Default: the first node libva initialises |
| `MEDIACODEC_VPL_DEVICE` | Render node for Intel VPL. Default: the first Intel node |
| `MEDIACODEC_NVIDIA_DEVICE` | CUDA device ordinal for NVDEC/NVENC. Default: 0 |

Examples: `MEDIACODEC_BACKENDS=vaapi` runs VA-API on an Intel GPU that VPL would take. `MEDIACODEC_BACKENDS=dav1d` forces the Go AV1 decoder.

## Which backend took it

| Call | Returns |
| --- | --- |
| `dec.Backend()`, `enc.Backend()` | `BackendInfo{Name, Hardware, Device, Native}`; `Native` is the kind of [native frames](video.md#native-frames) a decoder returns |
| `Probe(ctx)` | Every `Capability`: platform backends first, then Go codecs (`Hardware: false`) |
| `HasHardware(ctx, codec, dir)` | Whether `WithHardwareOnly` can succeed |

`Hardware` is false when a backend ran in pass 2 and cannot tell which codec the OS picked. `Device` names the GPU or transform, for example `AMD Radeon(TM) Graphics (AMDh264Encoder)`.

## Errors

| Error | Meaning |
| --- | --- |
| `ErrUnsupported` | No backend opened. The concrete type is `*UnsupportedError` |
| `ErrAgain` | `Receive` has nothing yet, or `Send` needs `Receive` first |
| `ErrInvalidData` | Input is not a usable bitstream or frame |
| `ErrClosed` | Call after `Close` |
| `*BackendError` | A native call failed; `Status` holds its code |

`UnsupportedError.Causes` lists each backend's failure in try order. `Unwrap` returns them, so `errors.As` reaches a cause:

```go
_, err := mediacodec.NewDecoder(ctx, mediacodec.HEVC)
var be *mediacodec.BackendError
if errors.As(err, &be) {
	log.Printf("%s %s: status %d", be.Backend, be.Op, be.Status)
}
```
