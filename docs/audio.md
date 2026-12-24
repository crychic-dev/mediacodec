# Audio

Package `audiocodec`: AAC and Opus, packets in, interleaved PCM out. API: [pkg.go.dev](https://pkg.go.dev/github.com/crychic-dev/mediacodec/audiocodec). Selection works as for video ([selection](selection.md)) without a hardware pass.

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
- **WebCodecs**: Firefox has no AAC encoder and fails HE-AAC streams. Safari's Opus encoder is tuned for speech. Chrome may encode at its default when a bitrate is not offered.

## AAC

The library contains no AAC codec. AAC runs on the codec the OS ships, or on a library already installed on Linux.
