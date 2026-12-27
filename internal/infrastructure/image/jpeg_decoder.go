// Package image provides image decoding implementations for PDF images.
package image

import (
	"bytes"
	"fmt"
	stdimage "image"
	"image/color"
	"math"
	"os"
	"strings"
	"sync"

	djpeg "github.com/dh-kam/djpeg-go"
	"github.com/dh-kam/djpeg-go/codec"
	"github.com/dh-kam/pdf-go/internal/domain/colorspace"
	"github.com/dh-kam/pdf-go/internal/domain/errors"
	"github.com/dh-kam/pdf-go/internal/domain/image"
)

const (
	// jpegBackendsEnv selects the ordered codec backends, e.g. "djpeg,stdlib" or "stdlib".
	jpegBackendsEnv = "GO_PDF_JPEG_BACKENDS"
	// enableDjpegGoJPEGEnv is a legacy flag. "1" with GO_PDF_DISABLE_IMAGEMAGICK_JPEG=1
	// means djpeg-only (pure-Go); "0" forces stdlib-only. Empty keeps the default chain.
	enableDjpegGoJPEGEnv               = "GO_PDF_ENABLE_DJPEG_GO"
	disableImageMagickJPEGEnv          = "GO_PDF_DISABLE_IMAGEMAGICK_JPEG"
	disableDCTDeviceCMYKPopplerLineEnv = "PDF_DISABLE_DCT_DEVICE_CMYK_POPPLER_LINE"
	defaultJPEGMaxInputBytes           = 256 << 20
)

var jpegCodecDefaults = []djpeg.Option{
	djpeg.WithCompatibility(djpeg.CompatibilityPopplerPDF),
}

// JPEGDecoder decodes JPEG images (DCTDecode filter) via djpeg-go/codec.
type JPEGDecoder struct {
	dec codec.Decoder
}

// NewJPEGDecoder creates a new JPEG decoder using the env-configured codec backends.
// Backend selection is resolved on each Decode so tests can override via env.
func NewJPEGDecoder() *JPEGDecoder {
	return &JPEGDecoder{}
}

// NewJPEGDecoderWithCodec creates a JPEG decoder that uses the given codec.Decoder.
func NewJPEGDecoderWithCodec(dec codec.Decoder) *JPEGDecoder {
	if dec == nil {
		return NewJPEGDecoder()
	}
	return &JPEGDecoder{dec: dec}
}

// Decode decodes JPEG image data.
func (d *JPEGDecoder) Decode(data []byte) (stdimage.Image, error) {
	dec := d.decoder()
	raster, err := dec.DecodeRaster(bytes.NewReader(data))
	if err != nil {
		return nil, errors.Invalid("jpeg_decode", err)
	}
	return stdImageFromDjpegRaster(raster)
}

type jpegCodecEnvKey struct {
	backends string
	enable   string
	disable  string
}

var (
	cachedJPEGCodecMu  sync.RWMutex
	cachedJPEGCodecKey jpegCodecEnvKey
	cachedJPEGCodecDec codec.Decoder
)

func cachedJPEGCodecFromEnv() codec.Decoder {
	key := jpegCodecEnvKey{
		backends: os.Getenv(jpegBackendsEnv),
		enable:   os.Getenv(enableDjpegGoJPEGEnv),
		disable:  os.Getenv(disableImageMagickJPEGEnv),
	}
	cachedJPEGCodecMu.RLock()
	if cachedJPEGCodecDec != nil && cachedJPEGCodecKey == key {
		dec := cachedJPEGCodecDec
		cachedJPEGCodecMu.RUnlock()
		return dec
	}
	cachedJPEGCodecMu.RUnlock()

	dec := mustJPEGCodec(jpegCodecConfigFromEnv())
	cachedJPEGCodecMu.Lock()
	cachedJPEGCodecKey = key
	cachedJPEGCodecDec = dec
	cachedJPEGCodecMu.Unlock()
	return dec
}

func (d *JPEGDecoder) decoder() codec.Decoder {
	if d != nil && d.dec != nil {
		return d.dec
	}
	return cachedJPEGCodecFromEnv()
}

