package gocodec

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/gif"
	"time"

	"github.com/crychic-dev/mediacodec/picture/internal/core"
)

// indexGIF finds the frames of a GIF file. Each frame decodes with
// image/gif from a GIF of its own: the global colour table, the frame's
// graphic control extension, and the frame moved to the origin of a
// logical screen of its size, so that a frame reaching past the screen
// decodes and is clipped when drawn, as browsers do.
func indexGIF(data []byte) (*sequence, error) {
	if len(data) < 13 || !(bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a"))) {
		return nil, fmt.Errorf("gif: not a GIF file: %w", image.ErrFormat)
	}
	s := &sequence{w: int(binary.LittleEndian.Uint16(data[6:])), h: int(binary.LittleEndian.Uint16(data[8:])), loops: 1}
	flags := data[10]
	pos := 13
	if flags&0x80 != 0 {
		pos += 3 << (flags&7 + 1)
	}
	if pos > len(data) {
		return s, nil
	}
	screen := data[:pos]
	var gce []byte
	for pos < len(data) {
		switch data[pos] {
		case 0x21: // extension
			if pos+2 > len(data) {
				return s, nil
			}
			end, err := skipBlocks(data, pos+2)
			if err != nil {
				return s, nil
			}
			switch body := data[pos+2 : end]; data[pos+1] {
			case 0xf9: // graphic control
				if len(body) >= 6 && body[0] >= 4 {
					gce = data[pos:end]
				}
			case 0xff: // application
				// NETSCAPE2.0 (or ANIMEXTS1.0) holds the number of times
				// the animation repeats after the first play, 0 forever.
				if len(body) >= 16 && body[0] == 11 && (string(body[1:12]) == "NETSCAPE2.0" || string(body[1:12]) == "ANIMEXTS1.0") && body[12] >= 3 && body[13] == 1 {
					if n := int(binary.LittleEndian.Uint16(body[14:])); n == 0 {
						s.loops = 0
					} else {
						s.loops = n + 1
					}
				}
			}
			pos = end
		case 0x2c: // image
			if pos+10 > len(data) {
				return s, nil
			}
			desc := data[pos : pos+10]
			start := pos + 10
			if desc[9]&0x80 != 0 {
				start += 3 << (desc[9]&7 + 1)
			}
			// The LZW minimum code size comes before the data blocks.
			if start+1 > len(data) {
				return s, nil
			}
			end, err := skipBlocks(data, start+1)
			if err != nil {
				return s, nil
			}
			s.frames = append(s.frames, gifFrame(screen, gce, desc, data[pos+10:end]))
			gce = nil
			pos = end
		default: // the trailer, or something no decoder reads past
			s.complete = true
			return s, nil
		}
	}
	return s, nil
}

// skipBlocks returns the end of the data sub-blocks that start at pos.
func skipBlocks(data []byte, pos int) (int, error) {
	for {
		if pos >= len(data) {
			return 0, errTruncated
		}
		n := int(data[pos])
		pos += 1 + n
		if n == 0 {
			return pos, nil
		}
	}
}

func gifFrame(screen, gce, desc, rest []byte) frame {
	f := frame{
		at:   image.Pt(int(binary.LittleEndian.Uint16(desc[1:])), int(binary.LittleEndian.Uint16(desc[3:]))),
		w:    int(binary.LittleEndian.Uint16(desc[5:])),
		h:    int(binary.LittleEndian.Uint16(desc[7:])),
		over: true,
	}
	if gce != nil {
		f.delay = time.Duration(binary.LittleEndian.Uint16(gce[4:])) * 10 * time.Millisecond
		switch (gce[3] >> 2) & 7 {
		case 2:
			f.dispose = core.DisposeBackground
		case 3:
			f.dispose = core.DisposePrevious
		}
	}
	f.decode = func() (image.Image, error) {
		if f.w == 0 || f.h == 0 {
			return image.NewRGBA(image.Rectangle{}), nil
		}
		b := make([]byte, 0, len(screen)+len(gce)+len(desc)+len(rest)+1)
		b = append(b, "GIF89a"...)
		b = binary.LittleEndian.AppendUint16(b, uint16(f.w))
		b = binary.LittleEndian.AppendUint16(b, uint16(f.h))
		b = append(b, screen[10:]...)
		b = append(b, gce...)
		b = append(b, 0x2c, 0, 0, 0, 0)
		b = append(b, desc[5:]...)
		b = append(b, rest...)
		b = append(b, 0x3b)
		return gif.Decode(bytes.NewReader(b))
	}
	return f
}
