//go:build !pdfgo_slim

//revive:disable:exported
//nolint:unused
package canvas

import (
	"image"
	"image/color"
	"image/draw"

	"math"
	"strings"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/math/f64"

	domainimage "github.com/dh-kam/pdf-go/internal/domain/image"
)

// DrawImage draws an image at the specified position and size.
func (c *ImageCanvas) DrawImage(img image.Image, x, y, width, height float64, interpolate bool) error {
	phaseX := 0.5
	phaseY := 0.5
	if !interpolate {
		phaseX = 0
		phaseY = 0
	}
	return c.DrawImageWithPhase(img, x, y, width, height, interpolate, phaseX, phaseY)
}

// DrawImageWithPhase draws an image with configurable sampling phase offsets.
func (c *ImageCanvas) DrawImageWithPhase(
	img image.Image,
	x, y, width, height float64,
	interpolate bool,
	phaseX, phaseY float64,
) error {
	return c.drawImageWithPhaseAndSamplerAndEdgeMode(
		img,
		x,
		y,
		width,
		height,
		interpolate,
		"",
		phaseX,
		phaseY,
		domainimage.ImageEdgeModeDefault,
	)
}

// DrawImageWithPhaseAndSampler draws an image with configurable sampling phase and sampler.
func (c *ImageCanvas) DrawImageWithPhaseAndSampler(
	img image.Image,
	x, y, width, height float64,
	interpolate bool,
	sampler string,
	phaseX, phaseY float64,
) error {
	return c.drawImageWithPhaseAndSamplerAndEdgeMode(
		img,
		x,
		y,
		width,
		height,
		interpolate,
		sampler,
		phaseX,
		phaseY,
		domainimage.ImageEdgeModeDefault,
	)
}

func (c *ImageCanvas) DrawImageWithPhaseSamplerAndEdgeMode(
	img image.Image,
	x, y, width, height float64,
	interpolate bool,
	sampler string,
	phaseX, phaseY float64,
	edgeMode string,
) error {
	return c.drawImageWithPhaseAndSamplerAndEdgeMode(
		img,
		x,
		y,
		width,
		height,
		interpolate,
		sampler,
		phaseX,
		phaseY,
		edgeMode,
	)
}

func (c *ImageCanvas) DrawImageWithSoftMaskPhaseSamplerAndEdgeMode(
	img image.Image,
	mask domainimage.ImageMask,
	x, y, width, height float64,
	interpolate bool,
	sampler string,
	phaseX, phaseY float64,
	edgeMode string,
) error {
	maskImg := softMaskDrawImage(mask)
	if maskImg == nil {
		return c.drawImageWithPhaseAndSamplerAndEdgeMode(
			img,
			x,
			y,
			width,
			height,
			interpolate,
			sampler,
			phaseX,
			phaseY,
			domainimage.ImageEdgeModeDefault,
		)
	}

	dstRect := c.imageDestinationRect(x, y, width, height).Intersect(c.img.Bounds())
	if dstRect.Empty() {
		return nil
	}

	// Poppler renders the soft mask into a page-sized bitmap first, installs it
	// on Splash, then draws the RGB image with the mask active.
	srcCanvas := c.newImageScratchCanvas()
	if err := srcCanvas.drawImageWithPhaseAndSamplerAndEdgeMode(
		img,
		x,
		y,
		width,
		height,
		interpolate,
		sampler,
		phaseX,
		phaseY,
		edgeMode,
	); err != nil {
		return err
	}

	maskCanvas := c.newImageScratchCanvas()
	if err := maskCanvas.drawImageWithPhaseAndSamplerAndEdgeMode(
		maskImg,
		x,
		y,
		width,
		height,
		interpolate,
		sampler,
		phaseX,
		phaseY,
		domainimage.ImageEdgeModeDefault,
	); err != nil {
		return err
	}

	for py := dstRect.Min.Y; py < dstRect.Max.Y; py++ {
		for px := dstRect.Min.X; px < dstRect.Max.X; px++ {
			maskAlpha := maskCanvas.img.RGBAAt(px, py).R
			if maskAlpha == 0 {
				continue
			}

			srcColor := srcCanvas.img.RGBAAt(px, py)
			if srcColor.A == 0 {
				continue
			}

			srcMasked := applyPremultipliedAlpha(srcColor, maskAlpha)
			if c.clipMask != nil {
				clipAlpha := c.clipMask.AlphaAt(px, py).A
				if clipAlpha == 0 {
					continue
				}
				srcMasked = applyPremultipliedAlpha(srcMasked, clipAlpha)
			}
			if srcMasked.A == 0 {
				continue
			}

			dstColor := c.img.RGBAAt(px, py)
			c.img.SetRGBA(px, py, compositeOver(dstColor, srcMasked))
		}
	}
	return nil
}