func jpegCodecConfigFromEnv() codec.Config {
	return codec.Config{
		Backends:      jpegBackendsFromEnv(),
		Options:       append([]djpeg.Option(nil), jpegCodecDefaults...),
		MaxInputBytes: defaultJPEGMaxInputBytes,
	}
}

func jpegBackendsFromEnv() []codec.Backend {
	if raw := strings.TrimSpace(os.Getenv(jpegBackendsEnv)); raw != "" {
		parts := strings.Split(raw, ",")
		out := make([]codec.Backend, 0, len(parts))
		seen := make(map[codec.Backend]bool, len(parts))
		for _, part := range parts {
			b := codec.Backend(strings.TrimSpace(strings.ToLower(part)))
			if b == "" || seen[b] {
				continue
			}
			seen[b] = true
			out = append(out, b)
		}
		if len(out) > 0 {
			return out
		}
	}

	switch os.Getenv(enableDjpegGoJPEGEnv) {
	case "0", "false", "FALSE":
		return []codec.Backend{codec.BackendStdlib}
	case "1":
		// Legacy --pure-go-jpeg sets ENABLE=1 and DISABLE_IMAGEMAGICK=1.
		if os.Getenv(disableImageMagickJPEGEnv) == "1" {
			return []codec.Backend{codec.BackendDjpeg}
		}
	}

	return []codec.Backend{codec.BackendDjpeg, codec.BackendStdlib}
}

func mustJPEGCodec(cfg codec.Config) codec.Decoder {
	dec, err := codec.NewDecoder(cfg)
	if err != nil {
		// Fall back to a known-good config so a bad env value cannot crash render.
		dec, err = codec.NewDecoder(codec.Config{
			Backends:      []codec.Backend{codec.BackendDjpeg, codec.BackendStdlib},
			Options:       append([]djpeg.Option(nil), jpegCodecDefaults...),
			MaxInputBytes: defaultJPEGMaxInputBytes,
		})
		if err != nil {
			panic("jpeg codec: " + err.Error())
		}
	}
	return dec
}

func stdImageFromDjpegRaster(raster *djpeg.Raster) (stdimage.Image, error) {
	if raster == nil {
		return nil, errors.Invalid("jpeg_decode", fmt.Errorf("nil raster"))
	}
	if raster.Format == djpeg.PixelFormatUnknown {
		return nil, errors.Invalid("jpeg_decode", fmt.Errorf("unsupported raster format: %s", raster.Format))
	}
	bounds := raster.Bounds()
	switch raster.Format {
	case djpeg.PixelFormatRGB24:
		if len(raster.Pix) >= bounds.Dy()*raster.Stride && raster.Stride >= bounds.Dx()*3 {
			return NewRGBImage(bounds, raster.Pix, raster.Stride), nil
		}
	case djpeg.PixelFormatGray8:
		width := bounds.Dx()
		height := bounds.Dy()
		if width <= 0 || height <= 0 {
			return stdimage.NewGray(bounds), nil
		}
		if raster.Stride < width || len(raster.Pix) < (height-1)*raster.Stride+width {
			return nil, errors.Invalid("jpeg_decode", fmt.Errorf("invalid gray8 raster buffer (len=%d stride=%d dims=%dx%d)", len(raster.Pix), raster.Stride, width, height))
		}
		if len(raster.Pix) >= height*raster.Stride {
			return &stdimage.Gray{
				Pix:    raster.Pix,
				Stride: raster.Stride,
				Rect:   bounds,
			}, nil
		}
		out := stdimage.NewGray(bounds)
		for y := 0; y < height; y++ {
			src := raster.Pix[y*raster.Stride : y*raster.Stride+width]
			dst := out.Pix[y*out.Stride : y*out.Stride+width]
			copy(dst, src)
		}
		return out, nil
	case djpeg.PixelFormatCMYK32:
		return rgbaFromDeviceCMYKPopplerLine(raster.Pix, bounds.Dx(), bounds.Dy(), raster.Stride)
	}
	return raster.RGBA(), nil
}

