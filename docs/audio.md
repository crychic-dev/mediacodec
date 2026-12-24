# Audio

Package `audiocodec`: AAC and Opus decode and encode; MP3, FLAC, Vorbis and PCM decode. Packets in, interleaved PCM out. API: [pkg.go.dev](https://pkg.go.dev/github.com/crychic-dev/mediacodec/audiocodec). Selection works as for video ([selection](selection.md)) without a hardware pass.

## Model

- Same `Send`/`Receive`/`Flush` loop as video. Frames are plain Go memory and need no release.
- `Packet` and `Format` have the fields of `mediaformat.Packet` and `mediaformat.AudioFormat`, so a plain conversion moves them between a container and a codec.
- Encoders take mono or stereo. Opus takes 48 kHz only. The library does not resample.
- Channel order is WAV order, up to 5.1.

## Timing

- A decoder gives each frame its packet's PTS and returns every coded sample.
- Encoder timestamps count samples by default.
- Encoders start `Format.Delay` samples early, so a stream starting at 0 begins at `-Delay`; the last packet is padded. The MP4, WebM and Ogg writers record both, and players trim them.
- Backends that report no delay have it measured on the first encoder per configuration.
- After a seek, `Flush` the decoder and drop samples before the target.

## Decode-only codecs

| Codec | `Format.Config` | After `Flush` |
| --- | --- | --- |
| MP3 | none | Frames whose main data begins in frames not sent decode to silence; the readers seek two frames and the bit reservoir early |
| FLAC | `fLaC` and the STREAMINFO block; optional when frame headers give the sample size | Every frame decodes on its own |
| Vorbis | The three headers in Xiph lacing | The first packet decodes to no samples (an empty frame); the readers seek one long block early |
| PCM (`pcm_u8`, `pcm_s16le`, `pcm_s24le`, `pcm_s32le`, `pcm_f32le`) | none | No state |

- MP3 `Format.Delay` comes from the LAME tag: encoder delay plus the 529-sample decoder delay. Packet durations trim the padding, so playback is gapless.
- 8 and 16-bit samples decode exactly. FLAC of more than 16 bits, Vorbis and MP3 are converted from float.
- The Go decoders agree with ffmpeg: FLAC and PCM sample for sample, MP3 at 97 to 100 dB, Vorbis at 104 to 106 dB (16-bit output, `TestDecodeFormats`).

## Opus controls

A backend that cannot apply a requested control declines.

| Backend | Application | Signal | FEC | DTX | Packet loss | Complexity |
| --- | :-: | :-: | :-: | :-: | :-: | :-: |
| libopus, gopus | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| WebCodecs, Chrome | ✓ | ✓ | ✓ | — | ✓ | ✓ |
| WebCodecs, Firefox | — | — | ✓ | — | ✓ | ✓ |
| WebCodecs, Safari | — | — | — | — | — | — |
| MediaCodec | — | — | — | — | — | 1–10 |
| AudioToolbox | — | — | — | — | — | — |

## Loss recovery

`WithLossRecovery` enables `SendLost`: pass the next packet for FEC, or nil for concealment. Only libopus and gopus support it; every other backend declines.

## Backend limits

- **Linux**: Opus needs `libopus.so.0`. AAC decode uses libavcodec (FFmpeg 4 to 8) or libfdk-aac; AAC encode uses libfdk-aac. `fdk-aac-free` decodes AAC-LC only. Build tag `mediacodec_nolibav` drops libavcodec ([build](build.md)).
- **AudioToolbox**: HE-AAC with implicit signalling (ADTS) decodes as the AAC-LC core at half rate.
- **Media Foundation**: AAC encode at 44.1 or 48 kHz and 96, 128, 160 or 192 kbit/s only. No Opus encoder.
- **MediaCodec**: AAC encode at the standard AAC sample rates.
- **WebCodecs**: Firefox has no AAC encoder and fails HE-AAC streams. Safari's Opus encoder is tuned for speech. Chrome may encode at its default when a bitrate is not offered. Chrome's FLAC output is float, 75 dB from exact. Vorbis is declined: Chrome drops samples at the start of a stream.
- **MP3, FLAC on AudioToolbox and Media Foundation; MP3, FLAC, Vorbis on MediaCodec**: compiled only. The FLAC configuration form AudioToolbox and Media Foundation take, and MediaCodec cutting the 529-sample MP3 decoder delay, follow the platforms' documentation and sources and are not checked on a device.
- **Go decoders**: `gomp3` treats 36 lines of a mixed block as long at every rate, where 8 kHz streams have 72. No test stream has intensity stereo, so that path of `gomp3` is unchecked.

## AAC

The library contains no AAC codec. AAC runs on the codec the OS ships, or on a library already installed on Linux. MP3, FLAC and Vorbis decoders are compiled in ([go-fallbacks](go-fallbacks.md)).
