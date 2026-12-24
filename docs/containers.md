# Containers and pipelines

API: [pkg.go.dev](https://pkg.go.dev/github.com/crychic-dev/mediacodec/mediaformat).

Packages under `mediaformat/` are pure Go with no dependency outside the standard library. They hand out `mediaformat.Packet`, which is `mediacodec.Packet`, so a demuxed track feeds a decoder as is.

## Packages

| Package | Reads | Writes |
| --- | --- | --- |
| `mp4` | MP4, M4A, MOV (progressive): H.264, HEVC, AV1 video; AAC, Opus audio; other tracks for passthrough | H.264, HEVC video; AAC, Opus audio; passthrough tracks; fMP4 segments |
| `webm` | WebM/Matroska: AV1, VP8, VP9, H.264, HEVC video; Opus audio | AV1 video, Opus audio |
| `ogg` | Ogg Opus, with seeking | Ogg Opus |
| `adts` | AAC in ADTS | AAC in ADTS |
| `ivf` | IVF frames | IVF frames |
| `annexb` | H.264/HEVC byte streams, split into access units | Length-prefixed ↔ Annex-B conversion |
| `aac`, `opus` | AudioSpecificConfig, ES_Descriptor, ADTS headers; OpusHead, packet durations | same |

Not covered: fragmented MP4 input, MPEG-TS, Vorbis, FLAC.

## MP4

- `VideoTrack.PacketSource()` returns Annex-B access units with parameter sets before keyframes, and seeks by sync samples.
- `Track.MediaTimeOffset` carries the edit list: sample PTS minus the offset is display time. Empty edits are applied, so all tracks of a file share one clock.
- `VideoTrack.Orientation()` returns rotation and mirror from the track matrix.
- Writing: parameter sets come from the packets and are stripped from samples (`avc1`, `hvc1`). The first video packet must be a keyframe with them.
- The muxer shifts DTS so DTS ≤ PTS and writes the delay into the edit list. Audio edit lists start at the encoder delay.
- `CreateAVFile` tracks can be written from different goroutines.
- `NewSegmenter` cuts CMAF/fMP4 segments for HLS, each starting at a keyframe. It needs PTS == DTS: encode without B-frames.

## WebM

- The demuxer indexes every frame on open, so files without Cues or with unknown sizes (MediaRecorder output, truncated files) open and seek.
- Opus audio packets are in 48 kHz samples. The first starts at minus the codec delay; seeking lands 80 ms early.
- The muxer writes Cues, starts a Cluster at each video keyframe and interleaves tracks within `InterleaveWindow` (1 s). The output must be seekable.

## Ogg

The reader takes the first logical stream, which must be Opus. Packet PTS is at 48 kHz, starting at `-PreSkip`. The last packet's short `Duration` trims the end.

## Limits

Files are untrusted input. Sizes are checked before allocation.

| Limit | Default |
| --- | --- |
| `mp4.MaxSamples` | 8,000,000 samples |
| `mp4.MaxTracks` | 64 |
| `mp4.MaxMovieHeaderSize` | 512 MiB |
| `mp4.MaxSegmentBytes` | 256 MiB held by the segmenter |
| `webm.MaxFrames` | 8,000,000 |
| `ogg.MaxHeaderSize`, `ogg.MaxPacketSize` | 16 MiB, 1 MiB |

## Pipelines

| Interface | Implemented by |
| --- | --- |
| `PacketReader`, `PacketSeeker` | `mp4.PacketSource`, `webm.PacketSource`, audio packet sources, `ogg.Reader` |
| `PacketWriter`, `PacketWriteCloser` | `mp4` and `webm` writers, `mp4.VideoFile`, `mp4.Segmenter`, `PacketWriterFunc` |
| `FrameReader` | `mediacodec.DecodeReader` |
| `FrameWriter` | `mediacodec.EncodeWriter` |

- A transcoder is `CopyFrames(ctx, NewEncodeWriter(enc, dst), NewDecodeReader(dec, src))`, then `Flush` on the writer.
- A filter (scaler, overlay) implements `FrameReader` or `FrameWriter` around another.
- Open the decoder with `WithTimeScale(src.TimeScale())` so frames keep the source clock. Call `DecodeReader.Reset` after a seek.
