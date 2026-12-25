// Package image provides image mask implementation.
//
//revive:disable:exported,var-naming
package image

import (
	stdimage "image"
	"image/color"

	"github.com/dh-kam/pdf-go/internal/domain/errors"
	"github.com/dh-kam/pdf-go/internal/domain/image"
)

// BitmapMask represents a bitmap image mask.
type BitmapMask struct {
	img      *stdimage.Gray
	inverted bool
}

// NewBitmapMask creates a new bitmap mask.
func NewBitmapMask(width, height int, inverted bool) *BitmapMask {
	return &BitmapMask{
		img:      stdimage.NewGray(stdimage.Rect(0, 0, width, height)),
		inverted: inverted,
	}
}

// NewBitmapMaskFromImage creates a bitmap mask from an existing image.
func NewBitmapMaskFromImage(img *stdimage.Gray, inverted bool) *BitmapMask {
	return &BitmapMask{
		img:      img,
		inverted: inverted,
	}
}

// Image returns the mask as an image.Image.
func (m *BitmapMask) Image() stdimage.Image {
	return m.img
}

// IsInverted returns true if the mask is inverted.
func (m *BitmapMask) IsInverted() bool {
	return m.inverted
}

// SetPixel sets a pixel in the mask.
func (m *BitmapMask) SetPixel(x, y int, value uint8) {
	m.img.SetGray(x, y, color.Gray{Y: value})
}

// GetPixel gets a pixel value from the mask.
func (m *BitmapMask) GetPixel(x, y int) uint8 {
	return m.img.GrayAt(x, y).Y
}

// ApplyMask applies the mask to an image.
func ApplyMask(img stdimage.Image, mask image.ImageMask) stdimage.Image {
	if mask == nil {
		return img
	}

	maskImg, ok := mask.Image().(*stdimage.Gray)
	if !ok {
		return img
	}

	bounds := img.Bounds()
	if bounds.Empty() {
		return img
	}
	maskBounds := maskImg.Bounds()
	if maskBounds.Empty() {
		return img
	}

	result := stdimage.NewRGBA(bounds)

	inverted := mask.IsInverted()
	maskW := maskBounds.Dx()
	maskH := maskBounds.Dy()
	imgW := bounds.Dx()
	imgH := bounds.Dy()

	// Precompute X mapping from image x -> mask x offset.
	maskX := make([]int, imgW)
	for dx := 0; dx < imgW; dx++ {
		maskX[dx] = dx * maskW / imgW
	}

	switch src := img.(type) {
	case *stdimage.RGBA:
		for dy := 0; dy < imgH; dy++ {
			my := dy * maskH / imgH
			maskRow := maskImg.Pix[my*maskImg.Stride:]
			srcRow := src.Pix[dy*src.Stride:]
			dstRow := result.Pix[dy*result.Stride:]
			for dx := 0; dx < imgW; dx++ {
				alpha := maskRow[maskX[dx]]
				if inverted {
					alpha = 255 - alpha
				}
				si := dx * 4
				alpha16 := uint32(alpha) * 257
				dstRow[si] = uint8(((uint32(srcRow[si]) * 257 * alpha16) / 65535) >> 8)
				dstRow[si+1] = uint8(((uint32(srcRow[si+1]) * 257 * alpha16) / 65535) >> 8)
				dstRow[si+2] = uint8(((uint32(srcRow[si+2]) * 257 * alpha16) / 65535) >> 8)
				dstRow[si+3] = uint8(((uint32(srcRow[si+3]) * 257 * alpha16) / 65535) >> 8)
			}
		}
		return result
	case *RGBImage:
		for dy := 0; dy < imgH; dy++ {
			my := dy * maskH / imgH
			maskRow := maskImg.Pix[my*maskImg.Stride:]
			srcRow := src.Pix[dy*src.Stride:]
			dstRow := result.Pix[dy*result.Stride:]
			for dx := 0; dx < imgW; dx++ {
				alpha := maskRow[maskX[dx]]
				if inverted {
					alpha = 255 - alpha
				}
				si := dx * 3
				di := dx * 4
				alpha16 := uint32(alpha) * 257
				dstRow[di] = uint8(((uint32(srcRow[si]) * 257 * alpha16) / 65535) >> 8)
				dstRow[di+1] = uint8(((uint32(srcRow[si+1]) * 257 * alpha16) / 65535) >> 8)
				dstRow[di+2] = uint8(((uint32(srcRow[si+2]) * 257 * alpha16) / 65535) >> 8)
				dstRow[di+3] = alpha
			}
		}
		return result
	case *stdimage.Gray:
		for dy := 0; dy < imgH; dy++ {
			my := dy * maskH / imgH
			maskRow := maskImg.Pix[my*maskImg.Stride:]
			srcRow := src.Pix[dy*src.Stride:]
			dstRow := result.Pix[dy*result.Stride:]
			for dx := 0; dx < imgW; dx++ {
				alpha := maskRow[maskX[dx]]
				if inverted {
					alpha = 255 - alpha
				}
				di := dx * 4
				alpha16 := uint32(alpha) * 257
				v := uint8(((uint32(srcRow[dx]) * 257 * alpha16) / 65535) >> 8)
				dstRow[di] = v
				dstRow[di+1] = v
				dstRow[di+2] = v
				dstRow[di+3] = alpha
			}
		}
		return result
	}

	for dy := 0; dy < imgH; dy++ {
		y := bounds.Min.Y + dy
		my := dy * maskH / imgH
		maskRow := maskImg.Pix[my*maskImg.Stride:]
		dstRow := result.Pix[dy*result.Stride:]
		for dx := 0; dx < imgW; dx++ {
			original := img.At(bounds.Min.X+dx, y)
			alpha := maskRow[maskX[dx]]
			if inverted {
				alpha = 255 - alpha
			}

			r, g, b, oa := original.RGBA()
			alpha16 := uint32(alpha) * 257
			di := dx * 4
			dstRow[di] = uint8(((r * alpha16) / 65535) >> 8)
			dstRow[di+1] = uint8(((g * alpha16) / 65535) >> 8)
			dstRow[di+2] = uint8(((b * alpha16) / 65535) >> 8)
			dstRow[di+3] = uint8(((oa * alpha16) / 65535) >> 8)
		}
	}

	return result
}

