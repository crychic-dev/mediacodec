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

`WithDecodeOrder` affects only H.264 and HEVC on VideoToolbox, VA-API, NVDEC, MediaCodec and WebCodecs. The other backends always return display order.

## Pixel formats

| Format | Layout | Conversion |
| --- | --- | --- |
| `NV12` | Y plane + interleaved CbCr | Native everywhere |
| `RGBA`, `BGRA` | One plane, rows of exactly `4*Width` bytes | VideoToolbox, browser `copyTo` and NVENC input convert natively; otherwise Go |
| `Native` | The browser's `VideoFrame`, no planes | WebCodecs decoders only |

- Go conversion of encoder input uses BT.709 video range and tags the stream; VP8 uses BT.601.
- Decoder output follows the stream's colour description. Untagged: BT.709 above 704x576, BT.601 otherwise.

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
