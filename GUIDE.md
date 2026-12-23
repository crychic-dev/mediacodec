# mediacodec guide

The API in detail. The [README](README.md) has the overview and the
status of each platform; the `REPORT_*.md` files have what each backend
does on its platform ([macOS](REPORT_MACOS.md), [iOS](REPORT_IOS.md),
[Android](REPORT_ANDROID.md), [Linux](REPORT_LINUX.md),
[Windows](REPORT_WINDOWS.md), [browsers](REPORT_BROWSER.md)).

- [Codec API](#codec-api)
- [Readers, writers and pipelines](#readers-writers-and-pipelines)
- [Audio](#audio)
- [MP4 files](#mp4-files)
- [WebM files](#webm-files)
- [HEIC and AVIF images](#heic-and-avif-images)
- [Still pictures](#still-pictures)
- [Video frames](#video-frames)
- [Environment variables](#environment-variables)

## Codec API

Decoding:

```go
dec, err := mediacodec.NewDecoder(ctx, mediacodec.H264)
if err != nil { /* errors.Is(err, mediacodec.ErrUnsupported) when no backend can decode it */ }
defer dec.Close()

r := annexb.NewReader(file, mediacodec.H264)
for {
	au, err := r.Next()
	if err == io.EOF {
		break
	}
	if err := dec.Send(ctx, mediacodec.Packet{Data: au, PTS: pts}); err != nil {
		return err // errors.Is(err, mediacodec.ErrAgain): Receive first, then resend
	}
	for {
		f, err := dec.Receive(ctx)
		if errors.Is(err, mediacodec.ErrAgain) {
			break
		}
		// f.Planes[0] is Y, f.Planes[1] is interleaved CbCr (NV12)
		f.Release()
	}
}
dec.Flush(ctx) // then Receive until io.EOF
```

Encoding:

```go
enc, err := mediacodec.NewEncoder(ctx, mediacodec.H264, 1920, 1080,
	mediacodec.WithFrameRate(30),
	mediacodec.WithBitrate(4_000_000),      // VBR; add WithRateControl(mediacodec.CBR) for CBR
	mediacodec.WithKeyframeInterval(60))    // keyframe every two seconds
if err != nil { /* errors.Is(err, mediacodec.ErrUnsupported) */ }
defer enc.Close()

for i, f := range frames { // *mediacodec.Frame, NV12 planes owned by the caller
	f.PTS = int64(i) * int64(mediacodec.DefaultTimeScale) / 30
	if err := enc.Send(ctx, f); err != nil { // the frame is copied before Send returns
		return err
	}
	for {
		p, err := enc.Receive(ctx)
		if errors.Is(err, mediacodec.ErrAgain) {
			break
		}
		out.Write(p.Data) // one Annex-B access unit; p.Keyframe, p.PTS, p.DTS
	}
}
enc.Flush(ctx) // then Receive until io.EOF
```

### Backend selection

`NewDecoder` and `NewEncoder` try three passes and return the first
backend that opens: the platform backends restricted to hardware, the same
backends with the operating system's software codecs allowed (Media
Foundation software MFTs, VideoToolbox software, Android `c2.android.*`,
the browser's software codecs), then the codecs written in Go (`govpx`
for VP8 and VP9, `dav1d` for AV1 decoding). Any failure to open moves
on, except a cancelled context; when nothing opens, the
`*UnsupportedError` lists every attempt's error in `Causes`
(`errors.As` reaches them) and matches `ErrUnsupported`. A backend that
cannot honour a requested control declines.

`dav1d` is dav1d 1.5.5 (C only, 8-bit, one thread) compiled to Go
assembly by goasm, in `internal/dav1d/cdav1d`. It builds for Linux,
macOS and Windows (Android and iOS included) on amd64 and arm64 and is
absent on other architectures and in the browser. It decodes 8-bit 4:2:0
streams up to 8192x8192 and refuses others with `ErrUnsupported` from
their sequence header, before dav1d allocates anything. It decodes on the
goroutine that calls `Send`, one temporal unit at a time, so a
cancelled context takes effect at the next call. The generated files are
committed; `scripts/gen-dav1d.sh` regenerates them from the pinned dav1d
tarball and goasm tree, and its `-check` mode compares them byte for
byte.

```go
b := dec.Backend() // mediacodec.BackendInfo{Name: "vaapi", Hardware: true, Device: "..."}
enc, err := mediacodec.NewEncoder(ctx, mediacodec.H264, w, h, mediacodec.WithHardwareOnly())
err = enc.SetBitrate(2_000_000) // takes effect on the next frame
```

`WithHardwareOnly` stops after the first pass. `SetBitrate` changes the
target of a running encoder, on the running session where the backend's
API allows it: VA-API from the next picture (a target beyond the level the
stream declared starts a new sequence there), NVENC through
`nvEncReconfigureEncoder`, Intel VPL through `MFXVideoENCODE_Reset`
(whose runtime may start a new sequence), Media Foundation through the
Codec API, VideoToolbox through the session's bitrate property, MediaCodec
through the `video-bitrate` parameter, WebCodecs by configuring the
encoder again, and govpx itself. Where that fails, and for a session
opened for constant quality, a new session on the same backend takes over
at the next frame, which is coded as a keyframe; the running session
keeps encoding until then, and stays when the new one fails to open.

Set `Frame.ForceKeyframe` to start a segment on a given frame, `WithBFrames`
to allow reordering (packets then come in decode order with `DTS` lagging
`PTS`), `WithQuality(0.7)` for constant quality instead of a bitrate, and
`WithLowLatency` for live streaming. Encoder controls: target bitrate with
VBR or CBR, constant quality, keyframe interval, forced keyframes, B-frames
on/off, low-latency mode, profile, and in-band VPS/SPS/PPS in front of every
keyframe. Which of them a backend honours is in its report.

Pixel formats and frame order:

```go
dec, err := mediacodec.NewDecoder(ctx, mediacodec.H264,
	mediacodec.WithOutputFormat(mediacodec.RGBA)) // display order by default
...
f, err := dec.Receive(ctx)
img.WritePixels(f.Planes[0]) // *ebiten.Image of f.Width x f.Height; rows are 4*Width bytes
f.Release()

enc, err := mediacodec.NewEncoder(ctx, mediacodec.H264, w, h,
	mediacodec.WithInputFormat(mediacodec.RGBA), mediacodec.WithFrameRate(60))
pix := make([]byte, 4*w*h)
screen.ReadPixels(pix)
enc.Send(ctx, &mediacodec.Frame{Width: w, Height: h, Format: mediacodec.RGBA,
	Planes: [][]byte{pix}, Strides: []int{4 * w}, PTS: pts})
```

`PixelFormat.PlaneCount`, `PlaneLayout` and `FrameSize` describe the plane
layout of each format.

### Display order

Decoded frames come back in display order: the slice headers are parsed in
Go to derive picture order counts, and frames are held back no longer than
the stream's reorder bound. `WithDecodeOrder` switches back to the order the
hardware produces, which is what a transcoder that keeps the original
timestamps wants. (AV1 temporal units already arrive in presentation order
and yield one frame each, so neither applies to them.) On Windows the
display order comes from the Media Foundation decoder itself, and on Linux
with Intel VPL from the VPL runtime, so `WithDecodeOrder` has no effect
there.

The reorder bound comes from the stream. H.264 streams whose SPS has no VUI
`bitstream_restriction` (VideoToolbox's own encoder writes none) are held
back by the DPB size the level allows (4 frames at 1080p level 4.0, 7 at
320x240), as the standard requires, unless they signal that they cannot
reorder (`pic_order_cnt_type` 2, intra-only, constrained profiles).
Latency-sensitive callers decoding such streams should use
`WithDecodeOrder`. HEVC `pic_output_flag` 0 is not interpreted.

### RGBA and BGRA

`WithOutputFormat(mediacodec.RGBA)` (or `BGRA`) returns packed 8-bit
pixels with rows of exactly `4*Width` bytes, ready for
`ebiten.Image.WritePixels` or an `image.RGBA`; `WithInputFormat` accepts the
same formats for encoding, which is what `ebiten.Image.ReadPixels` produces.
Alpha is 255 on output and ignored on input.

- Where the engine converts by itself (VideoToolbox, the browser's
  `copyTo`, NVENC for input) it does so; see the reports.
- Otherwise the library converts in Go (`internal/pixconv`, rows split
  across cores, about 0.8 ms per 1080p frame on an Apple M3). Encoder
  input is converted with BT.709 in video range, chroma averaged over 2x2
  pixels, and the backend is asked to tag the stream as BT.709. Decoder
  output follows the stream's VUI, or for AV1 the sequence header's colour
  configuration (BT.601, BT.709 or BT.2020, video or full range); a stream
  that names no matrix gets BT.709 when the picture is wider than 704 or
  taller than 576 pixels and BT.601 otherwise, which is where VideoToolbox
  draws the line, so the colours are the same on every backend. Every
  chroma sample colours its 2x2 block of pixels (no chroma interpolation),
  and the frames live in Go memory.

### Packets

- H.264 and HEVC input and output are Annex-B, one access unit per
  `Packet`; use `annexb.Reader` to split a raw elementary stream.
- AV1 input is one temporal unit per `Packet` in the low-overhead OBU
  format (what an IVF frame or an ISOBMFF `av01` sample holds, with or
  without temporal delimiters); use `ivf.Reader` to split an IVF file.
  Every unit yields exactly one frame, in presentation order and with the
  packet's PTS. Decoding starts, and resumes after `Flush`, at a unit with
  a shown key frame; the sequence header is kept and handed to the decoder
  again when such a unit does not carry one. AV1 encoders produce temporal
  units without temporal delimiters, each key frame preceded by the
  sequence header (the form IVF, MP4 and WebM files store).
- VP8 input is one frame per `Packet`, VP9 one frame or superframe (an
  IVF frame or a WebM block). Decoding starts, and resumes after `Flush`,
  at a key frame. RGB conversion uses BT.601 for VP8 and the colour space
  of VP9's key frames. Platform decoders get each packet as it is (a
  superframe stays whole); a packet that only refreshes a reference
  yields no frame, on every backend.
- The codec API does not parse containers. The package
  `github.com/crychic-dev/mediacodec/mediaformat` does, in pure Go and
  without a dependency: `mediaformat/mp4` reads and writes MP4 files (see
  [MP4 files](#mp4-files)), `mediaformat/webm` WebM and Matroska files
  with AV1, VP8, VP9, H.264, HEVC and Opus (see [WebM files](#webm-files)), `mediaformat/ogg` Ogg Opus,
  `mediaformat/ivf` and `mediaformat/adts` the raw formats and
  `mediaformat/annexb` Annex-B byte streams. `Packet`, `Codec` and the
  packet interfaces of this package are `mediaformat`'s, so a demuxed
  track goes into a decoder as it is. Other Matroska codecs and TS are
  not covered, and AVCC/HVCC output is not offered by the encoders
  themselves.

## Readers, writers and pipelines

The Send/Receive loops above are written once in the root package, around
four small interfaces that the other packages implement:

| Interface | Role | Implemented by |
| --- | --- | --- |
| `PacketReader`, `PacketSeeker` | coded pictures in decode order, with a time scale; seeking by keyframe | `mp4.PacketSource`, `webm.PacketSource`, your own reader over `annexb.Reader` or `ivf.Reader`; consumed by `DecodeReader` |
| `PacketWriter`, `PacketWriteCloser` | where encoded packets go | `mp4.VideoWriter`, `mp4.AudioWriter`, `mp4.VideoFile`, `AVFile.Video()`/`Audio()`, `mp4.Segmenter`, `webm.VideoWriter`, `webm.AudioWriter`, `webrtc.Broadcaster`, `PacketWriterFunc` |
| `FrameReader` | raw frames out | `DecodeReader` (a `Decoder` fed from a `PacketReader`) |
| `FrameWriter` | raw frames in | `EncodeWriter` (an `Encoder` drained into a `PacketWriter`) |

A transcoder is the four of them in a row:

```go
src := video.PacketSource()                                   // *mp4.VideoTrack
dec, _ := mediacodec.NewDecoder(ctx, src.Codec(), mediacodec.WithTimeScale(src.TimeScale()))
enc, _ := mediacodec.NewEncoder(ctx, mediacodec.HEVC, w, h,
	mediacodec.WithTimeScale(src.TimeScale()), mediacodec.WithBitrate(6_000_000))
out := mediacodec.NewEncodeWriter(enc, track)               // track: *mp4.VideoWriter

n, err := mediacodec.CopyFrames(ctx, out, mediacodec.NewDecodeReader(dec, src))
err = out.Flush(ctx)                                          // the frames the encoder still holds
```

- `DecodeReader.ReadFrame` returns one frame at a time (release it when
  done) and `io.EOF` at the end; after `PacketSeeker.SeekKeyframe`, call
  `Reset` to drop what the decoder still holds.
- `EncodeWriter.WriteFrame` encodes a frame and writes the packets that
  became ready; `Flush` ends the stream.
- `CopyFrames` moves frames between any `FrameReader` and `FrameWriter`,
  so a filter (a scaler, an overlay) is a type that implements one of them
  around the other.
- `HasHardware(ctx, codec, direction)` tells in advance whether `NewDecoder`
  or `NewEncoder` can succeed with `WithHardwareOnly`.
- `Frame.RGBAImage()` copies an RGBA or BGRA frame into an `*image.RGBA`,
  and `RGBAFrame(img, pts)` wraps an image as encoder input without
  copying.
- `annexb.FromLengthPrefixed`, `AppendLengthPrefixed` and `AppendUnit`
  convert between Annex-B and the length-prefixed samples of MP4 and HEIF
  (AVCC, HVCC).

## Audio

The package `github.com/crychic-dev/mediacodec/audiocodec` decodes and
encodes AAC and Opus. `NewDecoder` and
`NewEncoder` have the Send/Receive/Flush loop of the video constructors.
Samples travel in a `Frame`, which is plain Go memory (interleaved 16-bit
or float samples in `Data`) and needs no `Release`. The codecs are the
ones the operating system or the browser ships, then Opus in Go (`gopus`);
all run in software (`audiocodec.Probe` lists them, `Backend()` names the
one in use). Any failure to open moves on to the next backend, as for
video. What each platform has is in its report.

Opus encoder controls are requirements; a backend that cannot honour one
declines. libopus and gopus honour all of them and loss recovery;
WebCodecs the ones the browser keeps in its copy of the configuration,
except DTX, whose packets Chrome and Firefox drop, and none on WebKit;
MediaCodec complexity 1 to 10 on the framework's encoder; AudioToolbox
none:

```go
enc, _ := audiocodec.NewEncoder(ctx, audiocodec.Opus, 48000, 1,
	audiocodec.WithBitrate(32_000), audiocodec.WithApplication(audiocodec.ApplicationVoIP),
	audiocodec.WithSignal(audiocodec.SignalVoice), audiocodec.WithInbandFEC(),
	audiocodec.WithPacketLoss(10), audiocodec.WithDTX(), audiocodec.WithComplexity(5))

dec, _ := audiocodec.NewDecoder(ctx, enc.Format(), audiocodec.WithLossRecovery())
dec.SendLost(ctx, lostPTS, 960, next.Data) // FEC from the next packet, or concealment with nil
dec.Send(ctx, next)                        // then the next packet itself
```

`audiocodec.Packet` and `audiocodec.Format` have the fields of
`mediaformat.Packet` and `mediaformat.AudioFormat`, so a plain conversion
carries them between a container and a codec:

```go
// Decode the audio track of a file.
d, _ := mp4.Open("movie.mp4")
a := d.Audio()                                  // AAC or Opus; nil when there is none
dec, _ := audiocodec.NewDecoder(ctx, audiocodec.Format(a.Format()))
src := a.PacketSource()
for {
	p, err := src.ReadPacket()
	if err == io.EOF { break }
	dec.Send(ctx, audiocodec.Packet(p))
	f, _ := dec.Receive(ctx)                    // one frame per packet
	play(f.Int16s(), f.SampleRate, f.Channels)  // interleaved samples
}

// Encode PCM and write it next to a video track.
enc, _ := audiocodec.NewEncoder(ctx, audiocodec.AAC, 48000, 2,
	audiocodec.WithBitrate(128_000))
m, _ := mp4.Create("out.mp4")
aw, _ := m.AddAudioTrack(mediaformat.AudioFormat(enc.Format()), 48000) // time scale: the sample rate
enc.Send(ctx, audiocodec.S16Frame(samples, 48000, 2, 0))
for {
	p, err := enc.Receive(ctx)
	if errors.Is(err, audiocodec.ErrAgain) { break }
	aw.WritePacket(mediaformat.Packet(p))
}
enc.Flush(ctx)                                  // then Receive until io.EOF
m.Close()
```

- **`Format`** (`mediaformat.AudioFormat` on the container side)
  describes a compressed stream: codec, sample rate, channels, the codec
  configuration (`Config`: the AudioSpecificConfig of AAC, the `OpusHead`
  of Opus; `mediaformat/aac` and `mediaformat/opus` read and write them)
  and the encoder's delay. Containers report it (`mp4.AudioTrack.Format`,
  `adts.Reader.Format`, `ogg.Reader.Format`), an encoder reports the one
  of its output (`Encoder.Format`), and decoders and muxers take it. For a stream from elsewhere it is enough to fill in the codec,
  the sample rate and the channel count; an AAC decoder then assumes
  AAC-LC.
- **Packets** are raw: one AAC access unit without ADTS header, one Opus
  packet. `mediaformat/adts` adds and removes the ADTS header for `.aac`
  files.
- **Time.** An audio decoder hands each packet's PTS on to its frame.
  An encoder counts PTS and `Packet.Duration` in samples (the time scale
  defaults to the sample rate; `WithTimeScale` changes it), takes the PTS
  of the first frame as the start and treats everything sent after it as
  one continuous signal, in frames of any length. A frame longer than the
  encoder's output queue (a minute of PCM in one `Send`) is encoded in
  parts: `Send` stops once the queue is full and `Receive` encodes the
  rest as it hands packets out, so the queue stays bounded while the
  caller holds the frame; `Flush` encodes whatever is left at once.
- **Delay.** Encoders start early: the first packets of a stream code
  samples that are not part of the recording (2112 for AudioToolbox's AAC,
  312 for its Opus; `Format.Delay`), and the last packet is padded to
  full length. Timestamps account for this: a stream whose first sample
  is at 0 starts with a packet at PTS `-Delay`, and the last packet's
  `Duration` ends at the last real sample. The decoder returns every
  sample a packet codes, so a player drops what lies before the start of
  the presentation and after its end. The MP4 muxer records both in the
  track's edit list and sample table; ffmpeg then plays the samples that
  went in from the first one on (for AAC to the last one exactly; for Opus
  it also plays the padding of the last packet, as it does with files of
  its own). Backends that do not report their encoder's delay (MediaCodec,
  libfdk-aac, Media Foundation, WebCodecs) have it measured: the first
  encoder for a configuration encodes a short signal, decodes it and looks
  for it in the result.
- **Flush** resets a decoder (after a seek) and ends a signal on an
  encoder; both can be used again afterwards. After a jump a decoder
  needs a moment to run in: `mp4.AudioPacketSource.SeekKeyframe`
  positions itself one packet (AAC) or 80 ms (Opus) before the target for
  that reason, and the samples up to the target are to be dropped.
- **Channels** come out in the order of a WAV file (left, right, centre,
  LFE, surrounds), up to 5.1. Encoding takes mono and stereo.
- **Sample rate.** The decoder returns the stream's rate (48 kHz for Opus,
  whatever the recording had) and the encoder takes what it is given
  (Opus: 48 kHz only). The library does not resample.
- **No device.** The library neither plays nor records sound: it stops at
  PCM, like the video side stops at pixels.

### AAC and licences

AAC is covered by patents that are licensed per unit to whoever ships an
encoder or decoder. This library ships neither: it contains no AAC code
and bundles no AAC library. It calls the codec that is
part of the operating system, whose vendor is the licensee, in the same
way it calls the system's H.264 and HEVC engines; that the codec runs on
the CPU rather than in hardware makes no difference to that. For the same
reason there is no pure Go fallback for AAC and there will not be one.
Opus is royalty-free and the safe choice where a codec has to be picked.
On Linux, where no vendor ships a codec with the system, the AAC backends
only ever use a library that is already installed (libavcodec, libfdk-aac):
whoever put it there, the distribution or the user, is the one who shipped
the codec, and a machine without either has no AAC. A program that wants
AAC on Linux should say which packages it needs rather than carry the
libraries along. This is how the situation is commonly understood, not
legal advice; a product that ships commercially should have it checked.

## MP4 files

The codec API stops at the elementary stream: packets in, frames out,
Annex-B on both ends. Files need a container, and
`github.com/crychic-dev/mediacodec/mediaformat/mp4` is the bridge for
MP4, M4A and MOV. It reads and writes the ISOBMFF boxes itself, in pure Go
with no dependency (the decoder configuration records `avcC` and `hvcC`
are built from the parameter sets the encoder puts in-band):

```go
d, _ := mp4.Open("movie.mp4")
v := d.Video()                      // codec, size, time scale, sample table
pkt, _ := v.Packet(i)               // Annex-B access unit with SPS/PPS in front of keyframes
dec, _ := mediacodec.NewDecoder(ctx, v.Codec, mediacodec.WithTimeScale(int32(v.TimeScale)))
dec.Send(ctx, pkt)                  // pkt.PTS is the MP4 sample time

m, _ := mp4.Create("out.mp4")
vw, _ := m.AddVideoTrack(mediacodec.HEVC, v.TimeScale)
vw.WritePacket(p)                   // p from Encoder.Receive: Annex-B, PTS, DTS, Keyframe
aw := m.AddPassthroughTrack(d.Others()[0])
aw.WriteSample(s)                   // audio copied as is
m.Close()                           // writes moov
```

`d.Audio()` is the audio track for decoding (AAC in `mp4a`, Opus) and
`m.AddAudioTrack(enc.Format(), timeScale)` the track for an audio
encoder's packets; see [Audio](#audio).

What the package takes care of:

- `Track.MediaTimeOffset` carries the edit list. A B-frame stream's first
  picture has a PTS above its DTS and the muxer hides that delay with an
  `elst`; sample PTS minus the offset is the time a player shows the frame.
- The muxer learns SPS/PPS/VPS from the packets (mediacodec encoders put
  them in front of every keyframe) and strips them from the samples, so the
  output is `avc1`/`hvc1` as QuickTime and browsers expect.
- VideoToolbox numbers decode times from the first PTS when B-frames are on,
  so a reordered picture can carry DTS > PTS. MP4 needs DTS ≤ PTS, so the
  muxer shifts every DTS back by the largest lag; durations are unchanged and
  the edit list absorbs the start delay. The tests check that ffprobe sees
  the same presentation times as in the source.
- The demuxer applies an empty edit in front of a track the same way:
  the wait is taken off `MediaTimeOffset`, so the times of every packet
  source count from the start of the presentation and two tracks of a
  file line up. The tracks of one `Demuxer` may be read from different
  goroutines.
- An audio track's edit list starts at the encoder's delay, so players
  begin at the first real sample, and the last sample is as short as the
  signal's end makes it. The tracks written from packets share a clock:
  when one starts later than the other (sound that begins half a second
  into the picture), it gets an empty edit of that length in front.
  Tracks copied with `AddPassthroughTrack` keep the edit list of their
  source, rescaled to the output's movie time scale (QuickTime files
  count theirs in 600ths of a second, ffmpeg's in the audio sample rate;
  `Demuxer.MovieTimeScale` reports the source's).
- Progressive output only (`ftyp`, `mdat`, `moov` at the end), `stco` or
  `co64` as the size requires, one chunk per run of samples of the same
  track. Fragmented input is rejected. An edit list that ends the
  presentation before the last sample (ffmpeg cuts the padding of the
  last audio packet that way) shortens `PresentationLength` and the
  `Duration` of the packets that run past the end.
- `VideoTrack.Orientation()` reports the quarter turn and mirror of the
  track header's matrix: phones store portrait video as landscape
  pictures with a rotation of 90 degrees clockwise.
- `VideoTrack.PacketSource()` hands out access units with presentation
  times and seeks by the sync-sample table. `VideoTrack.ElementaryStream()`
  is the same track as a raw Annex-B stream.
- `CreateVideoFile` is the one-track file for encoder output (a
  `mediacodec.PacketWriteCloser`). `CreateAVFile` is the same with an
  audio track next to the video: `Video()` and `Audio()` are a
  `PacketWriteCloser` each, safe to write from different goroutines, and the file is finished
  when both are closed or on `AVFile.Close`. Both tracks' PTS must count
  on one clock; the one that starts later waits behind an empty edit.
  `Segmenter` cuts encoder packets into CMAF/fMP4
  segments for live HLS: an init segment, then one `moof`+`mdat` per
  segment, each starting at a keyframe. It needs PTS == DTS, so encode
  without B-frames. A stream whose keyframes stop coming is an error
  (after four segment lengths, or `MaxSegmentBytes` of held samples)
  rather than unbounded memory.
- Files are untrusted input. The sample tables are checked against the
  file, and a file whose tracks hold more than `MaxSamples` (8 million
  together, about 37 hours at 60 fps) or that has more than `MaxTracks`
  (64) tracks is refused, because the index costs 24 bytes per sample
  whatever the file's size; lower them for a program that opens files from
  anywhere. The reader may start at any offset (an MP4 embedded in another
  file); offsets are taken from there.

## WebM files

`github.com/crychic-dev/mediacodec/mediaformat/webm` reads and writes
WebM, the Matroska subset of the web, for the pair every browser records
and plays: AV1 video (`V_AV1`) and Opus audio (`A_OPUS`). The demuxer
also reads VP8 (`V_VP8`) and VP9 (`V_VP9`) video, one frame or
superframe per packet as stored, and the H.264 and HEVC video of Matroska
files (`V_MPEG4/ISO/AVC`, `V_MPEGH/ISO/HEVC`), as Annex-B access units
with the parameter sets of `CodecPrivate` in front of keyframes and in
the file's decode order (Matroska stores no decode times, so each packet's
DTS is the presentation time of its rank, moved back by the reordering
delay). It is written from the Matroska and WebM
specifications without a dependency; Vorbis tracks are listed by
`Demuxer.Tracks` but not read.

```go
d, _ := webm.Open("movie.webm")
v := d.Video()                      // AV1, size, PacketSource with keyframe seeking
a := d.Audio()                      // Opus: Format() for audiocodec.NewDecoder, PacketSource

m, _ := webm.Create("out.webm")
vw, _ := m.AddVideoTrack(mediacodec.AV1, timeScale) // configuration from the first keyframe's sequence header
aw, _ := m.AddAudioTrack(mediaformat.AudioFormat(enc.Format()), 48000) // packets from an Opus audiocodec.Encoder
vw.WritePacket(p)
aw.WritePacket(q)
m.Close()                           // Cues, SeekHead, duration, Segment size
```

Opus needs no Ogg container here: a block holds one Opus packet as the
encoder gives it, the OpusHead goes into the track's `CodecPrivate`, the
encoder's delay into `CodecDelay` and the padding of the last packet into
`DiscardPadding`, so ffmpeg and browsers start and stop at the real
samples. (A `.opus`/`.ogg` file is a different container that this
library does not write.)

What the package takes care of:

- The demuxer indexes every video and Opus frame when it opens the file
  instead of trusting `Cues`, so the files a browser's `MediaRecorder`
  leaves behind (Segment and Clusters of unknown size, no Cues, no
  duration) open and seek like any other, and a file cut off while it
  was being written opens with the frames it has. Xiph, EBML and fixed
  lacing are read. Files are untrusted input: element sizes are checked
  against their parents and the file, and more than `MaxFrames` (8
  million) frames are refused.
- Video packets carry the block timestamps (milliseconds in nearly every
  file, `TimeScale` 1000). A keyframe whose block lacks the sequence
  header gets the one from the track's `av1C` in front, so a decoder can
  start at any keyframe.
- Audio packets are in samples at 48 kHz on the presentation's time line:
  the first packet starts the codec delay before 0, as an encoder's
  packets do, and `Duration` leaves the `DiscardPadding` out. Seeking
  lands the track's `SeekPreRoll` (80 ms) early, so drop the samples
  before the target.
- The muxer writes temporal delimiters out of the AV1 blocks, starts a
  Cluster at every video keyframe (every 5 s for audio only), puts a
  CuePoint on each and interleaves the tracks by time: a track that runs
  more than `InterleaveWindow` (1 s) ahead of another is written anyway.
  The output must be seekable. The video comes from an AV1 encoder (VA-API
  on Linux) or from a remux (an `mp4.VideoTrack` with AV1, an IVF file,
  another WebM file).

The tests generate files with ffmpeg (SVT-AV1 and libopus, also in its
live mode with unknown sizes) and compare every packet with ffprobe,
remux them and check that ffmpeg decodes the copy to the same pictures,
decode the AV1 of a written file bit-exactly against libdav1d, and take
Opus from the system's encoder through a WebM file to ffmpeg's decoder
and back.

## Ogg Opus files

`github.com/crychic-dev/mediacodec/mediaformat/ogg` reads and writes Ogg
Opus (`.opus`, RFC 7845), the file an Opus encoder's packets go into when
there is no picture:

```go
r, _ := ogg.Open("voice.opus")       // the first logical stream, which must be Opus
dec, _ := audiocodec.NewDecoder(ctx, audiocodec.Format(r.Format()))
p, _ := r.ReadPacket()              // PTS at 48 kHz; the first packet starts at -PreSkip
r.SeekKeyframe(10 * time.Second)    // 80 ms of preroll before the target

w, _ := ogg.Create("out.opus", mediaformat.AudioFormat(enc.Format()), 48000)
w.WritePacket(mediaformat.Packet(q)) // the last packet's short Duration trims the end
w.Close()                           // the last page carries the end-of-stream flag
```

The reader checks every page's CRC, follows packets across pages and
takes the end trimming from the last page's granule position; over an
`io.ReadSeeker` it also seeks (by the page headers, read on the first
seek) and knows its `Length`. Other codecs in Ogg (Vorbis, FLAC) are not
read.

## HEIC and AVIF images

`github.com/crychic-dev/mediacodec/image/heif` (HEIC: HEVC pictures) and
`github.com/crychic-dev/mediacodec/image/avif` (AVIF: AV1 pictures) read
and write HEIF still images with the hardware codecs. They follow the
conventions of `image/jpeg` and `image/png`, and importing one registers
its format with the standard `image` package:

```go
import (
	_ "github.com/crychic-dev/mediacodec/image/avif"
	_ "github.com/crychic-dev/mediacodec/image/heif"
)

img, format, err := image.Decode(file)         // format: "heic", "avif" or "heif"
cfg, _, err := image.DecodeConfig(file)        // size after rotation; nothing is decoded
```

Both packages have the same functions:

```go
img, err := heif.Decode(r)                     // image.Image (an *image.RGBA)
err = heif.Encode(w, img, nil)                 // HEIC with the encoder's default quality
err = heif.Encode(w, img, &heif.Options{Quality: 0.8, TileSize: 512, Rotation: 90})

rgba, info, err := heif.DecodeBytes(data, mediacodec.WithHardwareOnly())
info, err = heif.DecodeInfo(data)              // size, tiles, rotation; no decoder needed

heif.MaxPixels = 4096 * 4096                   // bounds for every decode, as http.DefaultMaxHeaderBytes
rgba, info, err = heif.DecodeBytesWithLimits(data, heif.Limits{MaxPixels: 8192 * 8192})
rgba, info, err = heif.DecodeWithLimits(file, heif.Limits{MaxTiles: 64}, mediacodec.WithHardwareOnly())
```

- Each package reads only its own codec and says so when handed the
  other's file. A file whose major brand is the generic `mif1` does not
  name its codec: `image.Decode` reports it as `"heif"` and decodes it when
  the package for its pictures is imported.
- Decoding needs an HEVC or AV1 decoder and encoding a platform encoder;
  the error wraps `mediacodec.ErrUnsupported` on a machine without one (no
  Apple Silicon chip encodes AV1, so `avif.Encode` fails there). HEIC
  needs a platform decoder (hardware or the system's software one); AVIF
  also decodes through the `dav1d` backend on amd64 and arm64.
  `DecodeConfig` and `DecodeInfo` read only the file structure and work
  everywhere. `Decode` and `DecodeConfig` given a reader that can seek
  (an `*os.File`) read the headers and then only the items they need; any
  other reader is read into memory up to `MaxInputBytes`.
- Limits: a HEIF file declares its picture and grid sizes itself, and its
  item table may point every grid cell at one coded tile, so a few hundred
  bytes can describe a 16 GiB canvas stitched from 65,000 decodes.
  Decoding refuses a file beyond `MaxPixels` (16384 x 16384), `MaxTiles`
  (4096) or `MaxInputBytes` (256 MiB) with an error wrapping `ErrTooLarge`
  before allocating the canvas or opening a decoder; the defaults are
  libavif's and libheif's. They are package variables because the decoders
  `image.Decode` calls take no options; `DecodeWithLimits` and
  `DecodeBytesWithLimits` take a `Limits` for one call. `DecodeConfig` and
  `DecodeInfo` still report the declared size, as `image/png` does.
- The result is opaque RGBA: alpha planes are neither read nor written,
  and only 8-bit 4:2:0 pictures are handled (iPhone HDR photos are 10-bit
  and out of scope).
- Colours: the decoder converts to RGB with what the bitstream declares.
  An HEVC stream that declares nothing (some software encoders leave the
  VUI out and describe the colours only in the item's `colr` property) is
  converted from NV12 in Go with the `colr` matrix and range; otherwise a
  full-range picture would come out with stretched contrast.

A HEIF file is an ISOBMFF `meta` box of items (coded pictures, a `grid`
that tiles them) with properties (`hvcC`/`av1C` decoder configuration,
`ispe` size, `irot`, `imir`, `clap`, `colr`, `pixi`) and an `mdat` with the
coded data. The two packages share the code that parses and writes it
(mp4ff only supplies the `hvcC`/`av1C` record parsers) and leave the
pictures to the codecs:

- **Decode**: for each coded item, `hvcC`'s parameter sets plus the
  length-prefixed NAL units become one Annex-B packet (AV1: the temporal
  unit, with the sequence header from `av1C` if the item lacks one); all
  items go through one decoder opened with `WithOutputFormat(RGBA)` and
  `WithDecodeOrder()`, grids are stitched tile by tile and cropped to the
  grid size, then `clap`, `irot` and `imir` are applied in their stored
  order.
- **Encode**: one keyframe per picture or tile (`WithKeyframeInterval(1)`,
  `ForceKeyframe`, `WithQuality`), VPS/SPS/PPS from the packet into `hvcC`,
  the slices as the item data. `TileSize` writes a grid like phone cameras
  do; `Rotation` stores an `irot`. Odd sizes are padded by a replicated
  row or column and declared through `clap`, because the hardware encoders
  work on even 4:2:0 pictures (VideoToolbox rounds an odd request down to
  320x202 for 321x203).
- **AVIF**: decoding works wherever `Probe` lists an AV1 decoder (M3 and
  newer Macs, recent GPUs on Linux and Windows, `dav1d` on amd64 and
  arm64 everywhere but the browser); encoding needs an AV1
  encoder, which only the VA-API backend drives so far. `avif.Encode`
  through it has not been verified: on an AMD Radeon 890M, `imgconv` fell
  back to its software encoder for a 720x1280 picture.

Tests use macOS ImageIO (`sips`) as the reference for the files this
package writes (single, grid, rotated, odd sizes) and for HEIC input, and
ffmpeg for AVIF input and for the rotation direction (ffmpeg maps `irot` to
a display matrix and autorotates; ImageIO keeps it as orientation
metadata). ImageIO resamples `clap`-cropped pictures instead of cropping,
and ffmpeg rounds odd `clap` sizes to even, so odd pictures are compared
with the source instead.

## Still pictures

`github.com/crychic-dev/mediacodec/picture` decodes and encodes still
pictures with the platform's image codecs and falls back to Go's:

```go
w, h, err := picture.Probe(ctx, data) // upright size, no pixels decoded
img, backend, err := picture.Decode(ctx, data, picture.DecodeOptions{MaxEdge: 512})
out, _, err := picture.Encode(ctx, img, picture.EncodeOptions{Format: picture.JPEG, Quality: 85})
```

`ProbeFile` and `DecodeFile` take a path; ImageIO, WIC, glycin and
AImageDecoder then read the file themselves.

- **Decode** returns the first frame as an `*image.RGBA` (premultiplied
  alpha) in sRGB, upright: EXIF orientation for JPEG, `irot`/`imir` for
  HEIF. With `MaxEdge` it is scaled down so that its longer edge is at
  most that, keeping the aspect ratio (`Fit` rounds the shorter edge).
- **Limits**: a picture whose stored width times height exceeds
  `MaxPixels` (default `DefaultMaxPixels`, 12032 x 9024) fails with an
  error wrapping `ErrTooLarge` before its pixels are decoded. Each backend
  reads the declared size first; the browser decodes before it tells the
  size, so the Go header readers check the size there.
- **Chain**: the backends of the platform that list the sniffed format,
  then the Go backend. A failure moves on to the next one; `ErrTooLarge`
  and a cancelled context end the call. `Decode` and `Encode` return the
  `BackendInfo` of the backend that served; `Decoders(mimeType)` and
  `Encoders(mimeType)` list them in that order.
- **Encode** writes JPEG (`Quality` 1 to 100, 0 means 75) or PNG. JPEG
  has no alpha: a transparent picture is written over black, as
  `image/jpeg` does.

| Backend | Platform | Decodes | Encodes | Notes |
| --- | --- | --- | --- | --- |
| `imageio` | macOS, iOS | what `CGImageSourceCopyTypeIdentifiers` lists | JPEG, PNG | `CreateThumbnailFromImageAlways` + `WithTransform`, `ThumbnailMaxPixelSize`; drawn into an sRGB bitmap context |
| `wic` | Windows | the registered WIC decoders' MIME types | JPEG, PNG | orientation from `System.Photo.Orientation`, applied in Go; Fant scaler |
| `aimagedecoder` | Android 11+ | JPEG, PNG, GIF, WebP, BMP, HEIF, ICO, WBMP, DNG | JPEG, PNG (`AndroidBitmap_compress`) | `libjnigraphics.so` opened at run time; on API 28 and 29 the Go backend serves; AVIF is left to the Go backend |
| `glycin` | Linux | what the installed loaders list | JPEG, PNG where a loader creates them | `libglycin-2` opened at run time, loaders from `XDG_DATA_DIRS`; loaders decode at full size, shrunk in Go |
| `webcodecs` | browsers | what `ImageDecoder.isTypeSupported` accepts | JPEG, PNG (`convertToBlob`) | an `OffscreenCanvas` scales and reads back the frame |
| `go` | all | JPEG, PNG (an APNG's default image), GIF, WebP, BMP; AVIF and HEIC where a video decoder opens | JPEG, PNG | AVIF and HEIC through `image/avif` and `image/heif`, on the decoder the video selection picks (hardware, OS software, Go); `BackendInfo.Hardware` and `Device` are that decoder's |

`MEDIACODEC_IMAGE_BACKENDS` restricts and orders them (`go` uses Go's
decoders only).

The conformance tests in `picture` run each case against every backend
of the machine on its own: sizes, EXIF orientations 1 to 8, scaling,
limits, premultiplied alpha, encode round trips by PSNR and malformed
input, with ffmpeg writing the WebP and AVIF inputs and as the reference
decoder. `scripts/glycin_test.sh` runs them with glycin from nixpkgs and
`scripts/browser_test.sh ./picture` in Chrome.

## Video frames

`github.com/crychic-dev/mediacodec/videoframe` decodes one still frame of
a video file, the picture a chat client shows before the video is played:

```go
f, b, err := videoframe.ExtractFrame(ctx, "clip.mov", videoframe.Options{MaxEdge: 640})
// f.Image: *image.RGBA, upright, longer side at most 640
// f.Width, f.Height: the display size, upright; f.Duration: the length (0 when unknown)
// b: videoframe.BackendInfo{Name: "gstreamer", Device: "avdec_h264"}
```

The frame is the keyframe at or before a tenth of the length (the first
one when the length is unknown), which skips the black or faded first
frames many recordings start with. The platform's media stack goes first
and reads whatever the system reads; the Go demuxers and the codec chain
of this module follow:

| Backend | Platform | Reads |
| --- | --- | --- |
| `avfoundation` | macOS, iOS | what AVFoundation plays (`AVAssetImageGenerator`, which turns and scales the picture) |
| `mediaextractor` | Android | what the NDK `AMediaExtractor` demuxes, decoded by the codec chain (MediaCodec hardware, then its software codecs, then Go) |
| `mediafoundation` | Windows | what the Media Foundation source reader opens (MP4, MOV; WebM and MKV with Microsoft's extensions) |
| `gstreamer` | Linux | what the installed GStreamer plugins read (`decodebin`, `videoflip` turns the picture) |
| `mediacodec` | everywhere | MP4 and MOV with H.264, HEVC or AV1, WebM and Matroska with VP8, VP9, AV1, H.264 or HEVC, decoded by the codec chain |

- The `mediacodec` backend turns and mirrors the picture by the MP4
  track header (`mp4.VideoTrack.Orientation`); Matroska has none.
  `BackendInfo.Hardware` and `Device` name the decoder that took the
  keyframe (`vaapi: ...`, `govpx`); GStreamer reports the decoder
  `decodebin` picked and whether its class says Hardware, the other
  stacks report no hardware because they do not tell.
- `MaxEdge` scales by averaging the source pixels each output pixel
  covers, after the turn. AVFoundation scales itself.
- Any failure moves on to the next backend unless `ctx` is done. When none
  succeeds, the error lists every backend's failure and matches
  `ErrNoVideo` (no decodable video) or `ErrTooLarge` when a backend failed
  for that reason.
  `MEDIACODEC_FRAME_BACKENDS` restricts and orders the backends.
- Files are untrusted input. `MaxPixels` (8192x8192) bounds the picture
  size the container and then the keyframe's bitstream declare (SPS, AV1
  sequence header, VP8 and VP9 frame header) before a decoder or image is
  allocated, and the image the stacks return before it is copied. The MP4
  and WebM demuxers apply their own limits (`mp4.MaxSamples`,
  `mp4.MaxTracks`, `webm.MaxFrames`).
- In a browser (`GOOS=js`) only the `mediacodec` backend exists, and it
  needs a file system the program can open; WebCodecs has no demuxer and
  an `HTMLVideoElement` is not reachable without the DOM.

The tests make MP4, MOV, WebM and MKV files with ffmpeg (H.264, HEVC, AV1,
VP8, VP9; turned and mirrored MP4 files too) and compare the frame of
every backend with ffmpeg's frame at the same time by PSNR, scaled frames
with ffmpeg's area scaling, and hand every backend truncated and
corrupted files.

## Environment variables

| Variable | Effect |
| --- | --- |
| `MEDIACODEC_BACKENDS` | Restricts and orders the video backends, as a comma-separated list of the names `Probe` reports: `vaapi` bypasses Intel VPL to exercise VA-API on the same GPU, `vpl,nvidia` prefers the integrated Intel GPU on a machine that also has an NVIDIA card, `govpx` uses the Go VP8/VP9 codec alone, `dav1d` the Go AV1 decoder. The order applies within each selection pass. Unknown names are ignored |
| `MEDIACODEC_AUDIO_BACKENDS` | The same for the backends of `audiocodec` (on Linux `libopus`, `libavcodec`, `fdk-aac`; everywhere `gopus`): `libopus,fdk-aac` decodes AAC with the FDK library, `gopus` uses the Go Opus codec alone |
| `MEDIACODEC_IMAGE_BACKENDS` | The same for the backends of `picture` (`imageio`, `wic`, `aimagedecoder`, `glycin`, `webcodecs`, `go`) |
| `MEDIACODEC_FRAME_BACKENDS` | The same for `videoframe.ExtractFrame`: `avfoundation`, `mediaextractor`, `mediafoundation`, `gstreamer` and `mediacodec` (the Go demuxers with the codec chain); `mediacodec` alone skips the platform's media stack |
| `MEDIACODEC_VAAPI_DEVICE` | Render node path for VA-API on multi-GPU machines (default: the first one libva can initialise) |
| `MEDIACODEC_VPL_DEVICE` | Render node path for Intel VPL (default: the first Intel render node) |
| `MEDIACODEC_NVIDIA_DEVICE` | CUDA device ordinal for NVDEC / NVENC |