// ColorKeyMask represents a color key mask.
type ColorKeyMask struct {
	colorRange [][2]uint8 // [min, max] for each color component
	colorCount int        // Number of color components (1 for gray, 3 for RGB, 4 for CMYK)
}

// NewColorKeyMask creates a new color key mask.
func NewColorKeyMask(colorRange [][2]uint8, colorCount int) *ColorKeyMask {
	return &ColorKeyMask{
		colorRange: colorRange,
		colorCount: colorCount,
	}
}

// IsTransparent returns true if the given color is transparent (within the key range).
func (m *ColorKeyMask) IsTransparent(color []uint8) bool {
	if m == nil || m.colorCount <= 0 || m.colorCount > len(m.colorRange) || len(color) != m.colorCount {
		return false
	}

	for i := 0; i < m.colorCount; i++ {
		minVal := m.colorRange[i][0]
		maxVal := m.colorRange[i][1]
		if color[i] < minVal || color[i] > maxVal {
			return false
		}
	}

	return true
}

// ApplyColorKeyMask applies a color key mask to an image.
// Per ISO 32000-1 §8.9.6.4 and Poppler SplashOutputDev::imageSrc
// (SplashOutputDev.cc:3046-3065), masked-out pixels receive alpha=0 while
// retaining their original straight RGB samples in NRGBA so downstream
// interpolation/filtering matches Poppler's separate colorLine/alphaLine model.
func ApplyColorKeyMask(img stdimage.Image, mask *ColorKeyMask) (stdimage.Image, error) {
	if mask == nil {
		return img, nil
	}

	bounds := img.Bounds()
	result := stdimage.NewNRGBA(bounds)
	w := bounds.Dx()
	h := bounds.Dy()
	var compBuf [4]uint8

	switch src := img.(type) {
	case *stdimage.RGBA:
		for dy := 0; dy < h; dy++ {
			srcRow := src.Pix[dy*src.Stride:]
			dstRow := result.Pix[dy*result.Stride:]
			for dx := 0; dx < w; dx++ {
				i := dx * 4
				r, g, b, a := srcRow[i], srcRow[i+1], srcRow[i+2], srcRow[i+3]
				compBuf[0], compBuf[1], compBuf[2] = r, g, b
				if mask.IsTransparent(compBuf[:3]) {
					a = 0
				}
				dstRow[i] = r
				dstRow[i+1] = g
				dstRow[i+2] = b
				dstRow[i+3] = a
			}
		}
		return result, nil
	case *stdimage.NRGBA:
		for dy := 0; dy < h; dy++ {
			srcRow := src.Pix[dy*src.Stride:]
			dstRow := result.Pix[dy*result.Stride:]
			for dx := 0; dx < w; dx++ {
				i := dx * 4
				r, g, b, a := srcRow[i], srcRow[i+1], srcRow[i+2], srcRow[i+3]
				compBuf[0], compBuf[1], compBuf[2] = r, g, b
				if mask.IsTransparent(compBuf[:3]) {
					a = 0
				}
				dstRow[i] = r
				dstRow[i+1] = g
				dstRow[i+2] = b
				dstRow[i+3] = a
			}
		}
		return result, nil
	case *RGBImage:
		for dy := 0; dy < h; dy++ {
			srcRow := src.Pix[dy*src.Stride:]
			dstRow := result.Pix[dy*result.Stride:]
			for dx := 0; dx < w; dx++ {
				si := dx * 3
				di := dx * 4
				r, g, b := srcRow[si], srcRow[si+1], srcRow[si+2]
				compBuf[0], compBuf[1], compBuf[2] = r, g, b
				a := uint8(255)
				if mask.IsTransparent(compBuf[:3]) {
					a = 0
				}
				dstRow[di] = r
				dstRow[di+1] = g
				dstRow[di+2] = b
				dstRow[di+3] = a
			}
		}
		return result, nil
	case *stdimage.Gray:
		for dy := 0; dy < h; dy++ {
			srcRow := src.Pix[dy*src.Stride:]
			dstRow := result.Pix[dy*result.Stride:]
			for dx := 0; dx < w; dx++ {
				v := srcRow[dx]
				compBuf[0] = v
				a := uint8(255)
				if mask.IsTransparent(compBuf[:1]) {
					a = 0
				}
				di := dx * 4
				dstRow[di] = v
				dstRow[di+1] = v
				dstRow[di+2] = v
				dstRow[di+3] = a
			}
		}
		return result, nil
	}

	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		dstRow := result.Pix[(y-bounds.Min.Y)*result.Stride:]
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			pixel := img.At(x, y)

			var comps []uint8
			var outR, outG, outB, outA uint8
			switch p := pixel.(type) {
			case color.Gray:
				compBuf[0] = p.Y
				comps = compBuf[:1]
				outR, outG, outB, outA = p.Y, p.Y, p.Y, 255
			case color.RGBA:
				compBuf[0], compBuf[1], compBuf[2] = p.R, p.G, p.B
				comps = compBuf[:3]
				outR, outG, outB, outA = p.R, p.G, p.B, p.A
			case color.NRGBA:
				compBuf[0], compBuf[1], compBuf[2] = p.R, p.G, p.B
				comps = compBuf[:3]
				outR, outG, outB, outA = p.R, p.G, p.B, p.A
			case color.YCbCr:
				r, g, b := color.YCbCrToRGB(p.Y, p.Cb, p.Cr)
				compBuf[0], compBuf[1], compBuf[2] = r, g, b
				comps = compBuf[:3]
				outR, outG, outB, outA = r, g, b, 255
			default:
				result.Set(x, y, pixel)
				continue
			}

			di := (x - bounds.Min.X) * 4
			dstRow[di] = outR
			dstRow[di+1] = outG
			dstRow[di+2] = outB
			if mask.IsTransparent(comps) {
				dstRow[di+3] = 0
			} else {
				dstRow[di+3] = outA
			}
		}
	}

	return result, nil
}

