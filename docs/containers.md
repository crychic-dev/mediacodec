# Containers and pipelines

API: [pkg.go.dev](https://pkg.go.dev/github.com/crychic-dev/mediacodec/mediaformat).

Packages under `mediaformat/` are pure Go with no dependency outside the standard library. They hand out `mediaformat.Packet`, which is `mediacodec.Packet`, so a demuxed track feeds a decoder as is.

## Packages

| Package | Reads | Writes |
| --- | --- | --- |
| `mp4` | MP4, M4A, MOV (progressive): H.264, HEVC, AV1 video; AAC, Opus, MP3, FLAC audio; other tracks for passthrough | H.264, HEVC video; AAC, Opus audio; passthrough tracks; fMP4 segments |
| `webm` | WebM/Matroska: AV1, VP8, VP9, H.264, HEVC video; Opus, Vorbis, FLAC, MP3 audio | AV1 video, Opus audio |
| `ogg` | Ogg Opus, Vorbis, FLAC, with seeking | Ogg Opus |
| `mp3` | MP3 (MPEG-1/2/2.5 Layer III) after ID3v2 tags, with Xing/Info/VBRI length, LAME gapless trimming and seeking | — |
| `flac` | Native FLAC, with seeking | — |
| `wav` | WAV (RIFF WAVE, plain and extensible): 8, 16, 24, 32-bit integer and 32-bit float PCM, with seeking | — |
| `adts` | AAC in ADTS | AAC in ADTS |
| `ivf` | IVF frames | IVF frames |
| `annexb` | H.264/HEVC byte streams, split into access units | Length-prefixed ↔ Annex-B conversion |
| `aac`, `opus` | AudioSpecificConfig, ES_Descriptor, ADTS headers; OpusHead, packet durations | same |
| `vorbis`, `flac` | Vorbis headers, Xiph lacing, packet durations; STREAMINFO, frame headers | — |

Not covered: fragmented MP4 input, MPEG-TS, Vorbis in MP4.

## Audio seeking

`SeekKeyframe` lands where decoding has to start for the samples at the target to be right and returns that packet's time. Flush the decoder, decode from there and drop the samples before the target.

| Reader | Lands |
| --- | --- |
| `wav` | On the sample |
| `flac` | On the frame that holds the target, found by bisection on frame header sample numbers |
| `mp3` | Two frames and 511 bytes of bit reservoir before the frame that holds the target, from an index of every frame built on the first seek |
| `ogg` | At the page that starts 80 ms (Opus), one long block (Vorbis) or nothing (FLAC) before the target |
| `webm`, `mp4` audio | 80 ms (Opus), one long block (Vorbis), ten frames (MP3), one packet (AAC in MP4) or nothing (FLAC) before the target |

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
- Vorbis, FLAC and MP3 packets are in samples at the track's rate. Block times have millisecond precision, so the packet source starts a packet that follows within that precision where the one before ended.
- The muxer writes Cues, starts a Cluster at each video keyframe and interleaves tracks within `InterleaveWindow` (1 s). The output must be seekable.

## Ogg

The reader takes the first logical stream: Opus, Vorbis or FLAC. Packet PTS is in samples (48 kHz for Opus, starting at `-PreSkip`), placed from the granule positions. The last packet's short `Duration` trims the end. The first Vorbis packet decodes to no samples.

## MP3, FLAC, WAV

- `mp3`: one packet per frame. A LAME tag sets `Delay` (encoder delay plus 529) and the last packets' `Duration` (padding), as ffmpeg plays them. Without a Xing or VBRI header, `Length` scans the frames. Junk between frames is skipped.
- `flac`: one packet per frame, split where the CRC-16 checks and a valid frame header follows. PTS is the frame header's sample number. Without a sample count in STREAMINFO, `Length` reads the last frame header. A trailing ID3v1 tag is left out.
- `wav`: packets of 4096 samples in a PCM codec (`mediaformat.PCMS16LE` and the others) that `audiocodec` decodes by conversion. A data size of 0 or 0xFFFFFFFF reads to the end of the file.

## Limits

Files are untrusted input. Sizes are checked before allocation.

| Limit | Default |
| --- | --- |
| `mp4.MaxSamples` | 8,000,000 samples |
| `mp4.MaxTracks` | 64 |
| `mp4.MaxMovieHeaderSize` | 512 MiB |
| `mp4.MaxSegmentBytes` | 256 MiB held by the segmenter |
| `webm.MaxFrames` | 8,000,000 |
| `ogg.MaxHeaderSize`, `ogg.MaxPacketSize` | 16 MiB, 4 MiB |
| `mp3.MaxSyncSearch`, `mp3.MaxFrames` | 64 KiB, 8,000,000 frames in the seek index |
| `flac.MaxFrameSize`, `flac.MaxSyncSearch` | 4 MiB, 1 MiB |
| `wav.MaxChannels` | 64 |

## Pipelines

| Interface | Implemented by |
| --- | --- |
| `PacketReader`, `PacketSeeker` | `mp4.PacketSource`, `webm.PacketSource`, audio packet sources, `ogg.Reader`, `mp3.Reader`, `flac.Reader`, `wav.Reader` |
| `PacketWriter`, `PacketWriteCloser` | `mp4` and `webm` writers, `mp4.VideoFile`, `mp4.Segmenter`, `PacketWriterFunc` |
| `FrameReader` | `mediacodec.DecodeReader` |
| `FrameWriter` | `mediacodec.EncodeWriter` |

- A transcoder is `CopyFrames(ctx, NewEncodeWriter(enc, dst), NewDecodeReader(dec, src))`, then `Flush` on the writer.
- A filter (scaler, overlay) implements `FrameReader` or `FrameWriter` around another.
- Open the decoder with `WithTimeScale(src.TimeScale())` so frames keep the source clock. Call `DecodeReader.Reset` after a seek.