func (c *ImageCanvas) newImageScratchCanvas() *ImageCanvas {
	scratch := NewImageCanvas(c.img.Bounds()).(*ImageCanvas)
	scratch.transform = c.transform
	scratch.pageYOriginPx = c.pageYOriginPx
	return scratch
}

func (c *ImageCanvas) imageDestinationRect(x, y, width, height float64) image.Rectangle {
	p00X, p00Y := c.transformPoint(x, y)
	p10X, p10Y := c.transformPoint(x+width, y)
	p01X, p01Y := c.transformPoint(x, y+height)
	p11X, p11Y := c.transformPoint(x+width, y+height)

	minX := math.Min(math.Min(p00X, p10X), math.Min(p01X, p11X))
	maxX := math.Max(math.Max(p00X, p10X), math.Max(p01X, p11X))
	minY := math.Min(
		math.Min(float64(c.height)-p00Y, float64(c.height)-p10Y),
		math.Min(float64(c.height)-p01Y, float64(c.height)-p11Y),
	)
	maxY := math.Max(
		math.Max(float64(c.height)-p00Y, float64(c.height)-p10Y),
		math.Max(float64(c.height)-p01Y, float64(c.height)-p11Y),
	)

	return image.Rect(
		int(math.Floor(minX)),
		int(math.Floor(minY)),
		int(math.Ceil(maxX)),
		int(math.Ceil(maxY)),
	)
}

func softMaskDrawImage(mask domainimage.ImageMask) image.Image {
	if mask == nil || mask.Image() == nil {
		return nil
	}
	if !mask.IsInverted() {
		return mask.Image()
	}
	return invertedSoftMaskImage{src: mask.Image()}
}

type invertedSoftMaskImage struct {
	src image.Image
}

func (m invertedSoftMaskImage) ColorModel() color.Model {
	return color.GrayModel
}

func (m invertedSoftMaskImage) Bounds() image.Rectangle {
	return m.src.Bounds()
}

func (m invertedSoftMaskImage) At(x, y int) color.Color {
	gray := color.GrayModel.Convert(m.src.At(x, y)).(color.Gray)
	return color.Gray{Y: 255 - gray.Y}
}

