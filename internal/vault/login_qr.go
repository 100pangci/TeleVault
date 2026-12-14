package vault

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"strings"
	"unicode/utf8"
)

const (
	minQRWidth = 29
	maxQRWidth = 185 // version 40 (177 modules), plus 4 modules on each side
)

var errInvalidQR = errors.New("vault: invalid QR output")

// renderQR converts tdl's two-rows-per-character terminal QR into a PNG.
// tdl v0.20.4 app/login/qr.go uses skip2/go-qrcode.ToSmallString(false):
// filled terminal cells are LIGHT modules (including the quiet zone).
// The final odd row uses only its upper half. Also accept the opposite
// terminal polarity, but always render a dark-on-white bitmap.
func renderQR(lines []string) ([]byte, error) {
	if len(lines) == 0 {
		return nil, errInvalidQR
	}
	width := utf8.RuneCountInString(lines[0])
	if width < minQRWidth || width > maxQRWidth || (width-minQRWidth)%4 != 0 || len(lines) != (width+1)/2 {
		return nil, errInvalidQR
	}
	var lightBlocks bool
	switch lines[0] {
	case strings.Repeat("█", width):
		lightBlocks = true
	case strings.Repeat(" ", width):
	default:
		return nil, errInvalidQR
	}
	img := image.NewGray(image.Rect(0, 0, width, width))
	for i := range img.Pix {
		img.Pix[i] = 0xff
	}
	hasDark := false
	for y := 0; y < width; y++ {
		runes := []rune(lines[y/2])
		if len(runes) != width {
			return nil, errInvalidQR
		}
		for x := 0; x < width; x++ {
			var filled bool
			switch runes[x] {
			case '█':
				filled = true
			case '▀':
				filled = y%2 == 0
			case '▄':
				filled = y%2 == 1
			case ' ':
			default:
				return nil, errInvalidQR
			}
			if filled != lightBlocks {
				// QR requires a four-module light quiet zone on all sides.
				if x < 4 || y < 4 || x >= width-4 || y >= width-4 {
					return nil, errInvalidQR
				}
				hasDark = true
				img.Pix[y*img.Stride+x] = 0
			}
		}
	}
	if !hasDark {
		return nil, errInvalidQR
	}
	scale := 8
	for scale > 1 && width*scale > 1024 {
		scale--
	}
	if scale > 1 {
		scaled := image.NewGray(image.Rect(0, 0, width*scale, width*scale))
		for y := 0; y < width*scale; y++ {
			for x := 0; x < width*scale; x++ {
				scaled.Pix[y*scaled.Stride+x] = img.Pix[(y/scale)*img.Stride+x/scale]
			}
		}
		img = scaled
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
