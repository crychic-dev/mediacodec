# Video

Package `mediacodec`. API: [pkg.go.dev](https://pkg.go.dev/github.com/crychic-dev/mediacodec). Selection and errors: [selection](selection.md).

## Model

- `Decoder` and `Encoder` share one loop: `Send`, then `Receive` until `ErrAgain`; at the end `Flush` and `Receive` until `io.EOF`.
- Decoded frames must be released. Frames given to an encoder are copied by `Send`.
- After `Flush` a decoder restarts at a keyframe and an encoder codes its next frame as one.
- `DecodeReader` and `EncodeWriter` run the loop for you ([containers](containers.md#pipelines)).
- Encoder example: `ExampleNewEncoder` in [example_test.go](../example_test.go).

## Packets

| Codec | One packet holds | Decoding starts at |
| --- | --- | --- |
| H.264, HEVC | One Annex-B access unit. Encoders put parameter sets before every keyframe | A keyframe |
| AV1 | One temporal unit; temporal delimiters optional. Encoders put the sequence header before each keyframe | A shown key frame |
| VP8 | One frame | A key frame |
| VP9 | One frame or superframe | A key frame |

AV1, VP8 and VP9 yield at most one frame per packet, with that packet's PTS.

## Display order

Frames come out in display order. For H.264 and HEVC the library derives picture order counts from slice headers and holds frames up to the stream's reorder bound. Streams without VUI reorder information are held for the level's DPB size; use `WithDecodeOrder` when latency matters.

`WithDecodeOrder` affects only H.264 and HEVC on VideoToolbox, VA-API, NVDEC, MediaCodec and WebCodecs. The other backends always return display order, and so does NVDEC with [native frames](#native-frames).

## Pixel formats

| Format | Layout | Conversion |
| --- | --- | --- |
| `NV12` | Y plane + interleaved CbCr | Native everywhere |
| `RGBA`, `BGRA` | One plane, rows of exactly `4*Width` bytes | VideoToolbox, browser `copyTo` and NVENC input convert natively; otherwise Go |
| `Native` | GPU memory that `Frame.Native` describes, no planes ([native frames](#native-frames)) | Decoders only |

- Go conversion of encoder input uses BT.709 video range and tags the stream; VP8 uses BT.601.
- Decoder output follows the stream's colour description. Untagged: BT.709 above 704x576, BT.601 otherwise.

## Native frames

`WithNativeOutput(kinds...)` keeps decoded pictures in the GPU memory the decoder put them in. A frame then has `Format == Native`, no `Planes`, and `Frame.Native()` returns a description that maps onto one texture import per plane: luma as `R8`, chroma as `RG8` at half size (`R16` and `RG16` for P010).

| Backend | Kind | `Frame.Native()` | Per plane | Status |
| --- | --- | --- | --- | :-: |
| VA-API | `NativeDMABuf` | `*DMABufFrame` | FD, offset, pitch, DRM FourCC (`R8`, `GR88`), modifier | ✅ AMD [1], 🧪 |
| VideoToolbox | `NativeIOSurface` | `*IOSurfaceFrame`: retained IOSurface-backed `CVPixelBufferRef`, NV12 | plane index 0, 1 | ⚠️ |
| Media Foundation | `NativeD3D11` | `*D3D11Frame`: NT handle, keyed-mutex keys, NV12 or P010 | plane index 0, 1 | ⚠️ |
| MediaCodec | `NativeHardwareBuffer` | `*HardwareBufferFrame`: `AHardwareBuffer` in `AIMAGE_FORMAT_PRIVATE` | one buffer, sampled through an external or Y'CbCr sampler | ⚠️ |
| NVDEC | `NativeCUDA` | `*CUDAFrame`: mapped device pointers, pitch, `CUcontext` | device pointer, pitch | ⚠️ |
| WebCodecs | `NativeVideoFrame` | the `VideoFrame` (`js.Value`) | WebGL, WebGPU and canvas take it whole | 🧪 |

1. H.264, HEVC and VP9 on Renoir, which exports tiled DMA-BUFs; the test reads them back by importing the planes as described into a new VA surface.

- A backend that cannot keep a frame on the GPU, or not as one of `kinds`, returns CPU frames in the `WithOutputFormat` format; the selection does not skip it. `Backend().Native` reports the kind, 0 for CPU frames. Intel VPL and the Go codecs always return CPU frames.
- `WithOutputFormat(Native)` takes only decoders that keep their frames on the GPU; when none does, `NewDecoder` fails with `ErrUnsupported`.
- `Visible` is the displayed rectangle in luma texels. The surface is usually larger (the coded size).
- The picture is complete when `Receive` returns it: VA-API has run `vaSyncSurface`, Media Foundation has released the keyed mutex after its GPU copy, NVDEC has mapped it (work on the context's default stream sees it).

### Lifetime

- The frame owns what it describes: DMA-BUF FDs, the pixel buffer's retain, the NT handle and the pool texture, the `AImage`, the NVDEC mapping. `Release` closes or returns them.
- Release a frame only after the GPU has finished reading it: once the fence of the last submission that sampled or copied it has signalled. After `Release` the decoder writes new pictures into the same memory.
- A texture import that takes its own reference (as nsgo's `Device.ImportTexture` does once the first frame submitted after the import completes) still shows whatever the decoder writes later; keep the frame until the reads are done.
- Frames stay valid after `Close` and across size changes until their own `Release`; the decoder keeps what they need alive.
- The caller may hold four Native frames while decoding goes on. With more, VA-API, NVDEC and MediaCodec report `ErrAgain` from `Send` until one is released; Media Foundation allocates more textures, and VideoToolbox's own buffer pool sets the limit.
- Media Foundation frames carry equal acquire and release keys: acquire the keyed mutex with `AcquireKey` for each read.

### Backend notes

- **VA-API**: needs `vaExportSurfaceHandle` (libva 2.1) and a driver that exports NV12 as two single-plane layers; `NewDecoder` checks once with a small surface. Exported surfaces stay out of the decode pool until released.
- **VideoToolbox**: the session is asked for IOSurface-backed, Metal-compatible NV12 pixel buffers.
- **Media Foundation**: the decoder's texture array slice is copied on the GPU into a pool of shareable textures (`D3D11_RESOURCE_MISC_SHARED_NTHANDLE | SHARED_KEYEDMUTEX`); every frame gets a new NT handle.
- **MediaCodec**: the codec renders into an `AImageReader` with GPU-sampled usage; the crop is the image's.
- **NVDEC**: frames come from the parser in display order and stay mapped until released; a decoder retired by a size change or `Close` lives on until its last frame goes.

## SetBitrate

`SetBitrate` retargets a running encoder from the next frame. Where the backend refuses, a new session on the same backend takes over at the next frame as a keyframe; the old session keeps encoding until then and stays if the new one fails to open.

| Backend | Native mechanism | Status |
| --- | --- | :-: |
| VA-API | Updated rate control; new sequence header when the level changes | ✅ |
| NVENC | `nvEncReconfigureEncoder` | ⚠️ |
| Intel VPL | `MFXVideoENCODE_Reset` | ⚠️ |
| Media Foundation | `ICodecAPI` mean bitrate | ⚠️ |
| VideoToolbox | Bitrate property; new session when opened without a bitrate | ⚠️ |
| MediaCodec | `video-bitrate` parameter | ⚠️ |
| WebCodecs | `configure` again | ⚠️ |
| govpx | Encoder retarget | ⚠️ |

Encoders opened with `WithQuality` always switch sessions.

## Backend limits

- **VideoToolbox**: rejects very small pictures (64x48). The encoder rounds odd sizes down. With B-frames DTS can exceed PTS; the MP4 muxer corrects it.
- **iOS**: CBR needs iOS 16, low-latency rate control iOS 14.5. After backgrounding, sessions reopen; decoders resume at the next keyframe and encoders force one.
- **VA-API**: 8-bit 4:2:0; H.264 progressive only. Encoding uses I and P frames and even sizes. Needs access to the render node, libva and the VA driver.
- **Intel VPL**: needs `libvpl.so.2` and a GPU runtime (`libmfx-gen.so.1.2` or `libmfxhw64.so.1`).
- **NVIDIA**: driver with NVENC API 11.1 or newer; 8-bit 4:2:0 progressive.
- **Media Foundation**: Windows 10+, 8-bit 4:2:0. Encoder controls depend on the vendor MFT; a rejected control fails with `ErrUnsupported`.
- **MediaCodec**: Android 9 (API 28).
- **WebCodecs**: needs a secure context. `Receive` never blocks, so a loop that only polls it starves the browser. Firefox returns RGB frames only (NV12 output fails). Safari's NV12 output is corrected to within one step of ffmpeg. 10-bit streams decode to RGBA or BGRA only.
