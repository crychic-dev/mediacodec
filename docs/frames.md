# Video frames

`videoframe.ExtractFrame` decodes one still frame of a video file, the picture a chat client shows before playback. API: [pkg.go.dev](https://pkg.go.dev/github.com/crychic-dev/mediacodec/videoframe).

```go
f, b, err := videoframe.ExtractFrame(ctx, "clip.mov", videoframe.Options{MaxEdge: 640})
// f.Image: *image.RGBA, upright; f.Width, f.Height: display size; f.Duration (0 when unknown)
// b.Name: the backend that decoded it
```

The frame is the keyframe at or before a tenth of the length, or the first keyframe when the length is unknown.

| Backend | Platform | Reads |
| --- | --- | --- |
| `avfoundation` | macOS, iOS | What AVFoundation plays |
| `mediaextractor` | Android | What `AMediaExtractor` demuxes (H.264, HEVC, AV1, VP8, VP9), decoded by the codec chain |
| `mediafoundation` | Windows | What the source reader opens |
| `gstreamer` | Linux | What the installed GStreamer plugins read |
| `mediacodec` | All | MP4/MOV with H.264, HEVC, AV1; WebM/Matroska with VP8, VP9, AV1, H.264, HEVC; decoded by the codec chain |

- Platform stacks go first, `mediacodec` last. A failure moves on unless `ctx` is done.
- Errors match `ErrNoVideo` or `ErrTooLarge` when a backend failed for that reason.
- `BackendInfo.Hardware` and `Device`: for `mediacodec`, the decoder that took the keyframe; GStreamer reports its decoder; other stacks report `Hardware: false`.
- `mediacodec` applies the MP4 track orientation. `MaxEdge` scales by area averaging after the turn.
- `MaxPixels` (8192 x 8192) bounds the size the container and the bitstream declare, checked before allocation.
- In the browser only `mediacodec` exists, and it needs a file system the program can open.
