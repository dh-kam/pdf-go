// Package image provides the main image decoder implementation.
package image

import (
	"bytes"
	"compress/lzw"
	"encoding/ascii85"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	stdimage "image"
	"image/color"
	"io"
	"math"
	"os"

	"github.com/dh-kam/pdf-go/internal/domain/colorspace"
	"github.com/dh-kam/pdf-go/internal/domain/errors"
	"github.com/dh-kam/pdf-go/internal/domain/image"
	"github.com/dh-kam/pdf-go/internal/infrastructure/image/jbig2"
	"github.com/dh-kam/pdf-go/internal/infrastructure/image/jpx"
	pdfstream "github.com/dh-kam/pdf-go/internal/infrastructure/pdf/stream"
)

// Decoder implements the main image decoder.
type Decoder struct {
	decoders map[image.ImageFilter]image.Decoder
}

// NewDecoder creates a new image decoder.
func NewDecoder() *Decoder {
	d := &Decoder{
		decoders: make(map[image.ImageFilter]image.Decoder),
	}

	// Register built-in decoders
	jpegDecoder := NewJPEGDecoder()
	d.decoders[image.FilterDCT] = jpegDecoder

	// Register JPEG2000 decoder
	jpxDecoder := jpx.NewWrapper()
	d.decoders[image.FilterJPX] = jpxDecoder

	// Register JBIG2 decoder
	jbig2Decoder := jbig2.NewWrapper()
	d.decoders[image.FilterJBIG2] = jbig2Decoder

	return d
}

// Decode decodes PDF image data into an Image.
func (d *Decoder) Decode(data *image.ImageData) (image.Image, error) {
	if data == nil {
		return nil, errors.Invalid("image_data", nil)
	}

	// Decompress if necessary
	var rawData []byte
	var err error

	if data.Filter != image.FilterNone {
		rawData, err = d.decompressWithHint(data.Data, data.Filter, data.DecodeParms, expectedRawImageDecompressedBytes(data))
		if err != nil {
			return nil, errors.Invalidf("image_decompress", "decompression failed: %w", err)
		}
	} else {
		rawData = data.Data
	}

	// Decode based on filter
	var img stdimage.Image
	var colorSpace image.ColorSpace
	var decodeApplied bool
	var iccApplied bool

	switch data.Filter {
	case image.FilterDCT:
		// JPEG
		if shouldDecodeDeviceCMYKDCTWithPopplerLine(data) {
			if img, err = decodeDeviceCMYKDCTWithPopplerLine(rawData, data.Width, data.Height); err == nil {
				colorSpace = data.ColorSpace
				decodeApplied = false
				iccApplied = false
				break
			}
		}
		decoder, ok := d.decoders[image.FilterDCT]
		if !ok {
			return nil, errors.NotFoundf("image_decoder", "no decoder for filter: %s", data.Filter)
		}
		img, err = decoder.Decode(rawData)
		if err != nil {
			return nil, err
		}
		colorSpace = data.ColorSpace
		if colorSpace == "" {
			colorSpace = decoder.ColorSpace()
		}
		decodeApplied = false
		iccApplied = false

	case image.FilterJPX:
		// JPEG2000
		decoder, ok := d.decoders[image.FilterJPX]
		if !ok {
			return nil, errors.NotFoundf("image_decoder", "no decoder for filter: %s", data.Filter)
		}
		img, err = decoder.Decode(rawData)
		if err != nil {
			return nil, err
		}
		colorSpace = data.ColorSpace
		if colorSpace == "" {
			colorSpace = decoder.ColorSpace()
		}
		decodeApplied = false
		iccApplied = false

	case image.FilterJBIG2:
		// JBIG2
		decoder, ok := d.decoders[image.FilterJBIG2]
		if !ok {
			return nil, errors.NotFoundf("image_decoder", "no decoder for filter: %s", data.Filter)
		}
		if optionsDecoder, ok := decoder.(interface {
			DecodeWithOptions([]byte, jbig2.DecodeOptions) (stdimage.Image, error)
		}); ok {
			img, err = optionsDecoder.DecodeWithOptions(rawData, jbig2DecodeOptions(data))
		} else {
			img, err = decoder.Decode(rawData)
		}
		if err != nil {
			return nil, err
		}
		colorSpace = data.ColorSpace
		if colorSpace == "" {
			colorSpace = decoder.ColorSpace()
		}
		decodeApplied = false
		iccApplied = false

	case image.FilterFlate, image.FilterLZW:
		// Raw image data with Flate or LZW compression
		img, err = d.decodeRawImage(rawData, data, data.Decode)
		if err != nil {
			return nil, err
		}
		colorSpace = data.ColorSpace
		decodeApplied = true
		iccApplied = len(data.ICCProfile) > 0

	default:
		// Try raw decoding
		img, err = d.decodeRawImage(rawData, data, data.Decode)
		if err != nil {
			return nil, errors.Invalid("image_filter", fmt.Errorf("unsupported image filter: %s", data.Filter))
		}
		colorSpace = data.ColorSpace
		decodeApplied = true
		iccApplied = len(data.ICCProfile) > 0
	}

	// Apply decode array if present
	if !decodeApplied && len(data.Decode) > 0 && data.ColorSpace != image.ColorSpaceIndexed {
		img = applyDecode(img, data.Decode, data.BitsPerComponent)
	}

	if len(data.ICCProfile) > 0 && !iccApplied {
		img = applyICCToneCurve(img, data.ICCProfile, data.ICCComponents)
	}

	// Create result image
	result := NewJPEGImage(img, colorSpace, data.BitsPerComponent)

	// Apply mask if present
	if data.Mask != nil {
		result.SetMask(data.Mask)
	}

	return result, nil
}

func shouldDecodeDeviceCMYKDCTWithPopplerLine(data *image.ImageData) bool {
	// System Poppler/libjpeg matches the Splash line conversion for DeviceCMYK
	// DCT images in the 2nd corpus; keep it enabled unless explicitly disabled
	// for diagnostics.
	popplerLineEnabled := os.Getenv(disableDCTDeviceCMYKPopplerLineEnv) != "1"
	return popplerLineEnabled &&
		data != nil &&
		data.Filter == image.FilterDCT &&
		data.ColorSpace == image.ColorSpaceDeviceCMYK &&
		data.BitsPerComponent == 8 &&
		len(data.Decode) == 0 &&
		len(data.ICCProfile) == 0
}

func jbig2DecodeOptions(data *image.ImageData) jbig2.DecodeOptions {
	opts := jbig2.DecodeOptions{
		Width:  data.Width,
		Height: data.Height,
	}
	if data == nil || data.DecodeParms == nil {
		return opts
	}
	if globals, ok := decodeParmsBytes(data.DecodeParms, "JBIG2Globals"); ok {
		opts.Globals = globals
	}
	return opts
}

func decodeParmsBytes(params map[string]interface{}, key string) ([]byte, bool) {
	for _, candidate := range []string{key, "/" + key} {
		value, ok := params[candidate]
		if !ok {
			continue
		}
		switch typed := value.(type) {
		case []byte:
			return typed, true
		case string:
			return []byte(typed), true
		}
	}
	return nil, false
}

// decompress decompresses image data based on the filter.
func (d *Decoder) decompress(data []byte, filter image.ImageFilter, parms map[string]interface{}) ([]byte, error) {
	return d.decompressWithHint(data, filter, parms, 0)
}

func expectedRawImageDecompressedBytes(data *image.ImageData) int {
	if data == nil || data.Width <= 0 || data.Height <= 0 || data.BitsPerComponent <= 0 {
		return 0
	}
	comps := 0
	switch data.ColorSpace {
	case image.ColorSpaceDeviceGray, image.ColorSpaceIndexed, image.ColorSpaceCalGray, image.ColorSpaceSeparation:
		comps = 1
	case image.ColorSpaceDeviceRGB, image.ColorSpaceCalRGB, image.ColorSpaceLab:
		comps = 3
	case image.ColorSpaceDeviceCMYK:
		comps = 4
	case image.ColorSpaceICCBased:
		comps = data.ICCComponents
	}
	if comps <= 0 {
		return 0
	}
	rowBits := int64(data.Width) * int64(comps) * int64(data.BitsPerComponent)
	rowBytes := (rowBits + 7) / 8
	total := rowBytes * int64(data.Height)
	if total <= 0 || total > maxImageDecompressedBytes {
		return 0
	}
	return int(total)
}