func (c *ImageCanvas) drawImageWithPhaseAndSamplerAndEdgeMode(
	img image.Image,
	x, y, width, height float64,
	interpolate bool,
	sampler string,
	phaseX, phaseY float64,
	edgeMode string,
) error {
	if math.IsNaN(phaseX) || math.IsInf(phaseX, 0) {
		phaseX = 0.5
	}
	if math.IsNaN(phaseY) || math.IsInf(phaseY, 0) {
		phaseY = 0.5
	}

	srcBounds := img.Bounds()
	srcWidth := float64(srcBounds.Dx())
	srcHeight := float64(srcBounds.Dy())
	if srcWidth <= 0 || srcHeight <= 0 {
		return nil
	}
	originalImg := img
	img = flippedImage{src: img}

	// Transform rectangle corners in PDF user coordinates (including rotation/skew/scale).
	// p00 and p11 are the image's axis-aligned corners before transform.
	p00X, p00Y := c.transformPoint(x, y)
	p10X, p10Y := c.transformPoint(x+width, y)
	p01X, p01Y := c.transformPoint(x, y+height)
	p11X, p11Y := c.transformPoint(x+width, y+height)
	// Convert transformed points to canvas coordinates (Y-up -> Y-down).
	minX := math.Min(math.Min(p00X, p10X), math.Min(p01X, p11X))
	maxX := math.Max(math.Max(p00X, p10X), math.Max(p01X, p11X))
	minY := math.Min(
		math.Min(float64(c.height)-p00Y, float64(c.height)-p10Y),
		math.Min(float64(c.height)-p01Y, float64(c.height)-p11Y),
	)
	maxY := math.Max(
		math.Max(float64(c.height)-p00Y, float64(c.height)-p10Y),
		math.Max(float64(c.height)-p01Y, float64(c.height)-p11Y),
	)

	dstMinXF := minX
	dstMaxXF := maxX
	dstMinYF := minY
	dstMaxYF := maxY

	dstRect := image.Rect(
		int(math.Floor(dstMinXF)),
		int(math.Floor(dstMinYF)),
		int(math.Ceil(dstMaxXF)),
		int(math.Ceil(dstMaxYF)),
	)
	if dstRect.Empty() {
		return nil
	}

	if c.canUseAxisAlignedBoxDownscaleFastPath(
		sampler,
		p00X,
		p00Y,
		p10X,
		p10Y,
		p01X,
		p01Y,
		srcBounds,
		dstRect,
		dstMinXF,
		dstMinYF,
	) {
		c.drawAxisAlignedBoxDownscale(originalImg, srcBounds, dstRect)
		return nil
	}

	if c.canUseAxisAlignedPopplerStyle2xBoxFastPath(
		sampler,
		p00X,
		p00Y,
		p10X,
		p10Y,
		p01X,
		p01Y,
		srcBounds,
		dstRect,
		dstMinXF,
		dstMinYF,
	) {
		c.drawAxisAlignedPopplerStyle2xBox(originalImg, srcBounds, dstRect)
		return nil
	}

	if c.canUseAxisAlignedSplashDownscaleFastPath(
		sampler,
		p00X,
		p00Y,
		p10X,
		p10Y,
		p01X,
		p01Y,
		srcBounds,
	) {
		c.drawAxisAlignedSplashDownscale(originalImg, srcBounds, p00X, p00Y, p10X, p01Y)
		return nil
	}

	if c.canUseAxisAlignedSplashScaleOnlyFastPath(
		sampler,
		p00X,
		p00Y,
		p10X,
		p10Y,
		p01X,
		p01Y,
		dstMinXF,
		dstMaxXF,
		dstMinYF,
		dstMaxYF,
	) {
		c.drawAxisAlignedSplashScaleOnly(originalImg, srcBounds, dstMinXF, dstMaxXF, dstMinYF, dstMaxYF, interpolate)
		return nil
	}

	if c.canUseAxisAlignedTransparentEdgeOverWhiteFastPath(
		edgeMode,
		p00X,
		p00Y,
		p10X,
		p10Y,
		p01X,
		p01Y,
	) {
		c.drawAxisAlignedTransparentEdgeOverWhite(
			originalImg,
			dstMinXF,
			dstMinYF,
			math.Abs(p10X-p00X),
			math.Abs(p01Y-p00Y),
		)
		return nil
	}

	// Preserve exact pixels for translation-only 1:1 draws. This avoids
	// introducing interpolation/phase artifacts when the source can be copied
	// directly into the destination image.
	if c.clipMask == nil &&
		nearlyEqual(math.Abs(width), srcWidth) &&
		nearlyEqual(math.Abs(height), srcHeight) &&
		nearlyEqual(p10Y, p00Y) &&
		nearlyEqual(p01X, p00X) &&
		(p10X-p00X) > 0 &&
		(p01Y-p00Y) > 0 &&
		nearlyEqual(math.Abs(p10X-p00X), srcWidth) &&
		nearlyEqual(math.Abs(p01Y-p00Y), srcHeight) &&
		isNearlyInteger(dstMinXF) &&
		isNearlyInteger(dstMinYF) &&
		dstRect.Dx() == srcBounds.Dx() &&
		dstRect.Dy() == srcBounds.Dy() {
		clipped := dstRect.Intersect(c.img.Bounds())
		if clipped.Empty() {
			return nil
		}
		srcPoint := srcBounds.Min.Add(clipped.Min.Sub(dstRect.Min))
		draw.Draw(c.img, clipped, originalImg, srcPoint, draw.Over)
		return nil
	}

	// Build an affine transform that maps source image coordinates into canvas
	// coordinates (Y-down).
	//
	// The image coordinate space is based on source pixel indices:
	//  u-axis: (x+width, y) - (x, y)
	//  v-axis: (x, y+height) - (x, y)
	// After CTM and Y-axis inversion:
	//  dstX = p00X + a*u + b*v + phaseX*a + phaseY*b
	//  dstY = H - p00Y - c*u - d*v - phaseX*c - phaseY*d
	uScaleX := (p10X - p00X) / srcWidth
	uScaleY := (p10Y - p00Y) / srcWidth
	vScaleX := (p01X - p00X) / srcHeight
	vScaleY := (p01Y - p00Y) / srcHeight

	transform := f64.Aff3{
		uScaleX,
		vScaleX,
		p00X + uScaleX*phaseX + vScaleX*phaseY,
		-uScaleY,
		-vScaleY,
		float64(c.height) - p00Y - (uScaleY*phaseX + vScaleY*phaseY),
	}

	// Splash bilinear upscale: use when image is axis-aligned and both dimensions upscale.
	// Poppler always uses bilinear for upscaling regardless of the PDF Interpolate flag.
	if !strings.Contains(sampler, "catmull") &&
		c.canUseAxisAlignedSplashBilinear(p00X, p00Y, p10X, p10Y, p01X, p01Y, srcBounds.Dx(), srcBounds.Dy()) {
		c.drawAxisAlignedSplashBilinear(originalImg, srcBounds, p00X, p00Y, p10X, p01Y)
		return nil
	}

	// Apply clipping if set
	if c.clipMask != nil {
		// Render to a temporary image first so we can apply clip alpha manually.
		tmpRect := image.Rect(0, 0, dstRect.Dx(), dstRect.Dy())
		tmpImg := image.NewRGBA(tmpRect)
		tmpTransform := transform
		tmpTransform[2] -= float64(dstRect.Min.X)
		tmpTransform[5] -= float64(dstRect.Min.Y)
		if interpolate {
			if strings.Contains(sampler, "catmull") {
				xdraw.CatmullRom.Transform(tmpImg, tmpTransform, img, srcBounds, draw.Src, nil)
			} else {
				xdraw.ApproxBiLinear.Transform(tmpImg, tmpTransform, img, srcBounds, draw.Src, nil)
			}
		} else {
			xdraw.NearestNeighbor.Transform(tmpImg, tmpTransform, img, srcBounds, draw.Src, nil)
		}

		// Apply clip mask
		bounds := c.img.Bounds()
		for dy := 0; dy < dstRect.Dy(); dy++ {
			for dx := 0; dx < dstRect.Dx(); dx++ {
				dstX := dstRect.Min.X + dx
				dstY := dstRect.Min.Y + dy

				// Check if destination point is within bounds
				if dstX < bounds.Min.X || dstX >= bounds.Max.X ||
					dstY < bounds.Min.Y || dstY >= bounds.Max.Y {
					continue
				}

				// Get the alpha from clip mask
				maskAlpha := c.clipMask.AlphaAt(dstX, dstY).A
				if maskAlpha == 0 {
					continue // Skip pixels outside clip region
				}

				// Get the color from the temporary image
				srcColor := tmpImg.RGBAAt(tmpRect.Min.X+dx, tmpRect.Min.Y+dy)
				if srcColor.A == 0 {
					continue // Skip transparent pixels
				}

				srcMasked := applyPremultipliedAlpha(srcColor, maskAlpha)
				if srcMasked.A == 0 {
					continue
				}
				dstColor := c.img.RGBAAt(dstX, dstY)
				c.img.SetRGBA(dstX, dstY, compositeOver(dstColor, srcMasked))
			}
		}
	} else {
		if interpolate {
			if strings.Contains(sampler, "catmull") {
				xdraw.CatmullRom.Transform(c.img, transform, img, srcBounds, draw.Over, nil)
			} else {
				xdraw.ApproxBiLinear.Transform(c.img, transform, img, srcBounds, draw.Over, nil)
			}
		} else {
			xdraw.NearestNeighbor.Transform(c.img, transform, img, srcBounds, draw.Over, nil)
		}
	}

	return nil
}
