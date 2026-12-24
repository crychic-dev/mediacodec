# Player

Package `player` plays a media file for a UI that brings its own audio output and display. It imports no UI toolkit. API: [pkg.go.dev](https://pkg.go.dev/github.com/crychic-dev/mediacodec/player).

```go
p, err := player.Open(ctx, r, size, player.WithMIME(mimeType),
	player.WithAudioOutput(48000, 2), player.WithNativeOutput(mediacodec.NativeDMABuf))
// audio thread: Render(buf) returns p.ReadAudio(buf)
p.SetAudioDevice(output) // Position() and Latency(), as nsgo's audio.Output has
p.Play()
// display frame shown at time at:
if f := p.VideoFrame(at); f != nil {
	// f.Native (GPU) or f.Image (*image.RGBA); f.Version grows per picture
	prev.Release() // once the GPU has finished reading it
	prev = f
}
st := p.State() // Position, Duration, Playing, Buffering, Ended, Err
```

## Input

- `Open(ctx, io.ReaderAt, size, ...)`: a local file or HTTP range reads. The reader is used from the player's goroutines; `Close` waits for reads in flight.
- The container is picked by the file's first bytes, then by `WithMIME`.
- The first video track and the first audio track play. A track without a decoder is left out and `Info.VideoErr` or `Info.AudioErr` says why; `Open` fails with `ErrNoStream` when nothing is left.

| Container | Name | Audio-only examples |
| --- | --- | --- |
| MP4, M4A, MOV | `mp4` | M4A AAC |
| WebM, Matroska | `webm` | |
| Ogg (Opus, Vorbis, FLAC) | `ogg` | voice messages |
| FLAC, WAV, MP3, ADTS | `flac`, `wav`, `mp3`, `adts` | |

Codecs are whatever `mediacodec` and `audiocodec` decode on the platform. ADTS has no index: its duration is 0 and a seek reads the stream again from the start.

## Audio

- Decoded to interleaved float32 at the rate and channel count of `WithAudioOutput` (default 48000 Hz stereo, 1 or 2 channels). Channels are mixed down in WAV order (centre and surrounds at -3 dB, LFE left out), then resampled with cubic interpolation.
- `ReadAudio` reads a lock-free ring (`WithAudioBuffer`, default 500 ms). It never blocks or allocates and always fills the whole buffer, with silence while paused, buffering or after the end.
- After `Open`, a seek or running dry, output starts once 200 ms are decoded.
- `SetVolume` and `SetMuted` apply in `ReadAudio`.
- `WithAudioOutput(0, 0)` leaves the audio track out.

## Clock

- With sound the clock is what the device plays: the presentation time of the frames `ReadAudio` returned, at the device's `Position` (frames reached, host time), extrapolated to the asked time. Before the device reports a time, `Latency` is subtracted. The device's frame count must count every frame `ReadAudio` returned to it; frames it discards (`Flush`) shift the clock.
- When the sound ends before the pictures, silence carries the clock on.
- Without sound the clock is the wall clock (`WithClock` replaces it in tests). It stops while a due picture has not been decoded.
- After a seek the position is the target until the device plays sound from it.

## Video

- `VideoFrame(at)` returns the last picture due at `at`, or nil when the one shown stays. Pictures that are already late are released unseen. Before the first picture of an open or a seek it returns the first one at once, so a paused player shows a picture.
- `WithNativeOutput` asks for GPU frames; a decoder that cannot do that returns CPU frames, handed out as `*image.RGBA` from a pool. `WithVideoQueue` (default 4) bounds decoded pictures.
- Each returned `Frame` belongs to the caller until `Release`. Native frames follow the [native frame lifetime](video.md#lifetime): release after the GPU fence of the last read. The player keeps at most four native frames out, queued plus held; holding all four stops decoding (no error, `Buffering` without sound) until one is released.
- Frames stay valid after `Close` until their `Release`.
- `Info.Video.Rotation` and `Mirror` come from the MP4 track matrix.
- `WithVideoSink(sink)` passes an external compressed video sink (for example, a platform surface decoder that decodes directly into a texture without pixel readback). `Open` calls `sink.Configure` before opening a local decoder and falls back to the local decoder if `Configure` returns an error. When active, `Info.Video.ExternalSink` is true, `VideoFrame(at)` drives `sink.Present(mediaTime)` and returns nil, `Seek` cancels in-flight `SubmitPacket` calls and flushes the sink, and `Close` waits for the video goroutine and calls `sink.Close`.
- Packet framing for `VideoSink`:
  - H.264 and HEVC: Annex-B byte streams with 4-byte start codes (`00 00 00 01`) and parameter sets prepended to keyframes. `VideoSinkConfig.CSD` carries Annex-B SPS in `CSD[0]` and PPS in `CSD[1]` for H.264, and Annex-B VPS+SPS+PPS in `CSD[0]` for HEVC.
  - VP8, VP9, and AV1: raw compressed frames (or temporal units for AV1), with `CSD` nil.

## Controls and state

| Call | Effect |
| --- | --- |
| `Play` | Starts or resumes; after the end, starts from 0 |
| `Pause` | Stops; sound already rendered still plays out |
| `Seek(t)` | Keyframe before `t`, then decodes and drops up to `t`: the first picture is the one shown at `t`, the sound starts with the sample at `t`. Works before `Play`, paused and playing |
| `Close` | Stops the goroutines and closes the decoders |

`State` is cheap enough to poll every frame. `Buffering` is true after an open or a seek until data is decoded, and while playing when the decoded data ran out (slow reader). `Ended` is true once every track reached its end and the clock passed it. `Err` is the first error that stopped a track.

## Tests

`CGO_ENABLED=0 go test ./player` needs ffmpeg for the fixtures. They run on a fake clock and a fake audio device with 30 ms latency: A/V sync within a frame, tone onsets against the clock (5 ms), seek accuracy, pause and resume, end, buffering behind a stalled reader, audio-only (Ogg Opus, M4A AAC, MP3, FLAC, Ogg Vorbis, WAV) and video-only files, codec coverage, goroutines after `Close`, and VA-API DMA-BUF frames with their release (Linux, skipped without VA-API).