func (d *Decoder) decompressWithHint(data []byte, filter image.ImageFilter, parms map[string]interface{}, sizeHint int) ([]byte, error) {
	switch filter {
	case image.FilterFlate:
		fd := &pdfstream.FlateDecoder{}
		fd.SetMaxDecompressedBytes(maxImageDecompressedBytes)
		if sizeHint > 0 {
			fd.SetExactDecodeSizeHint(sizeHint)
		}
		output, err := fd.Decode(data)
		if err != nil {
			return nil, errors.Invalid("image_decompress", err)
		}
		return output, nil

	case image.FilterLZW:
		// LZW decoding (simplified)
		return d.decodeLZW(data)

	case image.FilterASCIIHex:
		return hex.DecodeString(string(data))

	case image.FilterASCII85:
		return d.decodeASCII85(data)

	default:
		return data, nil
	}
}

const (
	maxImageDecompressedBytes = 256 << 20 // 256 MiB ceiling against zip-bomb decompression
	maxRawImagePixels         = 1 << 28   // 268M pixels (~1 GiB RGBA ceiling)
)

func (d *Decoder) decompressWithZlib(data []byte) ([]byte, error) {
	fd := &pdfstream.FlateDecoder{}
	fd.SetMaxDecompressedBytes(maxImageDecompressedBytes)
	out, err := fd.Decode(data)
	if err != nil {
		return nil, errors.Invalid("image_decompress", err)
	}
	return out, nil
}

func (d *Decoder) decompressWithFlate(data []byte) ([]byte, error) {
	return d.decompressWithZlib(data)
}

// decodeRawImage decodes raw image data (non-JPEG).
func (d *Decoder) decodeRawImage(data []byte, imgData *image.ImageData, decode []float64) (stdimage.Image, error) {
	width := imgData.Width
	height := imgData.Height
	bpc := imgData.BitsPerComponent
	cs := imgData.ColorSpace

	if width <= 0 || height <= 0 {
		return nil, errors.Invalid("image_dimensions", fmt.Errorf("invalid raw image dimensions %dx%d", width, height))
	}
	if int64(width)*int64(height) > maxRawImagePixels {
		return nil, errors.Invalid("image_dimensions", fmt.Errorf("raw image dimensions %dx%d exceed safety limit", width, height))
	}
	switch bpc {
	case 1, 2, 4, 8, 16:
	default:
		return nil, errors.Invalid("image_bpc", fmt.Errorf("unsupported bits per component: %d", bpc))
	}

	// Calculate bytes per row
	var bytesPerPixel int
	switch cs {
	case image.ColorSpaceDeviceGray:
		bytesPerPixel = 1
	case image.ColorSpaceDeviceRGB:
		bytesPerPixel = 3
	case image.ColorSpaceCalRGB:
		bytesPerPixel = 3
	case image.ColorSpaceDeviceCMYK:
		bytesPerPixel = 4
	case image.ColorSpaceIndexed:
		bytesPerPixel = 1
	case image.ColorSpaceSeparation:
		bytesPerPixel = 1
	default:
		bytesPerPixel = 3 // Default to RGB
	}

	rowBits := int64(width) * int64(bytesPerPixel) * int64(bpc)
	bytesPerRow64 := (rowBits + 7) / 8
	expectedBytes := bytesPerRow64 * int64(height)
	if bytesPerRow64 <= 0 || expectedBytes < 0 || expectedBytes > int64(len(data)) {
		return nil, errors.Invalid("image_data", fmt.Errorf("insufficient data: expected %d bytes, got %d", expectedBytes, len(data)))
	}
	bytesPerRow := int(bytesPerRow64)

	// Create image based on color space
	switch cs {
	case image.ColorSpaceDeviceGray:
		return d.decodeGrayImage(data, width, height, bpc, bytesPerRow, decode, imgData.ICCProfile)

	case image.ColorSpaceDeviceRGB:
		if transform, ok := newPopplerRGBICCTransform(imgData); ok {
			rgba, err := d.decodeRGBImage(data, width, height, bpc, bytesPerRow, decode, nil)
			if err != nil {
				return nil, err
			}
			return &postScaleICCRGBImage{RGBA: rgba, transform: transform}, nil
		}
		return d.decodeRGBImage(data, width, height, bpc, bytesPerRow, decode, imgData.ICCProfile)

	case image.ColorSpaceCalRGB:
		return d.decodeMappedRGBImage(data, width, height, bpc, bytesPerRow, decode, imgData.ColorMapper)

	case image.ColorSpaceDeviceCMYK:
		return d.decodeCMYKImage(data, width, height, bpc, bytesPerRow, decode, imgData.ICCProfile, imgData.CMYKConversionMode)

	case image.ColorSpaceIndexed:
		return d.decodeIndexedImage(
			data,
			width,
			height,
			bpc,
			bytesPerRow,
			imgData.IndexedBase,
			imgData.IndexedLookup,
			imgData.ICCProfile,
			decode,
			imgData.CMYKConversionMode,
		)

	case image.ColorSpaceSeparation:
		return d.decodeSeparationImage(data, width, height, bpc, bytesPerRow, decode, imgData.ColorMapper)

	default:
		return nil, errors.Invalid("colorspace", fmt.Errorf("unsupported color space: %s", cs))
	}
}

func (d *Decoder) decodeMappedRGBImage(
	data []byte,
	width, height, bpc, bytesPerRow int,
	decode []float64,
	mapper image.ColorMapper,
) (*stdimage.RGBA, error) {
	if mapper == nil {
		return nil, errors.Invalid("mapped_rgb_mapper", fmt.Errorf("missing mapped RGB image color mapper"))
	}
	if mapper.GetNumComponents() != 3 {
		return nil, errors.Invalid("mapped_rgb_mapper", fmt.Errorf("unsupported mapped RGB component count: %d", mapper.GetNumComponents()))
	}

	img := stdimage.NewRGBA(stdimage.Rect(0, 0, width, height))
	pix := img.Pix
	stride := img.Stride
	maxValue := rawImageComponentMaxValue(bpc)
	if maxValue <= 0 {
		return nil, errors.Invalid("mapped_rgb_bpc", fmt.Errorf("unsupported mapped RGB bits per component: %d", bpc))
	}

	for y := 0; y < height; y++ {
		rowStart := y * bytesPerRow
		dstRow := y * stride
		bitOffset := 0
		for x := 0; x < width; x++ {
			var components [3]float64
			if bpc == 8 {
				idx := rowStart + x*3
				if idx+2 >= len(data) {
					break
				}
				components[0] = decodeSample(float64(data[idx]), decode, 0, maxValue, false) / maxValue
				components[1] = decodeSample(float64(data[idx+1]), decode, 1, maxValue, false) / maxValue
				components[2] = decodeSample(float64(data[idx+2]), decode, 2, maxValue, false) / maxValue
			} else {
				for c := 0; c < 3; c++ {
					value := float64(readRawImageComponent(data, rowStart, bitOffset, bpc))
					components[c] = decodeSample(value, decode, c, maxValue, false) / maxValue
					bitOffset += bpc
				}
			}

			rgba := mapper.ConvertToRGBA(components[:])
			dst := dstRow + x*4
			pix[dst] = rgba.R
			pix[dst+1] = rgba.G
			pix[dst+2] = rgba.B
			pix[dst+3] = rgba.A
		}
	}

	return img, nil
}

type separationImageColorMapper interface {
	ConvertImageTintToRGBA(float64) color.RGBA
}

