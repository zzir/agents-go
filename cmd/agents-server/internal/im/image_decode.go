package im

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"

	"github.com/zzir/agents-go/cmd/agents-server/internal/attachments"
	"github.com/zzir/agents-go/cmd/agents-server/internal/imlimits"
)

// Decode only the formats we explicitly support. Never pass through the
// original bytes, even for small screenshots: they can contain metadata.
func normalizeImage(data []byte, mime string) ([]byte, string, string) {
	var cfg image.Config
	var err error
	var orientation int
	switch mime {
	case "image/jpeg":
		cfg, err = jpeg.DecodeConfig(bytes.NewReader(data))
		orientation = jpegOrientation(data)
	case "image/png":
		cfg, err = png.DecodeConfig(bytes.NewReader(data))
		orientation = pngOrientation(data)
	default:
		return nil, "", "unsupported"
	}
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || orientation == 0 {
		return nil, "", "unsupported"
	}
	if max(cfg.Width, cfg.Height) > attachments.MaxSidePx || cfg.Width*cfg.Height > 12_000_000 {
		return nil, "", "oversized"
	}
	var src image.Image
	if mime == "image/png" {
		src, err = png.Decode(bytes.NewReader(data))
	} else {
		src, err = jpeg.Decode(bytes.NewReader(data))
	}
	if err != nil {
		return nil, "", "unsupported"
	}
	pic := renderImage(src, orientation)
	var buf bytes.Buffer
	if mime == "image/png" {
		if err := png.Encode(&buf, pic); err != nil {
			return nil, "", "unsupported"
		}
		if buf.Len() <= imlimits.MaxImageBytes {
			return buf.Bytes(), mime, ""
		}
		buf.Reset()
	}
	if err := jpeg.Encode(&buf, pic, &jpeg.Options{Quality: 90}); err != nil || buf.Len() > imlimits.MaxImageBytes {
		return nil, "", "oversized"
	}
	return buf.Bytes(), "image/jpeg", ""
}

// Average each source rectangle onto a white background. This removes
// hidden transparent pixels and bounds output memory even for rotated photos.
func renderImage(src image.Image, orientation int) *image.RGBA {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	width, height := w, h
	if side := max(w, h); side > attachments.DownscalePx {
		width = max(1, w*attachments.DownscalePx/side)
		height = max(1, h*attachments.DownscalePx/side)
	}
	size := image.Pt(width, height)
	if orientation >= 5 {
		size.X, size.Y = size.Y, size.X
	}
	dst := image.NewRGBA(image.Rectangle{Max: size})
	for y := range height {
		for x := range width {
			var red, green, blue, n uint32
			for sy := y * h / height; sy < (y+1)*h/height; sy++ {
				for sx := x * w / width; sx < (x+1)*w/width; sx++ {
					r, g, b, a := src.At(sx, sy).RGBA()
					red += r + (65535 - a)
					green += g + (65535 - a)
					blue += b + (65535 - a)
					n++
				}
			}
			dx, dy := x, y
			switch orientation {
			case 2, 3, 7, 8:
				dx = width - 1 - x
			}
			switch orientation {
			case 3, 4, 6, 7:
				dy = height - 1 - y
			}
			if orientation >= 5 {
				dx, dy = dy, dx
			}
			dst.SetRGBA(dx, dy, color.RGBA{uint8(red / n >> 8), uint8(green / n >> 8), uint8(blue / n >> 8), 255})
		}
	}
	return dst
}

// Read just the orientation entry in the first TIFF directory. Ignore
// malformed EXIF and never follow nested offsets or embedded thumbnails.
func tiffOrientation(b []byte) int {
	if len(b) < 8 {
		return 1
	}
	var order binary.ByteOrder
	switch string(b[:4]) {
	case "II*\x00":
		order = binary.LittleEndian
	case "MM\x00*":
		order = binary.BigEndian
	default:
		return 1
	}
	offset := order.Uint32(b[4:])
	if offset < 8 || offset > uint32(len(b)-2) {
		return 1
	}
	b = b[offset:]
	count := order.Uint16(b)
	b = b[2:]
	for count > 0 && len(b) >= 12 {
		if order.Uint16(b) == 0x112 && order.Uint16(b[2:]) == 3 && order.Uint32(b[4:]) == 1 {
			if n := order.Uint16(b[8:]); n >= 1 && n <= 8 {
				return int(n)
			}
			return 1
		}
		count--
		b = b[12:]
	}
	return 1
}

func jpegOrientation(b []byte) int {
	if len(b) < 2 {
		return 1
	}
	b = b[2:]
	for len(b) >= 4 && b[0] == 0xff && b[1] != 0xda && b[1] != 0xd9 {
		if b[1] == 0xff {
			b = b[1:]
			continue
		}
		n := int(binary.BigEndian.Uint16(b[2:])) + 2
		if n < 4 || n > len(b) {
			break
		}
		if b[1] == 0xe1 && bytes.HasPrefix(b[4:n], []byte("Exif\x00\x00")) {
			return tiffOrientation(b[10:n])
		}
		b = b[n:]
	}
	return 1
}

// Zero denotes a malformed container or an animated PNG.
func pngOrientation(b []byte) int {
	if len(b) < 8 {
		return 0
	}
	b = b[8:]
	orientation := 1
	for len(b) >= 12 {
		n := binary.BigEndian.Uint32(b)
		if n > uint32(len(b)-12) {
			return 0
		}
		switch string(b[4:8]) {
		case "acTL", "fcTL", "fdAT":
			return 0
		case "eXIf":
			orientation = tiffOrientation(b[8 : 8+n])
		case "IEND":
			return orientation
		}
		b = b[12+n:]
	}
	return 0
}