// DecodeMaskData decodes mask data from a byte array.
func DecodeMaskData(data []byte, width, height, bitsPerComponent int, inverted bool) (image.ImageMask, error) {
	if bitsPerComponent != 1 {
		return nil, errors.Invalid("mask_bpc", nil)
	}
	if width <= 0 || height <= 0 {
		return nil, errors.Invalid("mask_dimensions", nil)
	}

	mask := stdimage.NewGray(stdimage.Rect(0, 0, width, height))

	// Decode 1-bit mask data directly into mask.Pix.
	bytesPerRow := (width + 7) / 8
	var bitVal [2]uint8
	var missingVal uint8
	if inverted {
		bitVal[0] = 0
		bitVal[1] = 255
		missingVal = 0
	} else {
		bitVal[0] = 255
		bitVal[1] = 0
		missingVal = 255
	}

	for y := 0; y < height; y++ {
		rowStart := y * bytesPerRow
		dstRow := mask.Pix[y*mask.Stride : y*mask.Stride+width]
		fullBytes := width >> 3
		for bx := 0; bx < fullBytes; bx++ {
			byteIdx := rowStart + bx
			dx := bx << 3
			if byteIdx < len(data) {
				b := data[byteIdx]
				dstRow[dx] = bitVal[(b>>7)&1]
				dstRow[dx+1] = bitVal[(b>>6)&1]
				dstRow[dx+2] = bitVal[(b>>5)&1]
				dstRow[dx+3] = bitVal[(b>>4)&1]
				dstRow[dx+4] = bitVal[(b>>3)&1]
				dstRow[dx+5] = bitVal[(b>>2)&1]
				dstRow[dx+6] = bitVal[(b>>1)&1]
				dstRow[dx+7] = bitVal[b&1]
			} else {
				for k := 0; k < 8; k++ {
					dstRow[dx+k] = missingVal
				}
			}
		}
		if rem := width & 7; rem > 0 {
			byteIdx := rowStart + fullBytes
			dx := fullBytes << 3
			if byteIdx < len(data) {
				b := data[byteIdx]
				for k := 0; k < rem; k++ {
					dstRow[dx+k] = bitVal[(b>>uint(7-k))&1]
				}
			} else {
				for k := 0; k < rem; k++ {
					dstRow[dx+k] = missingVal
				}
			}
		}
	}

	// DecodeMaskData has already applied the inverted polarity into mask pixels
	// (255 = paint, 0 = transparent), so the resulting BitmapMask must have
	// inverted=false to avoid double-inverting in ApplyMask / DrawImageMask.
	return NewBitmapMaskFromImage(mask, false), nil
}