func (d *Decoder) decodeSeparationImage(
	data []byte,
	width, height, bpc, bytesPerRow int,
	decode []float64,
	mapper image.ColorMapper,
) (*stdimage.RGBA, error) {
	if mapper == nil {
		return nil, errors.Invalid("separation_mapper", fmt.Errorf("missing Separation image color mapper"))
	}
	if mapper.GetNumComponents() != 1 {
		return nil, errors.Invalid("separation_mapper", fmt.Errorf("unsupported Separation component count: %d", mapper.GetNumComponents()))
	}

	img := stdimage.NewRGBA(stdimage.Rect(0, 0, width, height))
	pix := img.Pix
	stride := img.Stride
	maxValue := rawImageComponentMaxValue(bpc)
	if maxValue <= 0 {
		return nil, errors.Invalid("separation_bpc", fmt.Errorf("unsupported Separation bits per component: %d", bpc))
	}

	imageMapper, hasImageMapper := mapper.(separationImageColorMapper)
	convertTint := func(tint float64) color.RGBA {
		if hasImageMapper {
			return imageMapper.ConvertImageTintToRGBA(tint)
		}
		return mapper.ConvertToRGBA([]float64{tint})
	}

	// Precompute LUT for bpc <= 8 so TintTransform evaluates at most 256 times per image.
	if bpc <= 8 {
		levels := 1 << bpc
		var lut [256]color.RGBA
		for s := 0; s < levels; s++ {
			sample := decodeSample(float64(s), decode, 0, maxValue, false)
			lut[s] = convertTint(sample / maxValue)
		}
		if bpc == 8 {
			for y := 0; y < height; y++ {
				rowStart := y * bytesPerRow
				dstRow := y * stride
				rowEnd := rowStart + width
				if rowEnd > len(data) {
					rowEnd = len(data)
				}
				for x := 0; x < rowEnd-rowStart; x++ {
					rgba := lut[data[rowStart+x]]
					dst := dstRow + x*4
					pix[dst] = rgba.R
					pix[dst+1] = rgba.G
					pix[dst+2] = rgba.B
					pix[dst+3] = rgba.A
				}
			}
			return img, nil
		}
		for y := 0; y < height; y++ {
			rowStart := y * bytesPerRow
			dstRow := y * stride
			bitOffset := 0
			for x := 0; x < width; x++ {
				rgba := lut[readRawImageComponent(data, rowStart, bitOffset, bpc)]
				bitOffset += bpc
				dst := dstRow + x*4
				pix[dst] = rgba.R
				pix[dst+1] = rgba.G
				pix[dst+2] = rgba.B
				pix[dst+3] = rgba.A
			}
		}
		return img, nil
	}

	for y := 0; y < height; y++ {
		rowStart := y * bytesPerRow
		dstRow := y * stride
		bitOffset := 0
		for x := 0; x < width; x++ {
			sample := float64(readRawImageComponent(data, rowStart, bitOffset, bpc))
			bitOffset += bpc
			sample = decodeSample(sample, decode, 0, maxValue, false)
			rgba := convertTint(sample / maxValue)
			dst := dstRow + x*4
			pix[dst] = rgba.R
			pix[dst+1] = rgba.G
			pix[dst+2] = rgba.B
			pix[dst+3] = rgba.A
		}
	}

	return img, nil
}

// BuildIndexedPaletteRGB precomputes the exact 256-entry RGB palette for an
// Indexed color space (DeviceGray, DeviceRGB, or DeviceCMYK base), folding
// decode-array mapping, palette clamping, ICC tone curves, and Poppler's
// CMYK->RGB conversion out of the per-pixel loop.
func BuildIndexedPaletteRGB(
	bpc int,
	base image.ColorSpace,
	lookup []byte,
	iccProfile []byte,
	decode []float64,
	cmykConversionMode string,
) ([256][3]byte, error) {
	var palette [256][3]byte
	if len(lookup) == 0 {
		return palette, errors.Invalid("indexed_lookup", fmt.Errorf("empty indexed lookup table"))
	}
	if bpc <= 0 || bpc > 8 {
		return palette, errors.Invalid("indexed_bpc", fmt.Errorf("unsupported indexed bits per component: %d", bpc))
	}

	components := 0
	switch base {
	case image.ColorSpaceDeviceGray:
		components = 1
	case image.ColorSpaceDeviceRGB:
		components = 3
	case image.ColorSpaceDeviceCMYK:
		components = 4
	default:
		return palette, errors.Invalid("indexed_base", fmt.Errorf("unsupported indexed base colorspace: %s", base))
	}
	if len(lookup) < components {
		return palette, errors.Invalid("indexed_lookup", fmt.Errorf("indexed lookup is smaller than one palette entry"))
	}

	maxPaletteIndex := len(lookup)/components - 1
	maxValue := float64((uint64(1) << uint(bpc)) - 1)
	curves, _ := parseICCChannelCurves(iccProfile, components)

	var cmykPaletteRGB [][3]uint8
	if base == image.ColorSpaceDeviceCMYK {
		cmykPaletteRGB = lookupCMYKIndexedLUT023(lookup)
	}
	// Poppler's SplashOutputDev builds one-component image lookup tables with
	// GfxImageColorMap::getRGB(), not the direct DeviceCMYK getRGBLine path.
	usePopplerIndexedCMYKLookup := base == image.ColorSpaceDeviceCMYK &&
		cmykConversionMode == image.CMYKConversionModeDefault &&
		len(iccProfile) == 0

	numSampleValues := 1 << uint(bpc)
	for raw := 0; raw < numSampleValues; raw++ {
		idx := raw
		if len(decode) >= 2 {
			idx = int(decodeSample(float64(idx), decode, 0, maxValue, true))
		}
		if idx > maxPaletteIndex {
			idx = maxPaletteIndex
		}
		if idx < 0 {
			idx = 0
		}
		baseIdx := idx * components
		switch components {
		case 1:
			v := applyCurvesToByte(lookup[baseIdx], 0, curves)
			palette[raw] = [3]byte{v, v, v}
		case 3:
			r := applyCurvesToByte(lookup[baseIdx], 0, curves)
			g := applyCurvesToByte(lookup[baseIdx+1], 1, curves)
			b := applyCurvesToByte(lookup[baseIdx+2], 2, curves)
			palette[raw] = [3]byte{r, g, b}
		case 4:
			if cmykPaletteRGB != nil && idx < len(cmykPaletteRGB) {
				rgb := cmykPaletteRGB[idx]
				palette[raw] = [3]byte{rgb[0], rgb[1], rgb[2]}
			} else {
				c := applyCurvesToByte(lookup[baseIdx], 0, curves)
				m := applyCurvesToByte(lookup[baseIdx+1], 1, curves)
				yComp := applyCurvesToByte(lookup[baseIdx+2], 2, curves)
				k := applyCurvesToByte(lookup[baseIdx+3], 3, curves)
				var rgba color.RGBA
				if usePopplerIndexedCMYKLookup {
					rgba = colorspace.ConvertDeviceCMYKToRGBA([]float64{
						float64(c) / 255.0,
						float64(m) / 255.0,
						float64(yComp) / 255.0,
						float64(k) / 255.0,
					})
				} else {
					rgba = convertCMYKToRGBA(c, m, yComp, k, cmykConversionMode)
				}
				palette[raw] = [3]byte{rgba.R, rgba.G, rgba.B}
			}
		}
	}
	return palette, nil
}

// HasIdentityOrNoICCToneCurve reports whether applying iccProfile to an
// 8-bit image with the given component count is mathematically a strict
// byte-for-byte identity mapping (either no curves or every 0..255 byte maps
// to itself on every channel).
func HasIdentityOrNoICCToneCurve(iccProfile []byte, components int) bool {
	if len(iccProfile) == 0 || components <= 0 {
		return true
	}
	curves, ok := parseICCChannelCurves(iccProfile, components)
	if !ok || len(curves) == 0 {
		return true
	}
	for ch := 0; ch < components; ch++ {
		if ch >= len(curves) || curves[ch] == nil {
			continue
		}
		curve := curves[ch]
		for v := 1; v < 255; v++ {
			if applyCurveToByte(byte(v), curve) != byte(v) {
				return false
			}
		}
	}
	return true
}

func (d *Decoder) decodeIndexedImage(
	data []byte,
	width, height, bpc, bytesPerRow int,
	base image.ColorSpace,
	lookup []byte,
	iccProfile []byte,
	decode []float64,
	cmykConversionMode string,
) (*stdimage.RGBA, error) {
	paletteRGB, err := BuildIndexedPaletteRGB(bpc, base, lookup, iccProfile, decode, cmykConversionMode)
	if err != nil {
		return nil, err
	}

	sampleMask := uint8((uint64(1) << uint(bpc)) - 1)
	numSampleValues := 1 << uint(bpc)
	var paletteRGBA [256][4]byte
	for raw := 0; raw < numSampleValues; raw++ {
		rgb := paletteRGB[raw]
		paletteRGBA[raw] = [4]byte{rgb[0], rgb[1], rgb[2], 255}
	}

	img := stdimage.NewRGBA(stdimage.Rect(0, 0, width, height))
	pix := img.Pix
	stride := img.Stride

	if bpc == 8 {
		for y := 0; y < height; y++ {
			rowStart := y * bytesPerRow
			dstRow := pix[y*stride : y*stride+width*4]
			avail := len(data) - rowStart
			if avail > width {
				avail = width
			}
			di := 0
			if avail > 0 {
				srcRow := data[rowStart : rowStart+avail]
				for x := 0; x < avail; x++ {
					entry := paletteRGBA[srcRow[x]]
					dstRow[di] = entry[0]
					dstRow[di+1] = entry[1]
					dstRow[di+2] = entry[2]
					dstRow[di+3] = entry[3]
					di += 4
				}
			}
			if avail < width {
				zeroEntry := paletteRGBA[0]
				start := avail
				if start < 0 {
					start = 0
				}
				for x := start; x < width; x++ {
					dstRow[di] = zeroEntry[0]
					dstRow[di+1] = zeroEntry[1]
					dstRow[di+2] = zeroEntry[2]
					dstRow[di+3] = zeroEntry[3]
					di += 4
				}
			}
		}
		return img, nil
	}

	for y := 0; y < height; y++ {
		rowStart := y * bytesPerRow
		dstRow := pix[y*stride : y*stride+width*4]
		bitOffset := 0
		di := 0
		for x := 0; x < width; x++ {
			byteOffset := bitOffset >> 3
			bitShift := 8 - bpc - (bitOffset & 7)
			if bitShift < 0 {
				bitShift = 0
			}
			byteIdx := rowStart + byteOffset
			raw := 0
			if byteIdx < len(data) {
				raw = int((data[byteIdx] >> bitShift) & sampleMask)
			}
			entry := paletteRGBA[raw]
			dstRow[di] = entry[0]
			dstRow[di+1] = entry[1]
			dstRow[di+2] = entry[2]
			dstRow[di+3] = entry[3]
			di += 4
			bitOffset += bpc
		}
	}

	return img, nil
}

