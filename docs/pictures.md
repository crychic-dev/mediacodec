# Pictures

## picture

API: [picture](https://pkg.go.dev/github.com/crychic-dev/mediacodec/picture), [picture/heif](https://pkg.go.dev/github.com/crychic-dev/mediacodec/picture/heif), [picture/avif](https://pkg.go.dev/github.com/crychic-dev/mediacodec/picture/avif).

Decoding returns the first frame upright, in sRGB, as an `*image.RGBA` with premultiplied alpha, plus the backend that served. Encoding writes JPEG or PNG. [Animations](#animations) play frame by frame.

| Backend | Platform | Decodes | Encodes |
| --- | --- | --- | --- |
| `imageio` | macOS, iOS | What ImageIO lists | JPEG, PNG |
| `wic` | Windows | Installed WIC codecs (HEIF, WebP, AVIF from Store extensions) | JPEG, PNG |
| `aimagedecoder` | Android 11+ | JPEG, PNG, GIF, WebP, BMP, HEIF, ICO, WBMP, DNG | JPEG, PNG |
| `glycin` | Linux, `libglycin-2` installed | What the loaders on `XDG_DATA_DIRS` list | Where a loader can |
| `webcodecs` | Browsers | What `ImageDecoder` accepts | JPEG, PNG |
| `go` | All | JPEG, PNG, GIF, WebP, BMP; AVIF and HEIC through the video decoders | JPEG, PNG |

- Order: platform backends that list the format, then `go`. Failures move on; `ErrTooLarge` and a cancelled context end the call.
- Orientation: EXIF for JPEG, `irot`/`imir` for HEIF.
- `MaxPixels` defaults to 12032 x 9024; larger pictures fail with `ErrTooLarge` before decoding.
- JPEG output drops alpha over black.
- On Android 9 and 10 the `go` backend serves.

## Animations

`OpenAnimation` and `OpenAnimationFile` play GIF, APNG and WebP pictures one frame at a time. A still picture of these formats plays as one frame.

```go
a, err := picture.OpenAnimation(ctx, data, picture.DecodeOptions{MaxEdge: 512})
defer a.Close()
buf := image.NewRGBA(image.Rect(0, 0, w, h)) // w, h := a.Size()
for {
	frame, delay, err := a.Next(ctx, buf) // io.EOF after the last frame; a.Rewind() to loop
}
```

| Backend | Platform | Animates | Composited by |
| --- | --- | --- | --- |
| `imageio` | macOS, iOS | GIF, APNG, WebP (macOS 11, iOS 14) | ImageIO |
| `wic` | Windows | GIF | Go, from WIC's frames and metadata |
| `aimagedecoder` | Android 12+ | GIF, WebP | AImageDecoder |
| `glycin` | Linux | What the loaders list for GIF, PNG, WebP | The loaders |
| `webcodecs` | Browsers | What `ImageDecoder` accepts | The browser |
| `go` | All | GIF, APNG, WebP | Go, over `image/gif`, `image/png`, `golang.org/x/image/webp` |

- Frames are the whole canvas with disposal and blending applied, upright, premultiplied sRGB, scaled to fit `MaxEdge`. `MaxPixels` bounds the canvas and each stored frame.
- `Next` writes into the buffer it is given when its bounds are `(0,0)` to `Size`, else it allocates one. Memory stays at a few canvases whatever the number of frames; the `go` backend also keeps the encoded file.
- Delays of 10 ms or less become 100 ms, as in browsers. Background disposal clears to transparent; the file's background colour is ignored.
- `LoopCount` is how many times the animation plays, 0 for forever. A GIF without a NETSCAPE2.0 extension plays once; one with a count of n plays n + 1 times.
- `FrameCount` is 0 when the backend cannot tell before playing: `glycin` and `aimagedecoder` count from the file's header when opened from a file.
- `Animators(mimeType)` lists the backends in the order they are tried. An open failure moves on; a failure during `Next` is returned.
- glycin 2.2.3's WebP loader clears the wrong area when an opaque lossy frame follows a frame disposed to the background ([image-rs/image-webp#178](https://github.com/image-rs/image-webp/pull/178), fixed upstream). The test skips that case for `glycin`.

## picture/avif, picture/heif

Importing either package registers it with `image.Decode`:

```go
import _ "github.com/crychic-dev/mediacodec/picture/heif"

img, format, err := image.Decode(f) // format "heic"
```

| | HEIC (`picture/heif`) | AVIF (`picture/avif`) |
| --- | --- | --- |
| Decode needs | An HEVC decoder (libde265 on amd64 and arm64) | An AV1 decoder (dav1d on amd64 and arm64) |
| Encode needs | A hardware HEVC encoder | A hardware AV1 encoder (VA-API only; none on Apple Silicon) |

- `DecodeConfig` and `DecodeInfo` read only the structure and work without a decoder.
- Pictures are 8-bit 4:2:0 and opaque. Alpha planes are neither read nor written.
- Files with brand `mif1` or `msf1` register as `"heif"` and decode when the right package is imported.
- Encoding can write grids and `irot` rotation. Odd sizes are padded and cropped with `clap`.

| Limit | Default |
| --- | --- |
| `MaxPixels` | 16384 x 16384 per item and grid canvas |
| `MaxTiles` | 4096 |
| `MaxInputBytes` | 256 MiB |

Larger files fail with `ErrTooLarge` before a decoder opens. `Limits` overrides them for one call.
