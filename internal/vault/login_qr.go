package vault

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"unicode/utf8"
)

const (
	minQRWidth = 29
	maxQRWidth = 256
)

var errInvalidQR = errors.New("vault: invalid QR output")

// renderQR converts tdl's two-rows-per-character terminal QR into a PNG. The
// source bitmap already contains the quiet zone; width is square.
func renderQR(lines []string) ([]byte, error) {
	if len(lines) == 0 {
		return nil, errInvalidQR
	}
	width := utf8.RuneCountInString(lines[0])
	if width < minQRWidth || width > maxQRWidth || len(lines) != (width+1)/2 {
		return nil, errInvalidQR
	}
	img := image.NewGray(image.Rect(0, 0, width, width))
	for i := range img.Pix {
		img.Pix[i] = 0xff
	}
	for y := 0; y < width; y++ {
		runes := []rune(lines[y/2])
		for x := 0; x < width; x++ {
			dark := false
			if x < len(runes) {
				switch runes[x] {
				case '█':
					dark = true
				case '▀':
					dark = y%2 == 0
				case '▄':
					dark = y%2 == 1
				case ' ':
				default:
					return nil, errInvalidQR
				}
			}
			if dark {
				img.Pix[y*img.Stride+x] = 0
			}
		}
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