// decodeGrayImage decodes a grayscale image.
func (d *Decoder) decodeGrayImage(
	data []byte, width, height, bpc, bytesPerRow int, decode []float64, iccProfile []byte,
) (*stdimage.Gray, error) {
	img := stdimage.NewGray(stdimage.Rect(0, 0, width, height))
	pix := img.Pix
	stride := img.Stride
	curve, _ := parseICCFirstCurve(iccProfile, 1)

	if bpc == 8 {
		if len(decode) == 0 && curve == nil {
			for y := 0; y < height; y++ {
				rowStart := y * bytesPerRow
				rowEnd := rowStart + width
				if rowEnd > len(data) {
					rowEnd = len(data)
				}
				if rowEnd > rowStart {
					copy(pix[y*stride:], data[rowStart:rowEnd])
				}
			}
			return img, nil
		}
		var lut [256]byte
		for i := 0; i < 256; i++ {
			value := decodeSample(float64(i), decode, 0, 255.0, false)
			v := scaleSampleToByte(value, 255.0)
			if curve != nil {
				v = applyCurveToByte(v, curve)
			}
			lut[i] = v
		}
		for y := 0; y < height; y++ {
			rowStart := y * bytesPerRow
			dstRow := y * stride
			rowEnd := rowStart + width
			if rowEnd > len(data) {
				rowEnd = len(data)
			}
			for x := 0; x < rowEnd-rowStart; x++ {
				pix[dstRow+x] = lut[data[rowStart+x]]
			}
		}
	} else {
		// Precompute sample->byte LUT for all bit depths (1/2/4/16 and uncommon bpc)
		// to eliminate per-pixel float decodeSample + scaleSampleToByte + ICC calls.
		maxValue := rawImageComponentMaxValue(bpc)
		lutLen := 256
		if bpc > 0 && bpc < 8 {
			lutLen = 1 << uint(bpc)
		}
		var lut [256]byte
		for i := 0; i < lutLen; i++ {
			value := decodeSample(float64(i), decode, 0, maxValue, false)
			v := scaleSampleToByte(value, maxValue)
			if curve != nil {
				v = applyCurveToByte(v, curve)
			}
			lut[i] = v
		}
		switch bpc {
		case 1, 2, 4:
			mask := byte((1 << uint(bpc)) - 1)
			for y := 0; y < height; y++ {
				rowStart := y * bytesPerRow
				dstRow := y * stride
				bitOffset := 0
				for x := 0; x < width; x++ {
					byteIdx := rowStart + (bitOffset >> 3)
					var sample byte
					if byteIdx < len(data) {
						sample = (data[byteIdx] >> uint(8-bpc-(bitOffset&7))) & mask
					}
					pix[dstRow+x] = lut[sample]
					bitOffset += bpc
				}
			}
		case 16:
			for y := 0; y < height; y++ {
				rowStart := y * bytesPerRow
				dstRow := y * stride
				for x := 0; x < width; x++ {
					byteIdx := rowStart + x*2
					var sample byte
					if byteIdx < len(data) {
						sample = data[byteIdx]
					}
					pix[dstRow+x] = lut[sample]
				}
			}
		default:
			for y := 0; y < height; y++ {
				rowStart := y * bytesPerRow
				dstRow := y * stride
				bitOffset := 0
				for x := 0; x < width; x++ {
					sample := readRawImageComponent(data, rowStart, bitOffset, bpc)
					pix[dstRow+x] = lut[sample]
					bitOffset += bpc
				}
			}
		}
	}

	return img, nil
}

// decodeRGBImage decodes an RGB image.
func (d *Decoder) decodeRGBImage(
	data []byte, width, height, bpc, bytesPerRow int, decode []float64, iccProfile []byte,
) (*stdimage.RGBA, error) {
	img := stdimage.NewRGBA(stdimage.Rect(0, 0, width, height))
	pix := img.Pix
	stride := img.Stride
	curves, _ := parseICCChannelCurves(iccProfile, 3)

	if bpc == 8 {
		if len(decode) == 0 && len(curves) == 0 {
			for y := 0; y < height; y++ {
				rowStart := y * bytesPerRow
				dstRow := y * stride
				for x := 0; x < width; x++ {
					idx := rowStart + x*3
					if idx+2 >= len(data) {
						break
					}
					dst := dstRow + x*4
					pix[dst] = data[idx]
					pix[dst+1] = data[idx+1]
					pix[dst+2] = data[idx+2]
					pix[dst+3] = 255
				}
			}
			return img, nil
		}
		var lut [3][256]byte
		for ch := 0; ch < 3; ch++ {
			for i := 0; i < 256; i++ {
				v := scaleSampleToByte(decodeSample(float64(i), decode, ch, 255.0, false), 255.0)
				lut[ch][i] = applyCurvesToByte(v, ch, curves)
			}
		}
		for y := 0; y < height; y++ {
			rowStart := y * bytesPerRow
			dstRow := y * stride
			for x := 0; x < width; x++ {
				idx := rowStart + x*3
				if idx+2 >= len(data) {
					break
				}
				dst := dstRow + x*4
				pix[dst] = lut[0][data[idx]]
				pix[dst+1] = lut[1][data[idx+1]]
				pix[dst+2] = lut[2][data[idx+2]]
				pix[dst+3] = 255
			}
		}
	} else {
		// Precompute per-channel sample->byte LUTs for non-8-bit RGB images
		// (1/2/4/16-bit and uncommon bpc).
		maxValue := rawImageComponentMaxValue(bpc)
		lutLen := 256
		if bpc > 0 && bpc < 8 {
			lutLen = 1 << uint(bpc)
		}
		var lut [3][256]byte
		for ch := 0; ch < 3; ch++ {
			for i := 0; i < lutLen; i++ {
				value := decodeSample(float64(i), decode, ch, maxValue, false)
				v := scaleSampleToByte(value, maxValue)
				lut[ch][i] = applyCurvesToByte(v, ch, curves)
			}
		}
		switch bpc {
		case 1, 2, 4:
			mask := byte((1 << uint(bpc)) - 1)
			readSubByte := func(rowStart, bitOffset int) byte {
				byteIdx := rowStart + (bitOffset >> 3)
				if byteIdx >= len(data) {
					return 0
				}
				return (data[byteIdx] >> uint(8-bpc-(bitOffset&7))) & mask
			}
			for y := 0; y < height; y++ {
				rowStart := y * bytesPerRow
				dstRow := y * stride
				bitOffset := 0
				for x := 0; x < width; x++ {
					rs := readSubByte(rowStart, bitOffset)
					bitOffset += bpc
					gs := readSubByte(rowStart, bitOffset)
					bitOffset += bpc
					bs := readSubByte(rowStart, bitOffset)
					bitOffset += bpc
					dst := dstRow + x*4
					pix[dst] = lut[0][rs]
					pix[dst+1] = lut[1][gs]
					pix[dst+2] = lut[2][bs]
					pix[dst+3] = 255
				}
			}
		case 16:
			for y := 0; y < height; y++ {
				rowStart := y * bytesPerRow
				dstRow := y * stride
				for x := 0; x < width; x++ {
					baseIdx := rowStart + x*6
					var rs, gs, bs byte
					if baseIdx < len(data) {
						rs = data[baseIdx]
					}
					if baseIdx+2 < len(data) {
						gs = data[baseIdx+2]
					}
					if baseIdx+4 < len(data) {
						bs = data[baseIdx+4]
					}
					dst := dstRow + x*4
					pix[dst] = lut[0][rs]
					pix[dst+1] = lut[1][gs]
					pix[dst+2] = lut[2][bs]
					pix[dst+3] = 255
				}
			}
		default:
			for y := 0; y < height; y++ {
				rowStart := y * bytesPerRow
				dstRow := y * stride
				bitOffset := 0
				for x := 0; x < width; x++ {
					rs := readRawImageComponent(data, rowStart, bitOffset, bpc)
					bitOffset += bpc
					gs := readRawImageComponent(data, rowStart, bitOffset, bpc)
					bitOffset += bpc
					bs := readRawImageComponent(data, rowStart, bitOffset, bpc)
					bitOffset += bpc
					dst := dstRow + x*4
					pix[dst] = lut[0][rs]
					pix[dst+1] = lut[1][gs]
					pix[dst+2] = lut[2][bs]
					pix[dst+3] = 255
				}
			}
		}
	}

	return img, nil
}