func decodeDeviceCMYKDCTWithPopplerLine(data []byte, width, height int) (stdimage.Image, error) {
	dec := cachedJPEGCodecFromEnv()
	opts := []djpeg.Option{djpeg.WithOutputColorSpace(djpeg.ColorSpaceCMYK)}
	if inputColorSpace, ok := popplerDeviceCMYKDCTInputColorSpace(dec, data); ok {
		opts = append(opts, djpeg.WithInputColorSpace(inputColorSpace))
	}

	raster, err := dec.DecodeRaster(bytes.NewReader(data), opts...)
	if err != nil {
		return nil, errors.Invalid("dct_device_cmyk_poppler_line", err)
	}
	if raster == nil || raster.Format != djpeg.PixelFormatCMYK32 {
		return nil, errors.Invalidf("dct_device_cmyk_poppler_line", "unexpected raster format: %v", raster)
	}

	bounds := raster.Bounds()
	if width > 0 && height > 0 && (bounds.Dx() != width || bounds.Dy() != height) {
		return nil, errors.Invalidf(
			"dct_device_cmyk_poppler_line",
			"raster size %dx%d does not match PDF image size %dx%d",
			bounds.Dx(),
			bounds.Dy(),
			width,
			height,
		)
	}

	return newStreamingCMYKPopplerLineImage(raster.Pix, bounds.Dx(), bounds.Dy(), raster.Stride)
}

type streamingCMYKPopplerLineImage struct {
	pix    []byte
	stride int
	rect   stdimage.Rectangle
}

func newStreamingCMYKPopplerLineImage(raw []byte, width, height, stride int) (stdimage.Image, error) {
	if width <= 0 || height <= 0 {
		return nil, errors.Invalidf("dct_device_cmyk_poppler_line", "invalid image size: %dx%d", width, height)
	}
	if stride <= 0 {
		stride = width * 4
	}
	if len(raw) < (height-1)*stride+width*4 {
		return nil, errors.Invalidf(
			"dct_device_cmyk_poppler_line",
			"raw cmyk length %d does not match image size %dx%d stride %d",
			len(raw),
			width,
			height,
			stride,
		)
	}
	return &streamingCMYKPopplerLineImage{
		pix:    raw,
		stride: stride,
		rect:   stdimage.Rect(0, 0, width, height),
	}, nil
}

func (i *streamingCMYKPopplerLineImage) ColorModel() color.Model { return color.RGBAModel }

func (i *streamingCMYKPopplerLineImage) Bounds() stdimage.Rectangle {
	if i == nil {
		return stdimage.Rectangle{}
	}
	return i.rect
}

func (i *streamingCMYKPopplerLineImage) At(x, y int) color.Color {
	if i == nil || !stdimage.Pt(x, y).In(i.rect) {
		return color.RGBA{}
	}
	off := (y-i.rect.Min.Y)*i.stride + (x-i.rect.Min.X)*4
	if off < 0 || off+3 >= len(i.pix) {
		return color.RGBA{}
	}
	return colorspace.ConvertDeviceCMYKBytesToRGBLineRGBA(
		i.pix[off],
		i.pix[off+1],
		i.pix[off+2],
		i.pix[off+3],
	)
}

// RGB8Row converts one CMYK scanline directly into dst without materializing
// a full-resolution intermediate RGBA buffer.
func (i *streamingCMYKPopplerLineImage) RGB8Row(y int, dst []byte) bool {
	if i == nil || y < i.rect.Min.Y || y >= i.rect.Max.Y {
		return false
	}
	w := i.rect.Dx()
	if w <= 0 || len(dst) < w*3 {
		return false
	}
	srcOff := (y - i.rect.Min.Y) * i.stride
	if srcOff < 0 || srcOff+w*4 > len(i.pix) {
		return false
	}
	row := i.pix[srcOff : srcOff+w*4]
	_ = dst[w*3-1]
	for x, si, di := 0, 0, 0; x < w; x, si, di = x+1, si+4, di+3 {
		rgba := colorspace.ConvertDeviceCMYKBytesToRGBLineRGBA(
			row[si],
			row[si+1],
			row[si+2],
			row[si+3],
		)
		dst[di] = rgba.R
		dst[di+1] = rgba.G
		dst[di+2] = rgba.B
	}
	return true
}

