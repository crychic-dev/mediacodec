package core

import (
	"bytes"
	"encoding/binary"
	"strings"
)

// The canonical media types of the formats this package sniffs.
const (
	JPEG = "image/jpeg"
	PNG  = "image/png"
	APNG = "image/apng"
	GIF  = "image/gif"
	WebP = "image/webp"
	BMP  = "image/bmp"
	AVIF = "image/avif"
	HEIC = "image/heic"
	HEIF = "image/heif"
)

// aliases maps other names in use to the canonical media types.
var aliases = map[string]string{
	"image/jpg":              JPEG,
	"image/pjpeg":            JPEG,
	"image/x-png":            PNG,
	"image/vnd.mozilla.apng": APNG,
	"image/x-ms-bmp":         BMP,
	"image/x-bmp":            BMP,
	"image/heic-sequence":    HEIC,
	"image/heif-sequence":    HEIF,
	"image/avif-sequence":    AVIF,
}

// Canonical returns mime lowercased, without parameters and with its
// alias resolved.
func Canonical(mime string) string {
	mime, _, _ = strings.Cut(mime, ";")
	mime = strings.ToLower(strings.TrimSpace(mime))
	if c, ok := aliases[mime]; ok {
		return c
	}
	return mime
}

// Readers returns the media types a backend may list for decoding mime:
// mime itself, and the format it is a case of. Any PNG decoder reads an
// APNG's default image, and HEIC is HEIF with HEVC pictures, which
// platforms list under either name.
func Readers(mime string) []string {
	switch mime {
	case APNG:
		return []string{APNG, PNG}
	case HEIC:
		return []string{HEIC, HEIF}
	case HEIF:
		return []string{HEIF, HEIC}
	}
	return []string{mime}
}

// Sniff returns the canonical media type of the picture whose first
// bytes are b, or "" for a format it does not know.
func Sniff(b []byte) string {
	switch {
	case bytes.HasPrefix(b, []byte("\xff\xd8\xff")):
		return JPEG
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		if animatedPNG(b[8:]) {
			return APNG
		}
		return PNG
	case bytes.HasPrefix(b, []byte("GIF87a")), bytes.HasPrefix(b, []byte("GIF89a")):
		return GIF
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return WebP
	case bytes.HasPrefix(b, []byte("BM")) && len(b) >= 18:
		return BMP
	case len(b) >= 12 && string(b[4:8]) == "ftyp":
		return isobmff(b)
	}
	return ""
}

// animatedPNG reports whether an acTL chunk comes before the first IDAT
// in the chunks b starts with.
func animatedPNG(b []byte) bool {
	for len(b) >= 8 {
		n := uint64(binary.BigEndian.Uint32(b))
		switch string(b[4:8]) {
		case "acTL":
			return true
		case "IDAT":
			return false
		}
		if n+12 > uint64(len(b)) {
			return false
		}
		b = b[n+12:]
	}
	return false
}

// isobmff classifies a HEIF file by its major and compatible brands.
func isobmff(b []byte) string {
	size := min(uint64(binary.BigEndian.Uint32(b)), uint64(len(b)))
	brands := []string{string(b[8:12])}
	for i := uint64(16); i+4 <= size; i += 4 {
		brands = append(brands, string(b[i:i+4]))
	}
	switch brands[0] {
	case "avif", "avis":
		return AVIF
	case "heic", "heix", "hevc", "hevx", "heim", "heis", "hevm", "hevs":
		return HEIC
	case "mif1", "msf1", "miaf":
		for _, c := range brands[1:] {
			switch c {
			case "avif", "avis":
				return AVIF
			case "heic", "heix", "hevc", "hevx":
				return HEIC
			}
		}
		return HEIF
	}
	return ""
}