// decodeCMYKImage decodes a CMYK image.
func (d *Decoder) decodeCMYKImage(
	data []byte, width, height, bpc, bytesPerRow int, decode []float64, iccProfile []byte, cmykConversionMode string,
) (*stdimage.RGBA, error) {
	img := stdimage.NewRGBA(stdimage.Rect(0, 0, width, height))
	pix := img.Pix
	stride := img.Stride
	curves, _ := parseICCChannelCurves(iccProfile, 4)

	if bpc == 8 {
		var lut [4][256]byte
		hasTransform := len(decode) > 0 || len(curves) > 0
		if hasTransform {
			for ch := 0; ch < 4; ch++ {
				for i := 0; i < 256; i++ {
					v := scaleSampleToByte(decodeSample(float64(i), decode, ch, 255.0, false), 255.0)
					lut[ch][i] = applyCurvesToByte(v, ch, curves)
				}
			}
		}
		// Direct 8-bit CMYK
		for y := 0; y < height; y++ {
			rowStart := y * bytesPerRow
			dstRow := y * stride
			for x := 0; x < width; x++ {
				idx := rowStart + x*4
				if idx+3 >= len(data) {
					break
				}
				var cByte, mByte, yByte, kByte byte
				if hasTransform {
					cByte = lut[0][data[idx]]
					mByte = lut[1][data[idx+1]]
					yByte = lut[2][data[idx+2]]
					kByte = lut[3][data[idx+3]]
				} else {
					cByte = data[idx]
					mByte = data[idx+1]
					yByte = data[idx+2]
					kByte = data[idx+3]
				}
				rgba := convertCMYKToRGBA(cByte, mByte, yByte, kByte, cmykConversionMode)
				dst := dstRow + x*4
				pix[dst] = rgba.R
				pix[dst+1] = rgba.G
				pix[dst+2] = rgba.B
				pix[dst+3] = rgba.A
			}
		}
	} else {
		// Precompute per-channel sample->byte LUTs for non-8-bit CMYK images.
		maxValue := rawImageComponentMaxValue(bpc)
		lutLen := 256
		if bpc > 0 && bpc < 8 {
			lutLen = 1 << uint(bpc)
		}
		var lut [4][256]byte
		for ch := 0; ch < 4; ch++ {
			for i := 0; i < lutLen; i++ {
				value := decodeSample(float64(i), decode, ch, maxValue, false)
				v := scaleSampleToByte(value, maxValue)
				lut[ch][i] = applyCurvesToByte(v, ch, curves)
			}
		}
		switch bpc {
		case 1, 2, 4:
			mask := byte((1 << uint(bpc)) - 1)
			readSubByte := func(rowStart, bitOffset int) byte {
				byteIdx := rowStart + (bitOffset >> 3)
				if byteIdx >= len(data) {
					return 0
				}
				return (data[byteIdx] >> uint(8-bpc-(bitOffset&7))) & mask
			}
			for y := 0; y < height; y++ {
				rowStart := y * bytesPerRow
				dstRow := y * stride
				bitOffset := 0
				for x := 0; x < width; x++ {
					cs := readSubByte(rowStart, bitOffset)
					bitOffset += bpc
					ms := readSubByte(rowStart, bitOffset)
					bitOffset += bpc
					ys := readSubByte(rowStart, bitOffset)
					bitOffset += bpc
					ks := readSubByte(rowStart, bitOffset)
					bitOffset += bpc
					rgba := convertCMYKToRGBA(lut[0][cs], lut[1][ms], lut[2][ys], lut[3][ks], cmykConversionMode)
					dst := dstRow + x*4
					pix[dst] = rgba.R
					pix[dst+1] = rgba.G
					pix[dst+2] = rgba.B
					pix[dst+3] = rgba.A
				}
			}
		case 16:
			for y := 0; y < height; y++ {
				rowStart := y * bytesPerRow
				dstRow := y * stride
				for x := 0; x < width; x++ {
					baseIdx := rowStart + x*8
					var cs, ms, ys, ks byte
					if baseIdx < len(data) {
						cs = data[baseIdx]
					}
					if baseIdx+2 < len(data) {
						ms = data[baseIdx+2]
					}
					if baseIdx+4 < len(data) {
						ys = data[baseIdx+4]
					}
					if baseIdx+6 < len(data) {
						ks = data[baseIdx+6]
					}
					rgba := convertCMYKToRGBA(lut[0][cs], lut[1][ms], lut[2][ys], lut[3][ks], cmykConversionMode)
					dst := dstRow + x*4
					pix[dst] = rgba.R
					pix[dst+1] = rgba.G
					pix[dst+2] = rgba.B
					pix[dst+3] = rgba.A
				}
			}
		default:
			for y := 0; y < height; y++ {
				rowStart := y * bytesPerRow
				dstRow := y * stride
				bitOffset := 0
				for x := 0; x < width; x++ {
					cs := readRawImageComponent(data, rowStart, bitOffset, bpc)
					bitOffset += bpc
					ms := readRawImageComponent(data, rowStart, bitOffset, bpc)
					bitOffset += bpc
					ys := readRawImageComponent(data, rowStart, bitOffset, bpc)
					bitOffset += bpc
					ks := readRawImageComponent(data, rowStart, bitOffset, bpc)
					bitOffset += bpc
					rgba := convertCMYKToRGBA(lut[0][cs], lut[1][ms], lut[2][ys], lut[3][ks], cmykConversionMode)
					dst := dstRow + x*4
					pix[dst] = rgba.R
					pix[dst+1] = rgba.G
					pix[dst+2] = rgba.B
					pix[dst+3] = rgba.A
				}
			}
		}
	}

	return img, nil
}

// cmykToRGBA converts CMYK bytes to RGBA using the shared CMYK conversion model.
func cmykToRGBA(c, m, y, k uint8) color.RGBA {
	return colorspace.ConvertDeviceCMYKBytesToRGBA(c, m, y, k)
}

// ConvertCMYKToRGBA converts a single CMYK pixel using the active conversion mode.
func ConvertCMYKToRGBA(c, m, y, k uint8, mode string) color.RGBA {
	return convertCMYKToRGBA(c, m, y, k, mode)
}

func convertCMYKToRGBA(c, m, y, k uint8, mode string) color.RGBA {
	switch mode {
	case image.CMYKConversionModeSimpleSubtractive:
		return simpleCMYKToRGBA(c, m, y, k)
	case image.CMYKConversionModeHybrid75:
		return hybrid75CMYKToRGBA(c, m, y, k)
	case image.CMYKConversionModeStdlib:
		return stdlibCMYKToRGBA(c, m, y, k)
	case image.CMYKConversionModePoly8:
		return poly8CMYKToRGBA(c, m, y, k)
	case image.CMYKConversionModeLUT:
		// LUT mode is handled at palette level in decodeIndexedImage.
		// Fall back to poly8 for direct CMYK-to-RGBA calls without a palette context.
		return poly8CMYKToRGBA(c, m, y, k)
	default:
		return cmykToRGBA(c, m, y, k)
	}
}

func simpleCMYKToRGBA(c, m, y, k uint8) color.RGBA {
	cf := float64(c) / 255.0
	mf := float64(m) / 255.0
	yf := float64(y) / 255.0
	kf := float64(k) / 255.0

	return color.RGBA{
		R: uint8(math.Round((1.0 - cf) * (1.0 - kf) * 255.0)),
		G: uint8(math.Round((1.0 - mf) * (1.0 - kf) * 255.0)),
		B: uint8(math.Round((1.0 - yf) * (1.0 - kf) * 255.0)),
		A: 255,
	}
}

