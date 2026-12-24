package gocodec

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"image"
	"image/png"
	"time"

	"github.com/crychic-dev/mediacodec/picture/internal/core"
)

const pngSignature = "\x89PNG\r\n\x1a\n"

// indexPNG finds the frames of an APNG file, or the one picture of a
// PNG file. Each APNG frame decodes with image/png from a PNG of its
// own: the file's header with the frame's size, its palette and
// transparency, and the frame's data as IDAT chunks.
func indexPNG(data []byte) (*sequence, error) {
	if !bytes.HasPrefix(data, []byte(pngSignature)) || len(data) < 8+8+13 || string(data[12:16]) != "IHDR" {
		return nil, fmt.Errorf("png: not a PNG file: %w", image.ErrFormat)
	}
	ihdr := data[16:29]
	s := &sequence{w: int(binary.BigEndian.Uint32(ihdr)), h: int(binary.BigEndian.Uint32(ihdr[4:])), loops: 1}
	var (
		shared   [][]byte // PLTE and tRNS chunks, whole
		animated bool
		cur      *frame
		parts    [][]byte // the data of cur
		seenIDAT bool
	)
	finish := func() {
		if cur != nil {
			cur.decode = pngFrame(ihdr, shared, cur.w, cur.h, parts)
			s.frames = append(s.frames, *cur)
		}
		cur, parts = nil, nil
	}
	for pos := 8; ; {
		if pos+12 > len(data) {
			finish()
			return s, nil
		}
		n := int(binary.BigEndian.Uint32(data[pos:]))
		typ := string(data[pos+4 : pos+8])
		if n < 0 || pos+12+n > len(data) {
			finish()
			return s, nil
		}
		body := data[pos+8 : pos+8+n]
		pos += 12 + n
		switch typ {
		case "PLTE", "tRNS":
			if !seenIDAT {
				shared = append(shared, data[pos-12-n:pos])
			}
		case "acTL":
			if len(body) == 8 && !seenIDAT {
				animated = true
				s.loops = int(binary.BigEndian.Uint32(body[4:]))
			}
		case "fcTL":
			if !animated {
				continue
			}
			if len(body) != 26 {
				return nil, fmt.Errorf("png: fcTL chunk of %d bytes: %w", len(body), image.ErrFormat)
			}
			finish()
			f, err := apngFrame(body, s.w, s.h)
			if err != nil {
				return nil, err
			}
			cur = &f
		case "IDAT":
			seenIDAT = true
			if !animated {
				s.frames = []frame{{w: s.w, h: s.h, decode: func() (image.Image, error) {
					return png.Decode(bytes.NewReader(data))
				}}}
				s.complete = true
				return s, nil
			}
			// The default image is the first frame only when an fcTL
			// comes before it.
			if cur != nil {
				parts = append(parts, body)
			}
		case "fdAT":
			if cur != nil && len(body) > 4 {
				parts = append(parts, body[4:])
			}
		case "IEND":
			finish()
			s.complete = true
			return s, nil
		}
	}
}

// apngFrame reads an fcTL chunk of a w x h canvas.
func apngFrame(b []byte, w, h int) (frame, error) {
	f := frame{
		w:  int(binary.BigEndian.Uint32(b[4:])),
		h:  int(binary.BigEndian.Uint32(b[8:])),
		at: image.Pt(int(binary.BigEndian.Uint32(b[12:])), int(binary.BigEndian.Uint32(b[16:]))),
	}
	r := image.Rectangle{Min: f.at, Max: f.at.Add(image.Pt(f.w, f.h))}
	if f.w <= 0 || f.h <= 0 || f.at.X < 0 || f.at.Y < 0 || !r.In(image.Rect(0, 0, w, h)) {
		return frame{}, fmt.Errorf("png: frame %v outside the %dx%d canvas: %w", r, w, h, image.ErrFormat)
	}
	num, den := time.Duration(binary.BigEndian.Uint16(b[20:])), time.Duration(binary.BigEndian.Uint16(b[22:]))
	if den == 0 {
		den = 100
	}
	f.delay = num * time.Second / den
	switch b[24] {
	case 1:
		f.dispose = core.DisposeBackground
	case 2:
		f.dispose = core.DisposePrevious
	}
	f.over = b[25] == 1
	return f, nil
}

// pngFrame returns the decoder of a w x h APNG frame whose zlib stream
// is split over parts.
func pngFrame(ihdr []byte, shared [][]byte, w, h int, parts [][]byte) func() (image.Image, error) {
	return func() (image.Image, error) {
		hdr := bytes.Clone(ihdr)
		binary.BigEndian.PutUint32(hdr, uint32(w))
		binary.BigEndian.PutUint32(hdr[4:], uint32(h))
		b := append([]byte(pngSignature), chunk("IHDR", hdr)...)
		for _, c := range shared {
			b = append(b, c...)
		}
		for _, p := range parts {
			b = append(b, chunk("IDAT", p)...)
		}
		b = append(b, chunk("IEND", nil)...)
		return png.Decode(bytes.NewReader(b))
	}
}

func chunk(typ string, data []byte) []byte {
	out := binary.BigEndian.AppendUint32(make([]byte, 0, 12+len(data)), uint32(len(data)))
	out = append(out, typ...)
	out = append(out, data...)
	crc := crc32.Update(crc32.ChecksumIEEE([]byte(typ)), crc32.IEEETable, data)
	return binary.BigEndian.AppendUint32(out, crc)
}
