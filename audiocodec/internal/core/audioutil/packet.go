package audioutil

import (
	"fmt"

	"github.com/crychic-dev/mediacodec/audiocodec/internal/core/codec"
)

// MaxPacketBytes bounds the audio packets the decoders take. No AAC access
// unit (6144 bits a channel) or Opus packet (at most 120 ms of 1275-byte
// frames) comes near it, and it keeps sizes within the 32-bit fields of
// the codec libraries.
const MaxPacketBytes = 1 << 20

// CheckPacket refuses an empty packet and one larger than MaxPacketBytes.
func CheckPacket(data []byte) error {
	switch {
	case len(data) == 0:
		return fmt.Errorf("audiocodec: empty audio packet: %w", codec.ErrInvalidData)
	case len(data) > MaxPacketBytes:
		return fmt.Errorf("audiocodec: an audio packet of %d bytes is larger than %d: %w", len(data), MaxPacketBytes, codec.ErrInvalidData)
	}
	return nil
}

// opusStep is the shortest Opus frame, 2.5 ms at 48 kHz; concealment and
// FEC decoding produce whole multiples of it.
const opusStep = 120

// CheckLost refuses the arguments of an Opus decoder's SendLost that the
// codec cannot serve: a length that is no positive multiple of 2.5 ms or
// longer than the longest packet, and a next packet that CheckPacket
// refuses.
func CheckLost(samples, maxSamples int, next []byte) error {
	if samples <= 0 || samples%opusStep != 0 || samples > maxSamples {
		return fmt.Errorf("audiocodec: %d lost samples are not a multiple of %d up to %d: %w", samples, opusStep, maxSamples, codec.ErrInvalidData)
	}
	if next != nil {
		return CheckPacket(next)
	}
	return nil
}