func stdlibCMYKToRGBA(c, m, y, k uint8) color.RGBA {
	converted := color.CMYK{C: c, M: m, Y: y, K: k}
	r, g, b, _ := converted.RGBA()
	return color.RGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: 255}
}

func hybrid75CMYKToRGBA(c, m, y, k uint8) color.RGBA {
	current := cmykToRGBA(c, m, y, k)
	simple := simpleCMYKToRGBA(c, m, y, k)
	return color.RGBA{
		R: blendChannel(current.R, simple.R, 0.75),
		G: blendChannel(current.G, simple.G, 0.75),
		B: blendChannel(current.B, simple.B, 0.75),
		A: 255,
	}
}

// poly8CMYKToRGBA converts CMYK to RGBA using an 8-term polynomial model fitted to match
// Poppler's DeviceCMYK rendering output. The formula captures cross-channel ink interactions
// (e.g. cyan ink's effect on blue channel) that are present in real ICC profile-based
// CMYK→RGB conversion but absent from the simple multiplicative model.
//
// Features: [1, C, M, Y, K, C*K, M*K, Y*K]
// R = (0.99412 - 1.01945*C + 0.09885*M + 0.00176*Y - 0.85751*K + 0.90037*C*K - 0.10026*M*K - 0.00469*Y*K) * 255
// G = (0.98816 - 0.32538*C - 0.73457*M + 0.00482*Y - 0.86602*K + 0.27482*C*K + 0.69371*M*K - 0.00605*Y*K) * 255
// B = (0.99914 - 0.10143*C - 0.33403*M - 0.97694*Y - 0.87181*K + 0.12979*C*K + 0.19228*M*K + 0.88703*Y*K) * 255
func poly8CMYKToRGBA(c, m, y, k uint8) color.RGBA {
	cf := float64(c) / 255.0
	mf := float64(m) / 255.0
	yf := float64(y) / 255.0
	kf := float64(k) / 255.0

	ck := cf * kf
	mk := mf * kf
	yk := yf * kf

	rf := 0.99412 - 1.01945*cf + 0.09885*mf + 0.00176*yf - 0.85751*kf + 0.90037*ck - 0.10026*mk - 0.00469*yk
	gf := 0.98816 - 0.32538*cf - 0.73457*mf + 0.00482*yf - 0.86602*kf + 0.27482*ck + 0.69371*mk - 0.00605*yk
	bf := 0.99914 - 0.10143*cf - 0.33403*mf - 0.97694*yf - 0.87181*kf + 0.12979*ck + 0.19228*mk + 0.88703*yk

	clamp := func(v float64) uint8 {
		v = math.Round(v * 255.0)
		if v < 0 {
			return 0
		}
		if v > 255 {
			return 255
		}
		return uint8(v)
	}

	return color.RGBA{R: clamp(rf), G: clamp(gf), B: clamp(bf), A: 255}
}

func blendChannel(current, target uint8, targetWeight float64) uint8 {
	if targetWeight <= 0 {
		return current
	}
	if targetWeight >= 1 {
		return target
	}
	value := (1-targetWeight)*float64(current) + targetWeight*float64(target)
	return uint8(math.Round(value))
}

func decodeSample(value float64, decode []float64, componentIndex int, maxValue float64, isIndexed bool) float64 {
	if len(decode) < 2*(componentIndex+1) || maxValue <= 0 {
		return value
	}

	dmin := decode[componentIndex*2]
	dmax := decode[componentIndex*2+1]

	var decoded float64
	if isIndexed {
		decoded = dmin + value*(dmax-dmin)/maxValue
	} else {
		decoded = maxValue*dmin + value*(dmax-dmin)
	}

	if decoded < 0 {
		return 0
	}
	if decoded > maxValue {
		return maxValue
	}

	if isIndexed {
		return math.Round(decoded)
	}

	return decoded
}

func rawImageComponentMaxValue(bpc int) float64 {
	if bpc <= 0 {
		return 0
	}
	if bpc > 8 {
		return 255
	}
	maxValue := (uint64(1) << uint(bpc)) - 1
	return float64(maxValue)
}

func readRawImageComponent(data []byte, rowStart, bitOffset, bpc int) uint8 {
	if bpc <= 0 {
		return 0
	}
	if bpc == 16 {
		byteIdx := rowStart + bitOffset/8
		if byteIdx >= 0 && byteIdx < len(data) {
			return data[byteIdx]
		}
		return 0
	}

	var sample uint32
	for i := 0; i < bpc; i++ {
		bitPos := bitOffset + i
		byteIdx := rowStart + bitPos/8
		sample <<= 1
		if byteIdx < 0 || byteIdx >= len(data) {
			continue
		}
		bitShift := 7 - (bitPos % 8)
		sample |= uint32((data[byteIdx] >> bitShift) & 1)
	}
	return uint8(sample)
}

func scaleSampleToByte(value float64, maxValue float64) uint8 {
	if maxValue <= 0 {
		return 0
	}
	return colorspace.ConvertComponentToByte(value / maxValue)
}

// decodeLZW decodes LZW compressed data.
func (d *Decoder) decodeLZW(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return []byte{}, nil
	}

	result, err := decodeLZWWithMSBAndLSBFallback(data, lzw.MSB, 8)
	if err == nil {
		return result, nil
	}

	result, fallbackErr := decodeLZWWithMSBAndLSBFallback(data, lzw.LSB, 8)
	if fallbackErr == nil {
		return result, nil
	}

	return nil, fmt.Errorf("LZW decompression failed (MSB: %v, LSB fallback: %v)", err, fallbackErr)
}

func decodeLZWWithMSBAndLSBFallback(data []byte, order lzw.Order, litWidth int) ([]byte, error) {
	if litWidth <= 0 || litWidth > 16 {
		return nil, fmt.Errorf("invalid LZW literal width: %d", litWidth)
	}

	reader := bytes.NewReader(data)
	lzwReader := lzw.NewReader(reader, order, litWidth)
	defer func() {
		_ = lzwReader.Close()
	}()

	result, err := io.ReadAll(io.LimitReader(lzwReader, maxImageDecompressedBytes+1))
	if err != nil {
		return nil, err
	}
	if len(result) > maxImageDecompressedBytes {
		return nil, errors.Invalid("image_decompress", fmt.Errorf("LZW stream exceeds safety limit (%d bytes)", maxImageDecompressedBytes))
	}
	return result, nil
}

// decodeASCII85 decodes ASCII85 encoded data.
func (d *Decoder) decodeASCII85(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("empty ASCII85 data")
	}
	normalized := normalizeASCII85Payload(data)
	if len(normalized) == 0 {
		return []byte{}, nil
	}

	cleaned, err := decodeASCII85Strict(normalized)
	if err == nil {
		return cleaned, nil
	}

	return decodeASCII85Permissive(normalized)
}

func normalizeASCII85Payload(data []byte) []byte {
	trimmed := bytes.TrimSpace(data)
	trimmed = bytes.TrimPrefix(trimmed, []byte("<~"))
	trimmed = bytes.TrimSuffix(trimmed, []byte("~>"))
	return removeASCII85Whitespace(trimmed)
}

func removeASCII85Whitespace(data []byte) []byte {
	if len(data) == 0 {
		return data
	}

	out := make([]byte, 0, len(data))
	for _, b := range data {
		switch b {
		case ' ', '\t', '\r', '\n', '\f', '\v':
			continue
		default:
			out = append(out, b)
		}
	}
	return out
}

func decodeASCII85Strict(data []byte) ([]byte, error) {
	decoder := ascii85.NewDecoder(bytes.NewReader(data))
	decoded, err := io.ReadAll(io.LimitReader(decoder, maxImageDecompressedBytes+1))
	if err != nil {
		return nil, err
	}
	if len(decoded) > maxImageDecompressedBytes {
		return nil, errors.Invalid("image_decompress", fmt.Errorf("ASCII85 stream exceeds safety limit (%d bytes)", maxImageDecompressedBytes))
	}
	return decoded, nil
}

