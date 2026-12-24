# Pictures

## picture

API: [picture](https://pkg.go.dev/github.com/crychic-dev/mediacodec/picture), [image/heif](https://pkg.go.dev/github.com/crychic-dev/mediacodec/image/heif), [image/avif](https://pkg.go.dev/github.com/crychic-dev/mediacodec/image/avif).

Decoding returns the first frame upright, in sRGB, as an `*image.RGBA` with premultiplied alpha, plus the backend that served. Encoding writes JPEG or PNG.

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

## image/avif, image/heif

Importing either package registers it with `image.Decode`:

```go
import _ "github.com/crychic-dev/mediacodec/image/heif"

img, format, err := image.Decode(f) // format "heic"
```

| | HEIC (`image/heif`) | AVIF (`image/avif`) |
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
