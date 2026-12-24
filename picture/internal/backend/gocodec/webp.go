package gocodec

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"time"

	"golang.org/x/image/webp"

	"github.com/crychic-dev/mediacodec/picture/internal/core"
)

// indexWebP finds the frames of an animated WebP file, or the one
// picture of a still one. Each frame decodes with golang.org/x/image/webp
// from a WebP file of its own holding the frame's bitstream.
func indexWebP(data []byte) (*sequence, error) {
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return nil, fmt.Errorf("webp: not a WebP file: %w", image.ErrFormat)
	}
	end := min(len(data), 8+int(binary.LittleEndian.Uint32(data[4:])))
	const animationBit = 1 << 1
	if len(data) < 30 || string(data[12:16]) != "VP8X" || data[20]&animationBit == 0 {
		cfg, err := webp.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		return &sequence{w: cfg.Width, h: cfg.Height, loops: 1, complete: true, frames: []frame{{
			w: cfg.Width, h: cfg.Height,
			decode: func() (image.Image, error) { return webp.Decode(bytes.NewReader(data)) },
		}}}, nil
	}
	s := &sequence{w: 1 + int(le24(data[24:])), h: 1 + int(le24(data[27:])), loops: 1}
	for pos := 12; ; {
		if pos == end {
			s.complete = true
			return s, nil
		}
		if pos+8 > end {
			return s, nil
		}
		n := int(binary.LittleEndian.Uint32(data[pos+4:]))
		if n < 0 || pos+8+n > end {
			return s, nil
		}
		typ, body := string(data[pos:pos+4]), data[pos+8:pos+8+n]
		pos += 8 + n + n&1
		pos = min(pos, end)
		switch typ {
		case "ANIM":
			if len(body) >= 6 {
				s.loops = int(binary.LittleEndian.Uint16(body[4:]))
			}
		case "ANMF":
			f, err := webpFrame(body, s.w, s.h)
			if err != nil {
				return nil, err
			}
			s.frames = append(s.frames, f)
		}
	}
}

func le24(b []byte) uint32 { return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 }

// webpFrame reads an ANMF chunk of a w x h canvas.
func webpFrame(b []byte, w, h int) (frame, error) {
	if len(b) < 16 {
		return frame{}, fmt.Errorf("webp: ANMF chunk of %d bytes: %w", len(b), image.ErrFormat)
	}
	f := frame{
		at:    image.Pt(2*int(le24(b)), 2*int(le24(b[3:]))),
		w:     1 + int(le24(b[6:])),
		h:     1 + int(le24(b[9:])),
		delay: time.Duration(le24(b[12:])) * time.Millisecond,
		over:  b[15]&2 == 0,
	}
	if b[15]&1 != 0 {
		f.dispose = core.DisposeBackground
	}
	if r := (image.Rectangle{Min: f.at, Max: f.at.Add(image.Pt(f.w, f.h))}); !r.In(image.Rect(0, 0, w, h)) {
		return frame{}, fmt.Errorf("webp: frame %v outside the %dx%d canvas: %w", r, w, h, image.ErrFormat)
	}
	// The frame's chunks: an optional ALPH, then VP8 or VP8L.
	var alph, bitstream []byte
	var lossless bool
	for p := b[16:]; len(p) >= 8; {
		n := int(binary.LittleEndian.Uint32(p[4:]))
		if n < 0 || 8+n > len(p) {
			break
		}
		switch string(p[:4]) {
		case "ALPH":
			alph = p[8 : 8+n]
		case "VP8 ":
			bitstream = p[8 : 8+n]
		case "VP8L":
			bitstream, lossless = p[8:8+n], true
		}
		p = p[min(len(p), 8+n+n&1):]
	}
	f.decode = func() (image.Image, error) {
		if bitstream == nil {
			return nil, fmt.Errorf("webp: frame without a bitstream: %w", image.ErrFormat)
		}
		var body []byte
		body = append(body, "WEBP"...)
		switch {
		case lossless:
			body = append(body, riffChunk("VP8L", bitstream)...)
		case alph != nil:
			const alphaBit = 1 << 4
			vp8x := []byte{alphaBit, 0, 0, 0}
			vp8x = append(vp8x, byte(f.w-1), byte((f.w-1)>>8), byte((f.w-1)>>16), byte(f.h-1), byte((f.h-1)>>8), byte((f.h-1)>>16))
			body = append(body, riffChunk("VP8X", vp8x)...)
			body = append(body, riffChunk("ALPH", alph)...)
			body = append(body, riffChunk("VP8 ", bitstream)...)
		default:
			body = append(body, riffChunk("VP8 ", bitstream)...)
		}
		return webp.Decode(bytes.NewReader(riffChunk("RIFF", body)))
	}
	return f, nil
}

// riffChunk returns a RIFF chunk holding data, padded to an even size.
func riffChunk(typ string, data []byte) []byte {
	out := append([]byte(typ), 0, 0, 0, 0)
	binary.LittleEndian.PutUint32(out[4:], uint32(len(data)))
	out = append(out, data...)
	if len(data)&1 != 0 {
		out = append(out, 0)
	}
	return out
}