func decodeASCII85Permissive(data []byte) ([]byte, error) {
	initCap := (len(data) * 4) / 5
	if initCap > 16<<20 {
		initCap = 16 << 20
	}
	out := make([]byte, 0, initCap)
	var tuple uint32
	count := 0

	for _, b := range data {
		if b == '\n' || b == '\r' || b == '\t' || b == ' ' {
			continue
		}
		switch {
		case b == 'z':
			if count != 0 {
				continue
			}
			if len(out)+4 > maxImageDecompressedBytes {
				return nil, errors.Invalid("image_decompress", fmt.Errorf("ASCII85 stream exceeds safety limit (%d bytes)", maxImageDecompressedBytes))
			}
			out = append(out, 0, 0, 0, 0)
		case b < '!' || b > 'u':
			continue
		default:
			tuple = tuple*85 + uint32(b-'!')
			count++
			if count == 5 {
				if len(out)+4 > maxImageDecompressedBytes {
					return nil, errors.Invalid("image_decompress", fmt.Errorf("ASCII85 stream exceeds safety limit (%d bytes)", maxImageDecompressedBytes))
				}
				out = append(out, byte(tuple>>24), byte(tuple>>16), byte(tuple>>8), byte(tuple))
				tuple = 0
				count = 0
			}
		}
	}

	if count > 1 {
		if len(out)+count-1 > maxImageDecompressedBytes {
			return nil, errors.Invalid("image_decompress", fmt.Errorf("ASCII85 stream exceeds safety limit (%d bytes)", maxImageDecompressedBytes))
		}
		for i := count; i < 5; i++ {
			tuple = tuple*85 + 84
		}
		for i := 0; i < count-1; i++ {
			shift := uint(24 - 8*i)
			out = append(out, byte(tuple>>shift))
		}
	}

	if count == 1 {
		return nil, fmt.Errorf("invalid ASCII85 tail length: 1")
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("invalid ASCII85 input")
	}
	return out, nil
}

func applyICCToneCurve(img stdimage.Image, iccProfile []byte, components int) stdimage.Image {
	curves, ok := parseICCChannelCurves(iccProfile, components)
	if !ok {
		return img
	}
	return applyICCToneCurves(img, curves, components)
}

func applyICCToneCurves(img stdimage.Image, curves []func(float64) float64, components int) stdimage.Image {
	switch v := img.(type) {
	case *stdimage.Gray:
		if len(curves) == 0 || curves[0] == nil {
			return img
		}
		var lut [256]byte
		for i := 0; i < 256; i++ {
			lut[i] = applyCurveToByte(byte(i), curves[0])
		}
		for i, px := range v.Pix {
			v.Pix[i] = lut[px]
		}
		return v
	case *stdimage.RGBA:
		maxChannel := 3
		if components > 0 && components < 3 {
			maxChannel = components
		}
		var luts [3][256]byte
		var hasCurve [3]bool
		for j := 0; j < maxChannel && j < len(curves); j++ {
			if curves[j] == nil {
				continue
			}
			hasCurve[j] = true
			for i := 0; i < 256; i++ {
				luts[j][i] = applyCurveToByte(byte(i), curves[j])
			}
		}
		for i := 0; i+3 < len(v.Pix); i += 4 {
			if hasCurve[0] {
				v.Pix[i] = luts[0][v.Pix[i]]
			}
			if hasCurve[1] {
				v.Pix[i+1] = luts[1][v.Pix[i+1]]
			}
			if hasCurve[2] {
				v.Pix[i+2] = luts[2][v.Pix[i+2]]
			}
		}
		return v
	case *stdimage.YCbCr:
		if components > 0 && components != 3 {
			return img
		}
		bounds := v.Bounds()
		rgba := stdimage.NewRGBA(bounds)
		var luts [3][256]byte
		for j := 0; j < 3; j++ {
			if j < len(curves) && curves[j] != nil {
				for i := 0; i < 256; i++ {
					luts[j][i] = applyCurveToByte(byte(i), curves[j])
				}
			} else {
				for i := 0; i < 256; i++ {
					luts[j][i] = byte(i)
				}
			}
		}
		for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
			dstRow := (y - bounds.Min.Y) * rgba.Stride
			for x := bounds.Min.X; x < bounds.Max.X; x++ {
				yi := v.YOffset(x, y)
				ci := v.COffset(x, y)
				r, g, b := color.YCbCrToRGB(v.Y[yi], v.Cb[ci], v.Cr[ci])
				dst := dstRow + (x-bounds.Min.X)*4
				rgba.Pix[dst] = luts[0][r]
				rgba.Pix[dst+1] = luts[1][g]
				rgba.Pix[dst+2] = luts[2][b]
				rgba.Pix[dst+3] = 255
			}
		}
		return rgba
	default:
		return img
	}
}

func parseICCFirstCurve(profile []byte, components int) (func(float64) float64, bool) {
	curves, ok := parseICCChannelCurves(profile, components)
	if !ok || len(curves) == 0 || curves[0] == nil {
		return nil, false
	}
	return curves[0], true
}

func parseICCChannelCurves(profile []byte, components int) ([]func(float64) float64, bool) {
	const (
		tagHeaderStart = 128
		tagRecordSize  = 12
		minTagSize     = 8
	)

	if components == 3 && isSRGBICCProfile(profile) {
		return nil, false
	}

	if len(profile) < tagHeaderStart+4 {
		return nil, false
	}
	tagCount := int(binary.BigEndian.Uint32(profile[tagHeaderStart : tagHeaderStart+4]))
	if tagCount <= 0 {
		return nil, false
	}

	var tags [4][]byte
	switch components {
	case 1:
		tags = [4][]byte{{'g', 'T', 'R', 'C'}, {'k', 'T', 'R', 'C'}, {'r', 'T', 'R', 'C'}, {'b', 'T', 'R', 'C'}}
	case 3:
		tags = [4][]byte{{'r', 'T', 'R', 'C'}, {'g', 'T', 'R', 'C'}, {'b', 'T', 'R', 'C'}, nil}
	case 4:
		tags = [4][]byte{{'c', 'T', 'R', 'C'}, {'m', 'T', 'R', 'C'}, {'y', 'T', 'R', 'C'}, {'k', 'T', 'R', 'C'}}
	default:
		return nil, false
	}

	curves := make([]func(float64) float64, components)
	for i := 0; i < components; i++ {
		curve := parseICCOneCurve(profile, tagCount, tagHeaderStart, tagRecordSize, minTagSize, tags[i])
		curves[i] = curve
	}

	// For grayscale profiles, fallback to a general curve when channel curve is missing.
	if components == 1 && curves[0] == nil {
		curves[0] = parseICCOneCurve(profile, tagCount, tagHeaderStart, tagRecordSize, minTagSize, []byte("rTRC"))
	}
	if components == 3 {
		// If one channel misses its curve, fallback to green curve to keep behavior stable.
		shared := curves[1]
		if shared == nil {
			shared = parseICCOneCurve(profile, tagCount, tagHeaderStart, tagRecordSize, minTagSize, []byte("gTRC"))
		}
		for i := 0; i < 3; i++ {
			if curves[i] == nil {
				curves[i] = shared
			}
		}
	}

	hasCurve := false
	for _, curve := range curves {
		if curve != nil {
			hasCurve = true
			break
		}
	}
	if !hasCurve {
		return nil, false
	}

	return curves, true
}

func isSRGBICCProfile(profile []byte) bool {
	return bytes.Contains(profile, []byte("sRGB")) ||
		bytes.Contains(profile, []byte("IEC61966")) ||
		isSRGBEquivalentMatrixProfile(profile)
}

func isSRGBEquivalentMatrixProfile(profile []byte) bool {
	const (
		tagHeaderStart = 128
		tagRecordSize  = 12
	)
	if len(profile) < tagHeaderStart+4 {
		return false
	}
	if string(profile[16:20]) != "RGB " || string(profile[20:24]) != "XYZ " {
		return false
	}

	tagCount := int(binary.BigEndian.Uint32(profile[tagHeaderStart : tagHeaderStart+4]))
	if tagCount <= 0 {
		return false
	}

	rXYZ, ok := parseICCXYZTag(profile, tagCount, tagHeaderStart, tagRecordSize, []byte("rXYZ"))
	if !ok || !almostICCXYZ(rXYZ, [3]float64{0.43607, 0.22250, 0.01393}) {
		return false
	}
	gXYZ, ok := parseICCXYZTag(profile, tagCount, tagHeaderStart, tagRecordSize, []byte("gXYZ"))
	if !ok || !almostICCXYZ(gXYZ, [3]float64{0.38506, 0.71688, 0.09710}) {
		return false
	}
	bXYZ, ok := parseICCXYZTag(profile, tagCount, tagHeaderStart, tagRecordSize, []byte("bXYZ"))
	if !ok || !almostICCXYZ(bXYZ, [3]float64{0.14308, 0.06062, 0.71417}) {
		return false
	}
	wtpt, ok := parseICCXYZTag(profile, tagCount, tagHeaderStart, tagRecordSize, []byte("wtpt"))
	if !ok || !almostICCXYZ(wtpt, [3]float64{0.96420, 1.0, 0.82490}) {
		return false
	}

	return isSRGBParametricTRCTag(profile, tagCount, tagHeaderStart, tagRecordSize, []byte("rTRC")) &&
		isSRGBParametricTRCTag(profile, tagCount, tagHeaderStart, tagRecordSize, []byte("gTRC")) &&
		isSRGBParametricTRCTag(profile, tagCount, tagHeaderStart, tagRecordSize, []byte("bTRC"))
}

