//go:build !pdfgo_slim

//revive:disable:exported
//nolint:unused
package canvas

import (
	"image"
	"image/color"
	"image/draw"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
)

func colorToRGBA(value color.Color) color.RGBA {
	if rgba, ok := value.(color.RGBA); ok {
		return rgba
	}
	r, g, b, a := value.RGBA()
	return color.RGBA{
		R: uint8(r >> 8),
		G: uint8(g >> 8),
		B: uint8(b >> 8),
		A: uint8(a >> 8),
	}
}

func (c *ImageCanvas) applyColorTransfer(col color.RGBA) color.RGBA {
	if !c.transferActive {
		return col
	}
	return color.RGBA{
		R: c.transferRed[col.R],
		G: c.transferGreen[col.G],
		B: c.transferBlue[col.B],
		A: col.A,
	}
}

func premultiplyColor(src color.RGBA) color.RGBA {
	if src.A == 0 || src.A == 255 {
		return src
	}
	return color.RGBA{
		R: uint8(uint16(src.R) * uint16(src.A) / 255),
		G: uint8(uint16(src.G) * uint16(src.A) / 255),
		B: uint8(uint16(src.B) * uint16(src.A) / 255),
		A: src.A,
	}
}

// setPixelWithClip writes a PDF-space pixel (x,y; Y-up) honoring clip mask and alpha composition.
func (c *ImageCanvas) setPixelWithClip(x, y int, col color.RGBA) {
	dstX := x
	dstY := c.height - 1 - y
	if dstX < 0 || dstX >= c.width || dstY < 0 || dstY >= c.height {
		return
	}

	src := col
	if c.clipMask != nil {
		maskAlpha := c.clipMask.AlphaAt(dstX, dstY).A
		if maskAlpha == 0 {
			return
		}
		src = applyPremultipliedAlpha(src, maskAlpha)
	}
	if src.A == 0 {
		return
	}
	if src.A == 255 {
		c.img.SetRGBA(dstX, dstY, c.applyColorTransfer(src))
		return
	}
	dst := c.img.RGBAAt(dstX, dstY)
	c.img.SetRGBA(dstX, dstY, c.applyColorTransfer(compositeOver(dst, src)))
}

func (c *ImageCanvas) setCanvasPixelWithClip(x, y int, col color.RGBA) {
	if x < 0 || x >= c.width || y < 0 || y >= c.height {
		return
	}

	src := col
	if c.clipMask != nil {
		maskAlpha := c.clipMask.AlphaAt(x, y).A
		if maskAlpha == 0 {
			return
		}
		src = applyPremultipliedAlpha(src, maskAlpha)
	}
	if src.A == 0 {
		return
	}
	if src.A == 255 {
		c.img.SetRGBA(x, y, c.applyColorTransfer(src))
		return
	}
	dst := c.img.RGBAAt(x, y)
	c.img.SetRGBA(x, y, c.applyColorTransfer(compositeOver(dst, src)))
}

func (c *ImageCanvas) drawTempImageWithClip(tmpImg *image.RGBA) {
	tmpBounds := tmpImg.Bounds()
	targetBounds := tmpBounds.Intersect(c.img.Bounds())
	if targetBounds.Empty() {
		return
	}

	if c.clipMask == nil {
		draw.Draw(c.img, targetBounds, tmpImg, targetBounds.Min, draw.Over)
		return
	}

	for y := targetBounds.Min.Y; y < targetBounds.Max.Y; y++ {
		for x := targetBounds.Min.X; x < targetBounds.Max.X; x++ {
			maskAlpha := c.clipMask.AlphaAt(x, y).A
			if maskAlpha == 0 {
				continue
			}

			srcColor := tmpImg.RGBAAt(x, y)
			if srcColor.A == 0 {
				continue
			}

			srcMasked := applyPremultipliedAlpha(srcColor, maskAlpha)
			if srcMasked.A == 0 {
				continue
			}
			dstColor := c.img.RGBAAt(x, y)
			c.img.SetRGBA(x, y, compositeOver(dstColor, srcMasked))
		}
	}
}

func applyPremultipliedAlpha(src color.RGBA, alpha uint8) color.RGBA {
	if alpha == 255 {
		return src
	}
	if alpha == 0 {
		return color.RGBA{}
	}
	return color.RGBA{
		R: splashDiv255(uint32(src.R) * uint32(alpha)),
		G: splashDiv255(uint32(src.G) * uint32(alpha)),
		B: splashDiv255(uint32(src.B) * uint32(alpha)),
		A: splashDiv255(uint32(src.A) * uint32(alpha)),
	}
}

func splashDiv255(x uint32) uint8 {
	return uint8((x + (x >> 8) + 0x80) >> 8)
}

func compositeOver(dst, src color.RGBA) color.RGBA {
	if src.A == 0 {
		return dst
	}
	if src.A == 255 {
		return src
	}
	inv := uint16(255 - src.A)
	return color.RGBA{
		R: uint8(uint16(src.R) + uint16(dst.R)*inv/255),
		G: uint8(uint16(src.G) + uint16(dst.G)*inv/255),
		B: uint8(uint16(src.B) + uint16(dst.B)*inv/255),
		A: uint8(uint16(src.A) + uint16(dst.A)*inv/255),
	}
}

func splashCompositeOver(dst, src color.RGBA) color.RGBA {
	if src.A == 0 {
		return dst
	}
	if src.A == 255 {
		return src
	}
	inv := uint32(255 - src.A)
	return color.RGBA{
		R: uint8(uint32(src.R) + uint32(splashDiv255(uint32(dst.R)*inv))),
		G: uint8(uint32(src.G) + uint32(splashDiv255(uint32(dst.G)*inv))),
		B: uint8(uint32(src.B) + uint32(splashDiv255(uint32(dst.B)*inv))),
		A: uint8(uint32(src.A) + uint32(splashDiv255(uint32(dst.A)*inv))),
	}
}

// SetFillPattern sets the fill pattern.
func (c *ImageCanvas) SetFillPattern(pattern entity.Pattern) {
	c.fillPattern = pattern
}

// SetStrokePattern sets the stroke pattern.
func (c *ImageCanvas) SetStrokePattern(pattern entity.Pattern) {
	c.strokePattern = pattern
}