func rgbaFromDeviceCMYKPopplerLine(raw []byte, width, height, stride int) (*stdimage.RGBA, error) {
	if width <= 0 || height <= 0 {
		return nil, errors.Invalidf("dct_device_cmyk_poppler_line", "invalid image size: %dx%d", width, height)
	}
	if stride <= 0 {
		stride = width * 4
	}
	if len(raw) < (height-1)*stride+width*4 {
		return nil, errors.Invalidf(
			"dct_device_cmyk_poppler_line",
			"raw cmyk length %d does not match image size %dx%d stride %d",
			len(raw),
			width,
			height,
			stride,
		)
	}

	out := stdimage.NewRGBA(stdimage.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		src := y * stride
		dst := y * out.Stride
		for x := 0; x < width; x++ {
			rgba := colorspace.ConvertDeviceCMYKBytesToRGBLineRGBA(
				raw[src],
				raw[src+1],
				raw[src+2],
				raw[src+3],
			)
			out.Pix[dst] = rgba.R
			out.Pix[dst+1] = rgba.G
			out.Pix[dst+2] = rgba.B
			out.Pix[dst+3] = rgba.A
			src += 4
			dst += 4
		}
	}
	return out, nil
}

func popplerDeviceCMYKDCTInputColorSpace(dec codec.Decoder, data []byte) (djpeg.InputColorSpace, bool) {
	cfg, err := dec.DecodeConfig(
		bytes.NewReader(data),
		djpeg.WithOutputColorSpace(djpeg.ColorSpaceCMYK),
	)
	if err != nil || cfg.InputComponents != 4 {
		return djpeg.InputAuto, false
	}

	// Poppler DCTStream.cc sets 4-component jpeg_color_space from the Adobe
	// APP14 transform only; component IDs such as 1/2/3/4 do not imply YCCK.
	if cfg.SawAdobeMarker && cfg.AdobeTransform != 0 {
		return djpeg.InputYCCK, true
	}
	return djpeg.InputCMYK, true
}

// DecodeConfig returns the JPEG image configuration.
func (d *JPEGDecoder) DecodeConfig(data []byte) (stdimage.Config, error) {
	cfg, err := d.decoder().DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return stdimage.Config{}, errors.Invalid("jpeg_config", err)
	}
	return cfg.ImageConfig(), nil
}

// ColorSpace returns the color space for JPEG images.
func (d *JPEGDecoder) ColorSpace() image.ColorSpace {
	// JPEG can be grayscale, RGB, or CMYK
	// We'll determine this from the actual image during decoding
	return image.ColorSpaceDeviceRGB
}

// JPEGImage represents a decoded JPEG image.
type JPEGImage struct {
	img              stdimage.Image
	mask             image.ImageMask
	colorSpace       image.ColorSpace
	width            int
	height           int
	bitsPerComponent int
}

// NewJPEGImage creates a new JPEG image.
func NewJPEGImage(img stdimage.Image, colorSpace image.ColorSpace, bitsPerComponent int) *JPEGImage {
	bounds := img.Bounds()
	return &JPEGImage{
		img:              img,
		width:            bounds.Dx(),
		height:           bounds.Dy(),
		colorSpace:       colorSpace,
		bitsPerComponent: bitsPerComponent,
	}
}

// Image returns the Go standard library image.
func (i *JPEGImage) Image() stdimage.Image {
	return i.img
}

// Width returns the image width.
func (i *JPEGImage) Width() int {
	return i.width
}

// Height returns the image height.
func (i *JPEGImage) Height() int {
	return i.height
}

// ColorSpace returns the image color space.
func (i *JPEGImage) ColorSpace() image.ColorSpace {
	return i.colorSpace
}

// BitsPerComponent returns the number of bits per component.
func (i *JPEGImage) BitsPerComponent() int {
	return i.bitsPerComponent
}

// HasMask returns true if the image has a mask.
func (i *JPEGImage) HasMask() bool {
	return i.mask != nil
}

// Mask returns the image mask.
func (i *JPEGImage) Mask() image.ImageMask {
	return i.mask
}

// SetMask sets the image mask.
func (i *JPEGImage) SetMask(mask image.ImageMask) {
	i.mask = mask
}

// JPEGDecoderFactory creates JPEG decoders.
type JPEGDecoderFactory struct{}

// NewJPEGDecoderFactory creates a new JPEG decoder factory.
func NewJPEGDecoderFactory() *JPEGDecoderFactory {
	return &JPEGDecoderFactory{}
}