func parseICCXYZTag(profile []byte, tagCount, tagHeaderStart, tagRecordSize int, tagName []byte) ([3]float64, bool) {
	var xyz [3]float64
	data, ok := parseICCTagData(profile, tagCount, tagHeaderStart, tagRecordSize, 20, tagName)
	if !ok || string(data[0:4]) != "XYZ " {
		return xyz, false
	}
	xyz[0] = readS15Fixed16(data, 8)
	xyz[1] = readS15Fixed16(data, 12)
	xyz[2] = readS15Fixed16(data, 16)
	return xyz, true
}

func isSRGBParametricTRCTag(profile []byte, tagCount, tagHeaderStart, tagRecordSize int, tagName []byte) bool {
	data, ok := parseICCTagData(profile, tagCount, tagHeaderStart, tagRecordSize, 40, tagName)
	if !ok || string(data[0:4]) != "para" {
		return false
	}
	if int(binary.BigEndian.Uint16(data[8:10])) != 4 {
		return false
	}
	params := parseFixed16Array(data[12:])
	if len(params) < 7 {
		return false
	}
	expected := []float64{
		2.4,
		1.0 / 1.055,
		0.055 / 1.055,
		1.0 / 12.92,
		0.04045,
		0,
		0,
	}
	for i, want := range expected {
		if math.Abs(params[i]-want) > 8e-4 {
			return false
		}
	}
	return true
}

func parseICCTagData(profile []byte, tagCount, tagHeaderStart, tagRecordSize, minTagSize int, tagName []byte) ([]byte, bool) {
	for i := 0; i < tagCount; i++ {
		tagOffset := tagHeaderStart + 4 + i*tagRecordSize
		if tagOffset+tagRecordSize > len(profile) {
			return nil, false
		}
		if string(profile[tagOffset:tagOffset+4]) != string(tagName) {
			continue
		}
		dataOffset := int(binary.BigEndian.Uint32(profile[tagOffset+4 : tagOffset+8]))
		dataSize := int(binary.BigEndian.Uint32(profile[tagOffset+8 : tagOffset+12]))
		if dataOffset < 0 || dataSize < minTagSize || dataOffset+dataSize > len(profile) {
			return nil, false
		}
		return profile[dataOffset : dataOffset+dataSize], true
	}
	return nil, false
}

func almostICCXYZ(got, want [3]float64) bool {
	const tolerance = 8e-4
	for i := range got {
		if math.Abs(got[i]-want[i]) > tolerance {
			return false
		}
	}
	return true
}

func parseICCOneCurve(profile []byte, tagCount, tagHeaderStart, tagRecordSize, minTagSize int, tagName []byte) func(float64) float64 {
	if tagName == nil {
		return nil
	}
	for i := 0; i < tagCount; i++ {
		tagOffset := tagHeaderStart + 4 + i*tagRecordSize
		if tagOffset+tagRecordSize > len(profile) {
			return nil
		}

		if string(profile[tagOffset:tagOffset+4]) != string(tagName) {
			continue
		}

		dataOffset := int(binary.BigEndian.Uint32(profile[tagOffset+4 : tagOffset+8]))
		dataSize := int(binary.BigEndian.Uint32(profile[tagOffset+8 : tagOffset+12]))
		if dataOffset < 0 || dataSize < minTagSize || dataOffset+dataSize > len(profile) {
			return nil
		}

		data := profile[dataOffset : dataOffset+dataSize]
		return parseICCTypeCurve(data)
	}
	return nil
}

func parseICCTypeCurve(data []byte) func(float64) float64 {
	if len(data) < 8 {
		return nil
	}

	switch string(data[0:4]) {
	case "para":
		return parseICCParametricCurve(data)
	case "curv":
		return parseICCCurve(data)
	default:
		return nil
	}
}

func parseICCParametricCurve(data []byte) func(float64) float64 {
	const minTagSize = 12

	if len(data) < minTagSize {
		return nil
	}
	if readS15Fixed16(data, 4) != 0 {
		return nil
	}

	funcType := int(binary.BigEndian.Uint16(data[8:10]))
	params := parseFixed16Array(data[12:])
	switch funcType {
	case 0:
		if len(params) < 1 || params[0] == 0 {
			return nil
		}
		gamma := params[0]
		return func(v float64) float64 {
			if v <= 0 {
				return 0
			}
			return math.Pow(v, gamma)
		}
	case 1:
		if len(params) < 3 {
			return nil
		}
		gamma, a, b := params[0], params[1], params[2]
		if a == 0 {
			return nil
		}
		threshold := -b / a
		return func(v float64) float64 {
			if v < threshold {
				return 0
			}
			return math.Pow(a*v+b, gamma)
		}
	case 2:
		if len(params) < 4 {
			return nil
		}
		gamma, a, b, c := params[0], params[1], params[2], params[3]
		if a == 0 {
			return nil
		}
		threshold := -b / a
		return func(v float64) float64 {
			if v < threshold {
				return c
			}
			return math.Pow(a*v+b, gamma) + c
		}
	case 3:
		if len(params) < 5 {
			return nil
		}
		gamma, a, b, c, d := params[0], params[1], params[2], params[3], params[4]
		return func(v float64) float64 {
			if v < d {
				return c * v
			}
			return math.Pow(a*v+b, gamma)
		}
	case 4:
		if len(params) < 7 {
			return nil
		}
		gamma, a, b, c, d, e, f := params[0], params[1], params[2], params[3], params[4], params[5], params[6]
		return func(v float64) float64 {
			if v < d {
				return c*v + f
			}
			return math.Pow(a*v+b, gamma) + e
		}
	default:
		return nil
	}
}

func parseICCCurve(data []byte) func(float64) float64 {
	if len(data) < 12 {
		return nil
	}
	count := int(binary.BigEndian.Uint32(data[8:12]))
	if count <= 1 {
		// 0 means 256 entries by spec; 1 is identity.
		if count == 0 {
			count = 256
		} else {
			return func(v float64) float64 { return v }
		}
	}
	if len(data) < 12+count*2 {
		return nil
	}
	curve := make([]float64, count)
	for i := 0; i < count; i++ {
		curve[i] = float64(binary.BigEndian.Uint16(data[12+i*2:14+i*2])) / 65535.0
	}
	return func(v float64) float64 {
		if v <= 0 {
			return 0
		}
		if v >= 1 {
			return 1
		}
		pos := v * float64(count-1)
		i := int(math.Floor(pos))
		if i >= count-1 {
			return curve[count-1]
		}
		t := pos - float64(i)
		return curve[i]*(1-t) + curve[i+1]*t
	}
}

func parseFixed16Array(data []byte) []float64 {
	out := make([]float64, 0, len(data)/4)
	for i := 0; i+4 <= len(data); i += 4 {
		out = append(out, readS15Fixed16(data, i))
	}
	return out
}

func applyCurveToByte(v uint8, curve func(float64) float64) uint8 {
	if v == 0 || v == 255 {
		return v
	}
	next := curve(float64(v) / 255.0)
	if next < 0.0 {
		next = 0.0
	} else if next > 1.0 {
		next = 1.0
	}
	return uint8(math.Round(next * 255.0))
}

func applyCurvesToByte(v uint8, channel int, curves []func(float64) float64) uint8 {
	if channel < 0 || channel >= len(curves) {
		return v
	}
	curve := curves[channel]
	if curve == nil {
		return v
	}
	return applyCurveToByte(v, curve)
}

func readS15Fixed16(data []byte, offset int) float64 {
	if offset+4 > len(data) {
		return 0
	}
	raw := int32(binary.BigEndian.Uint32(data[offset : offset+4]))
	return float64(raw) / 65536.0
}

// RegisterDecoder registers a custom decoder.
func (d *Decoder) RegisterDecoder(filter image.ImageFilter, decoder image.Decoder) {
	d.decoders[filter] = decoder
}

// UnregisterDecoder removes a custom decoder.
func (d *Decoder) UnregisterDecoder(filter image.ImageFilter) {
	delete(d.decoders, filter)
}