// CreateDecoder creates a JPEG decoder.
func (f *JPEGDecoderFactory) CreateDecoder(filter image.ImageFilter) (image.Decoder, error) {
	if filter != image.FilterDCT {
		return nil, fmt.Errorf("JPEG decoder only supports DCTDecode filter, got: %s", filter)
	}
	return NewJPEGDecoder(), nil
}

// CanDecode returns true if the filter is DCTDecode (JPEG).
func (f *JPEGDecoderFactory) CanDecode(filter image.ImageFilter) bool {
	return filter == image.FilterDCT
}

// decodeArray applies a decode array to map color values.
func decodeArray(value float64, decode []float64, maxValue float64) float64 {
	if len(decode) < 2 {
		return value
	}

	if maxValue <= 0 {
		return value
	}

	// Linear interpolation: decode[0] + value * (decode[1] - decode[0])
	// where value is normalized to [0, 1]
	normalized := value / maxValue
	if normalized < 0 {
		normalized = 0
	} else if normalized > 1 {
		normalized = 1
	}
	return decode[0] + normalized*(decode[1]-decode[0])
}

func isDecodeNormalized(decode []float64) bool {
	if len(decode) == 0 {
		return false
	}

	const decodeNormEps = 1e-9
	for _, v := range decode {
		if v < -decodeNormEps || v > 1+decodeNormEps {
			return false
		}
	}
	return true
}

func clampToByte(value float64, decodeNormalized bool) uint8 {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0
	}
	if decodeNormalized {
		value *= 255
	}
	if value <= 0 {
		return 0
	}
	if value >= 255 {
		return 255
	}
	return uint8(value)
}

// applyDecode applies the decode array to an image.
func applyDecode(img stdimage.Image, decode []float64, bitsPerComponent int) stdimage.Image {
	if len(decode) == 0 {
		return img
	}

	// Raw image decode paths normalize sample values to [0,255] before this step.
	// Keep maxValue fixed at 255 so decode array semantics match PDF image sampling inputs.
	_ = bitsPerComponent
	maxValue := 255.0
	decodeIsNormalized := isDecodeNormalized(decode)

	switch img := img.(type) {
	case *stdimage.Gray:
		bounds := img.Bounds()
		out := stdimage.NewGray(bounds)
		var lut [256]uint8
		for i := 0; i < 256; i++ {
			lut[i] = clampToByte(decodeArray(float64(i), decode, maxValue), decodeIsNormalized)
		}
		w := bounds.Dx()
		h := bounds.Dy()
		for y := 0; y < h; y++ {
			srcRow := img.Pix[y*img.Stride : y*img.Stride+w]
			dstRow := out.Pix[y*out.Stride : y*out.Stride+w]
			for x := 0; x < w; x++ {
				dstRow[x] = lut[srcRow[x]]
			}
		}
		return out

	case *stdimage.RGBA:
		bounds := img.Bounds()
		out := stdimage.NewRGBA(bounds)
		var rLUT, gLUT, bLUT [256]uint8
		for i := 0; i < 256; i++ {
			if len(decode) >= 2 {
				rLUT[i] = clampToByte(decodeArray(float64(i), decode[0:2], maxValue), decodeIsNormalized)
			} else {
				rLUT[i] = uint8(i)
			}
			if len(decode) >= 4 {
				gLUT[i] = clampToByte(decodeArray(float64(i), decode[2:4], maxValue), decodeIsNormalized)
			} else {
				gLUT[i] = uint8(i)
			}
			if len(decode) >= 6 {
				bLUT[i] = clampToByte(decodeArray(float64(i), decode[4:6], maxValue), decodeIsNormalized)
			} else {
				bLUT[i] = uint8(i)
			}
		}
		w := bounds.Dx()
		h := bounds.Dy()
		for y := 0; y < h; y++ {
			srcRow := img.Pix[y*img.Stride : y*img.Stride+w*4]
			dstRow := out.Pix[y*out.Stride : y*out.Stride+w*4]
			for x := 0; x < w*4; x += 4 {
				dstRow[x] = rLUT[srcRow[x]]
				dstRow[x+1] = gLUT[srcRow[x+1]]
				dstRow[x+2] = bLUT[srcRow[x+2]]
				dstRow[x+3] = srcRow[x+3]
			}
		}
		return out

	default:
		return img
	}
}
