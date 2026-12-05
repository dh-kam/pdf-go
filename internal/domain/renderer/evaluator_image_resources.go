package renderer

import (
	"encoding/hex"
	"fmt"
	stdimage "image"
	"image/color"
	"strings"

	"github.com/dh-kam/pdf-go/internal/domain/colorspace"
	"github.com/dh-kam/pdf-go/internal/domain/entity"
	domainimage "github.com/dh-kam/pdf-go/internal/domain/image"
	"github.com/dh-kam/pdf-go/internal/infrastructure/image"
	"github.com/dh-kam/pdf-go/internal/infrastructure/pdf/stream"
)

// evaluateImageXObject renders an image XObject to the canvas.
func resolveXObjectImageSourceFilter(filterObj entity.Object) domainimage.ImageFilter {
	filter, _ := resolveXObjectImageFilter(filterObj)
	return filter
}

func (e *Evaluator) resolveImageColorSpace(colorSpaceVal entity.Object) (string, bool) {
	return e.resolveImageColorSpaceWithDepth(colorSpaceVal, 0)
}

func (e *Evaluator) resolveICCBasedComponentCount(colorSpaceObj entity.Object) int {
	if colorSpaceObj == nil {
		return 0
	}

	switch colorSpaceObj.(type) {
	case *entity.Array:
		// ICCBased component count is carried by its profile dictionary N entry.
		n, ok := e.resolveICCBasedComponents(colorSpaceObj.(*entity.Array), 0)
		if ok {
			return n
		}
	case entity.Ref:
		if e.xref == nil {
			return 0
		}
		resolved, err := e.xref.Fetch(colorSpaceObj.(entity.Ref))
		if err != nil {
			return 0
		}
		return e.resolveICCBasedComponentCount(resolved)
	case *entity.Stream, *entity.Dict:
		n, ok := e.resolveICCBasedComponentValue(colorSpaceObj)
		if ok {
			return n
		}
	}

	return 0
}

func (e *Evaluator) resolveICCBasedProfile(colorSpaceVal entity.Object, depth int) ([]byte, bool) {
	return e.resolveICCBasedProfileWithDepth(colorSpaceVal, depth)
}

func (e *Evaluator) resolveICCBasedProfileWithDepth(colorSpaceVal entity.Object, depth int) ([]byte, bool) {
	if depth > 8 || colorSpaceVal == nil {
		return nil, false
	}

	switch cs := colorSpaceVal.(type) {
	case entity.Ref:
		if e.xref == nil {
			return nil, false
		}
		obj, err := e.xref.Fetch(cs)
		if err != nil {
			return nil, false
		}
		return e.resolveICCBasedProfileWithDepth(obj, depth+1)
	case *entity.Array:
		if cs.Len() == 0 {
			return nil, false
		}

		baseName, ok := e.resolveColorSpaceName(cs.Get(0), depth+1)
		if !ok {
			return nil, false
		}

		base := strings.TrimPrefix(baseName, "/")
		if strings.EqualFold(base, "ICCBased") {
			if cs.Len() < 2 {
				return nil, false
			}
			return e.resolveICCProfileObjectWithDepth(cs.Get(1), depth+1)
		}
		if strings.EqualFold(base, "Indexed") && cs.Len() >= 2 {
			return e.resolveICCBasedProfileWithDepth(cs.Get(1), depth+1)
		}
	case *entity.Stream:
		infra := stream.NewFromEntity(cs)
		raw, err := infra.Decode()
		if err == nil {
			return raw, true
		}
		if bytes := cs.RawBytes(); len(bytes) > 0 {
			return bytes, true
		}
	}

	return nil, false
}

func (e *Evaluator) resolveICCProfileObjectWithDepth(obj entity.Object, depth int) ([]byte, bool) {
	if depth > 8 || obj == nil {
		return nil, false
	}

	switch v := obj.(type) {
	case entity.Ref:
		if e.xref == nil {
			return nil, false
		}
		resolved, err := e.xref.Fetch(v)
		if err != nil {
			return nil, false
		}
		return e.resolveICCProfileObjectWithDepth(resolved, depth+1)
	case *entity.Stream:
		infra := stream.NewFromEntity(v)
		raw, err := infra.Decode()
		if err == nil {
			return raw, true
		}
		if bytes := v.RawBytes(); len(bytes) > 0 {
			return bytes, true
		}
	}

	return nil, false
}

func (e *Evaluator) isICCBasedColorSpace(colorSpaceVal entity.Object) bool {
	return e.isICCBasedColorSpaceWithDepth(colorSpaceVal, 0)
}

func (e *Evaluator) isICCBasedColorSpaceWithDepth(colorSpaceVal entity.Object, depth int) bool {
	if depth > 8 || colorSpaceVal == nil {
		return false
	}

	switch cs := colorSpaceVal.(type) {
	case entity.Name:
		name := normalizeImageColorSpaceName(cs.Value())
		return strings.EqualFold(name, "ICCBased")
	case entity.Ref:
		if e.xref == nil {
			return false
		}
		obj, err := e.xref.Fetch(cs)
		if err != nil {
			return false
		}
		return e.isICCBasedColorSpaceWithDepth(obj, depth+1)
	case *entity.Array:
		if cs.Len() == 0 {
			return false
		}

		baseName, ok := e.resolveColorSpaceName(cs.Get(0), depth+1)
		if !ok {
			return false
		}

		base := strings.TrimPrefix(baseName, "/")
		if strings.EqualFold(base, "ICCBased") {
			return true
		}
		if strings.EqualFold(base, "Indexed") && cs.Len() >= 2 {
			return e.isICCBasedColorSpaceWithDepth(cs.Get(1), depth+1)
		}
		return false
	default:
		return false
	}
}

func (e *Evaluator) resolveImageColorSpaceWithDepth(colorSpaceVal entity.Object, depth int) (string, bool) {
	if depth > 8 {
		return "", false
	}

	if colorSpaceVal == nil {
		return "DeviceRGB", true
	}

	switch cs := colorSpaceVal.(type) {
	case entity.Name:
		colorSpace := normalizeImageColorSpaceName(cs.Value())
		if isSupportedImageColorSpace(colorSpace) {
			return colorSpace, true
		}
		if resourceObj := e.getResourceEntry(pdfNameColorSpace, cs); resourceObj != nil {
			return e.resolveImageColorSpaceWithDepth(resourceObj, depth+1)
		}
		return colorSpace, false
	case entity.Ref:
		if e.xref == nil {
			return "", false
		}
		obj, err := e.xref.Fetch(cs)
		if err != nil {
			return "", false
		}
		return e.resolveImageColorSpaceWithDepth(obj, depth+1)
	case *entity.Array:
		if cs.Len() == 0 {
			return "", false
		}

		baseName, ok := e.resolveColorSpaceName(cs.Get(0), depth+1)
		if !ok {
			return "", false
		}

		base := strings.TrimPrefix(baseName, "/")
		if strings.EqualFold(base, "ICCBased") {
			components, ok := e.resolveICCBasedComponents(cs, depth+1)
			if !ok {
				return "", false
			}
			switch components {
			case 1:
				return "DeviceGray", true
			case 3:
				return "DeviceRGB", true
			case 4:
				return "DeviceCMYK", true
			default:
				return "", false
			}
		}

		colorSpace := normalizeImageColorSpaceName(base)
		return colorSpace, isSupportedImageColorSpace(colorSpace)
	default:
		return "", false
	}
}

func (e *Evaluator) resolveImageColorMapper(colorSpace string, colorSpaceVal entity.Object) (colorspace.ColorSpace, bool) {
	switch colorSpace {
	case "Separation":
		parsed, ok := e.resolveTypedGraphicsColorSpace(colorSpaceVal)
		if !ok || parsed.Type() != colorspace.ColorSpaceSeparation || parsed.GetNumComponents() != 1 {
			return nil, false
		}
		return parsed, true
	case "CalRGB":
		parsed, ok := e.resolveTypedGraphicsColorSpace(colorSpaceVal)
		if !ok || parsed.Type() != colorspace.ColorSpaceCalRGB || parsed.GetNumComponents() != 3 {
			return nil, false
		}
		return parsed, true
	default:
		return nil, true
	}
}

func (e *Evaluator) resolveIndexedColorSpace(colorSpaceVal entity.Object, depth int) (string, []byte, bool) {
	if depth > 8 {
		return "", nil, false
	}

	switch cs := colorSpaceVal.(type) {
	case entity.Ref:
		if e.xref == nil {
			return "", nil, false
		}
		obj, err := e.xref.Fetch(cs)
		if err != nil {
			return "", nil, false
		}
		return e.resolveIndexedColorSpace(obj, depth+1)
	case *entity.Array:
		if cs.Len() < 4 {
			return "", nil, false
		}
		baseName, ok := e.resolveColorSpaceName(cs.Get(0), depth+1)
		baseTrimmed := strings.TrimPrefix(baseName, "/")
		if !ok || (!strings.EqualFold(baseTrimmed, "Indexed") && !strings.EqualFold(baseTrimmed, "I")) {
			return "", nil, false
		}

		base, ok := e.resolveImageColorSpaceWithDepth(cs.Get(1), depth+1)
		if !ok {
			return "", nil, false
		}

		lookup, ok := e.resolveIndexedLookupBytes(cs.Get(3), depth+1)
		if !ok {
			return "", nil, false
		}
		return base, lookup, true
	default:
		return "", nil, false
	}
}

func (e *Evaluator) resolveIndexedLookupBytes(obj entity.Object, depth int) ([]byte, bool) {
	if depth > 8 {
		return nil, false
	}

	switch v := obj.(type) {
	case entity.Ref:
		if e.xref == nil {
			return nil, false
		}
		resolved, err := e.xref.Fetch(v)
		if err != nil {
			return nil, false
		}
		return e.resolveIndexedLookupBytes(resolved, depth+1)
	case *entity.String:
		if v.IsHex() {
			hexText := strings.TrimSpace(v.Value())
			if len(hexText)%2 == 1 {
				hexText += "0"
			}
			decoded, err := hex.DecodeString(hexText)
			if err == nil {
				return decoded, true
			}
			// Some parser paths already materialize hex strings as raw bytes.
			return []byte(v.Value()), true
		}
		return []byte(v.Value()), true
	case *entity.Stream:
		infra := stream.NewFromEntity(v)
		decoded, err := infra.Decode()
		if err == nil {
			return decoded, true
		}
		return v.RawBytes(), true
	default:
		return nil, false
	}
}

func (e *Evaluator) resolveImageDecodeArray(obj entity.Object) []float64 {
	return e.resolveImageDecodeArrayWithDepth(obj, 0)
}

func (e *Evaluator) resolveImageDecodeArrayWithDepth(obj entity.Object, depth int) []float64 {
	if obj == nil || depth > 8 {
		return nil
	}
	switch v := obj.(type) {
	case entity.Ref:
		if e.xref == nil {
			return nil
		}
		resolved, err := e.xref.Fetch(v)
		if err != nil {
			return nil
		}
		return e.resolveImageDecodeArrayWithDepth(resolved, depth+1)
	case *entity.Array:
		if v.Len() == 0 {
			return nil
		}
		decode := make([]float64, 0, v.Len())
		for i := 0; i < v.Len(); i++ {
			n, err := getNumberOperand(v.Get(i))
			if err != nil {
				return nil
			}
			decode = append(decode, n)
		}
		return decode
	default:
		return nil
	}
}

func (e *Evaluator) resolveColorKeyMask(obj entity.Object, colorSpace string) *image.ColorKeyMask {
	arr := e.resolveMaskArray(obj, 0)
	if arr == nil || arr.Len() == 0 || arr.Len()%2 != 0 {
		return nil
	}

	components := arr.Len() / 2
	switch colorSpace {
	case "DeviceGray":
		if components != 1 {
			return nil
		}
	case "DeviceRGB":
		if components != 3 {
			return nil
		}
	case "DeviceCMYK":
		if components != 4 {
			return nil
		}
	default:
		// Do not apply color-key masks to unsupported/indirect spaces.
		return nil
	}

	ranges := make([][2]uint8, 0, components)
	for i := 0; i < arr.Len(); i += 2 {
		minVal, err := getNumberOperand(arr.Get(i))
		if err != nil {
			return nil
		}
		maxVal, err := getNumberOperand(arr.Get(i + 1))
		if err != nil {
			return nil
		}
		minByte := uint8(clamp(minVal, 0, 255))
		maxByte := uint8(clamp(maxVal, 0, 255))
		ranges = append(ranges, [2]uint8{minByte, maxByte})
	}

	return image.NewColorKeyMask(ranges, components)
}

func (e *Evaluator) resolveMaskArray(obj entity.Object, depth int) *entity.Array {
	if obj == nil || depth > 8 {
		return nil
	}
	switch v := obj.(type) {
	case *entity.Array:
		return v
	case entity.Ref:
		if e.xref == nil {
			return nil
		}
		resolved, err := e.xref.Fetch(v)
		if err != nil {
			return nil
		}
		return e.resolveMaskArray(resolved, depth+1)
	default:
		return nil
	}
}

type softMaskDetails struct {
	stream *entity.Stream
	mask   domainimage.ImageMask
	matte  []float64
}

func (e *Evaluator) resolveSoftMask(maskObj entity.Object) domainimage.ImageMask {
	return e.resolveSoftMaskDetails(maskObj).mask
}

func (e *Evaluator) resolveSoftMaskDetails(maskObj entity.Object) softMaskDetails {
	if maskObj == nil {
		return softMaskDetails{}
	}

	maskStream, ok := e.resolveStreamObject(maskObj)
	if !ok || maskStream == nil {
		return softMaskDetails{}
	}
	if e.softMaskDetailsCache != nil {
		if details, ok := e.softMaskDetailsCache[maskStream]; ok {
			return details
		}
	}

	maskDict := maskStream.Dict()
	width, ok := objectInt(dictGetAny(maskDict, pdfNameWidth, pdfNameW))
	if !ok || width <= 0 {
		return softMaskDetails{}
	}
	height, ok := objectInt(dictGetAny(maskDict, pdfNameHeight, pdfNameH))
	if !ok || height <= 0 {
		return softMaskDetails{}
	}

	data, maskFilter, err := e.decodeSoftMaskImageStream(maskStream)
	if err != nil {
		return softMaskDetails{}
	}

	maskCS := "DeviceGray"
	if csObj := dictGetAny(maskDict, pdfNameColorSpace, pdfNameCS); csObj != nil {
		cs, ok := e.resolveImageColorSpace(csObj)
		if !ok || !strings.EqualFold(cs, "DeviceGray") {
			return softMaskDetails{}
		}
		maskCS = cs
	}
	bpc := 8
	if v, ok := objectInt(dictGetAny(maskDict, pdfNameBitsPerComponent, pdfNameBPC)); ok && v > 0 {
		bpc = v
	}

	var gray *stdimage.Gray
	decode := e.resolveImageDecodeArray(dictGetAny(maskDict, pdfNameDecode, pdfNameD))
	if maskFilter == domainimage.FilterNone {
		rawGray, ok := rawDeviceGraySoftMask(data, width, height, bpc, decode)
		if ok {
			gray = rawGray
		}
	}
	if gray == nil {
		decoded, err := e.decodeImageData(&domainimage.ImageData{
			Data:             data,
			Width:            width,
			Height:           height,
			BitsPerComponent: bpc,
			ColorSpace:       domainimage.ColorSpace(maskCS),
			Filter:           maskFilter,
			Decode:           decode,
		})
		if err != nil || decoded == nil || decoded.Image() == nil {
			return softMaskDetails{}
		}

		srcImg := decoded.Image()
		bounds := srcImg.Bounds()
		switch m := srcImg.(type) {
		case *stdimage.Gray:
			gray = m
		case *stdimage.Alpha:
			gray = stdimage.NewGray(bounds)
			for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
				srcOff := m.PixOffset(bounds.Min.X, y)
				dstOff := gray.PixOffset(bounds.Min.X, y)
				for x := bounds.Min.X; x < bounds.Max.X; x++ {
					gray.Pix[dstOff] = m.Pix[srcOff]
					srcOff++
					dstOff++
				}
			}
		case *stdimage.RGBA:
			gray = stdimage.NewGray(bounds)
			for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
				srcOff := m.PixOffset(bounds.Min.X, y)
				dstOff := gray.PixOffset(bounds.Min.X, y)
				for x := bounds.Min.X; x < bounds.Max.X; x++ {
					r := uint32(m.Pix[srcOff])
					r |= r << 8
					g := uint32(m.Pix[srcOff+1])
					g |= g << 8
					b := uint32(m.Pix[srcOff+2])
					b |= b << 8
					yVal := (19595*r + 38470*g + 7471*b + 1<<15) >> 16
					gray.Pix[dstOff] = byte(yVal >> 8)
					srcOff += 4
					dstOff++
				}
			}
		case *stdimage.NRGBA:
			gray = stdimage.NewGray(bounds)
			for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
				srcOff := m.PixOffset(bounds.Min.X, y)
				dstOff := gray.PixOffset(bounds.Min.X, y)
				for x := bounds.Min.X; x < bounds.Max.X; x++ {
					a := uint32(m.Pix[srcOff+3])
					r := (uint32(m.Pix[srcOff]) | uint32(m.Pix[srcOff])<<8) * a / 0xff
					g := (uint32(m.Pix[srcOff+1]) | uint32(m.Pix[srcOff+1])<<8) * a / 0xff
					b := (uint32(m.Pix[srcOff+2]) | uint32(m.Pix[srcOff+2])<<8) * a / 0xff
					yVal := (19595*r + 38470*g + 7471*b + 1<<15) >> 16
					gray.Pix[dstOff] = byte(yVal >> 8)
					srcOff += 4
					dstOff++
				}
			}
		default:
			gray = stdimage.NewGray(bounds)
			for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
				for x := bounds.Min.X; x < bounds.Max.X; x++ {
					gray.Set(x, y, color.GrayModel.Convert(srcImg.At(x, y)))
				}
			}
		}
	}

	details := softMaskDetails{
		stream: maskStream,
		mask:   image.NewBitmapMaskFromImage(gray, false),
		matte:  e.resolveSoftMaskMatte(maskDict.Get(pdfNameMatte)),
	}
	if details.mask != nil {
		e.ensureSoftMaskDetailsCache()[maskStream] = details
	}
	return details
}

func dictGetAny(dict *entity.Dict, names ...entity.Name) entity.Object {
	if dict == nil {
		return nil
	}
	for _, name := range names {
		if obj := dict.Get(name); obj != nil {
			return obj
		}
	}
	return nil
}

func rawDeviceGraySoftMask(data []byte, width, height, bpc int, decode []float64) (*stdimage.Gray, bool) {
	if width <= 0 || height <= 0 || bpc != 8 || !isDefaultGrayDecodeArray(decode) {
		return nil, false
	}
	needed := width * height
	if needed <= 0 || len(data) < needed {
		return nil, false
	}
	return &stdimage.Gray{
		Pix:    data[:needed],
		Stride: width,
		Rect:   stdimage.Rect(0, 0, width, height),
	}, true
}

func isDefaultGrayDecodeArray(decode []float64) bool {
	return len(decode) == 0 || (len(decode) == 2 && decode[0] == 0 && decode[1] == 1)
}

func (e *Evaluator) resolveSoftMaskMatte(obj entity.Object) []float64 {
	arr, ok := e.resolveArrayObject(obj)
	if !ok || arr.Len() == 0 {
		return nil
	}
	matte := make([]float64, 0, arr.Len())
	for i := 0; i < arr.Len(); i++ {
		n, err := getNumberOperand(arr.Get(i))
		if err != nil {
			return nil
		}
		matte = append(matte, clamp(n, 0, 1))
	}
	return matte
}

func (e *Evaluator) resolveExplicitImageMask(maskObj entity.Object) domainimage.ImageMask {
	if maskObj == nil {
		return nil
	}

	maskStream, ok := e.resolveStreamObject(maskObj)
	if !ok || maskStream == nil || !isImageMaskDict(maskStream.Dict()) {
		return nil
	}

	width, ok := dictIntWithAliases(maskStream.Dict(), pdfNameWidth, pdfNameW)
	if !ok || width <= 0 {
		return nil
	}
	height, ok := dictIntWithAliases(maskStream.Dict(), pdfNameHeight, pdfNameH)
	if !ok || height <= 0 {
		return nil
	}

	data, err := e.decodeEntityStream(maskStream)
	if err != nil {
		return nil
	}
	decodeObj := firstNonNilObject(
		maskStream.Dict().Get(pdfNameDecode),
		maskStream.Dict().Get(pdfNameD),
	)
	paintBitOne := popplerExplicitImageMaskPaintBitOne(e.resolveImageDecodeArray(decodeObj))
	return decodeExplicitImageMaskData(data, width, height, paintBitOne)
}

func (e *Evaluator) resolveImageMaskInterpolate(maskObj entity.Object) bool {
	maskStream, ok := e.resolveStreamObject(maskObj)
	if !ok || maskStream == nil {
		return false
	}
	interpolate, _ := resolveImageInterpolateOption(firstNonNilObject(
		maskStream.Dict().Get(pdfNameInterpolate),
		maskStream.Dict().Get(pdfNameI),
	), false)
	return interpolate
}

func popplerExplicitImageMaskPaintBitOne(decode []float64) bool {
	if len(decode) == 0 {
		return false
	}
	return decode[0] >= 0.9
}

func decodeExplicitImageMaskData(data []byte, width, height int, paintBitOne bool) domainimage.ImageMask {
	if width <= 0 || height <= 0 {
		return nil
	}

	mask := stdimage.NewGray(stdimage.Rect(0, 0, width, height))
	bytesPerRow := (width + 7) / 8
	for y := 0; y < height; y++ {
		rowStart := y * bytesPerRow
		for x := 0; x < width; x++ {
			byteIdx := rowStart + x/8
			bitIdx := 7 - (x % 8)
			bitSet := byte(0)
			if byteIdx < len(data) {
				bitSet = (data[byteIdx] >> bitIdx) & 1
			}
			opaque := bitSet == 0
			if paintBitOne {
				opaque = bitSet == 1
			}
			alpha := uint8(0)
			if opaque {
				alpha = 0xFF
			}
			mask.SetGray(x, y, color.Gray{Y: alpha})
		}
	}
	return image.NewBitmapMaskFromImage(mask, false)
}

func decodeSoftMaskImageStream(maskStream *entity.Stream) ([]byte, domainimage.ImageFilter, error) {
	filterObj := maskStream.Dict().Get(pdfNameFilter)
	maskFilter, useEncodedData := resolveXObjectImageFilter(filterObj)
	encodedPrefixLen := 0
	if encodedFilter, prefixLen, ok := resolveXObjectEncodedFilterPipeline(filterObj); ok {
		maskFilter = encodedFilter
		useEncodedData = true
		encodedPrefixLen = prefixLen
	}

	if useEncodedData {
		data, err := decodeImageEncodedFilterPrefix(maskStream, encodedPrefixLen)
		if err != nil {
			return nil, domainimage.FilterNone, err
		}
		return data, maskFilter, nil
	}

	infra := stream.NewFromEntity(maskStream)
	if hint := softMaskDecodeSizeHint(maskStream.Dict()); hint > 0 {
		infra.SetDecodeSizeHint(hint)
	}
	data, err := infra.Decode()
	if err != nil {
		return nil, domainimage.FilterNone, err
	}
	return data, domainimage.FilterNone, nil
}

func (e *Evaluator) decodeSoftMaskImageStream(maskStream *entity.Stream) ([]byte, domainimage.ImageFilter, error) {
	filterObj := maskStream.Dict().Get(pdfNameFilter)
	maskFilter, useEncodedData := resolveXObjectImageFilter(filterObj)
	encodedPrefixLen := 0
	if encodedFilter, prefixLen, ok := resolveXObjectEncodedFilterPipeline(filterObj); ok {
		maskFilter = encodedFilter
		useEncodedData = true
		encodedPrefixLen = prefixLen
	}

	if useEncodedData {
		data, err := decodeImageEncodedFilterPrefix(maskStream, encodedPrefixLen)
		if err != nil {
			return nil, domainimage.FilterNone, err
		}
		return data, maskFilter, nil
	}

	data, err := e.decodeEntityStreamWithSizeHint(maskStream, softMaskDecodeSizeHint(maskStream.Dict()))
	if err != nil {
		return nil, domainimage.FilterNone, err
	}
	return data, domainimage.FilterNone, nil
}

func softMaskDecodeSizeHint(maskDict *entity.Dict) int {
	width, ok := objectInt(dictGetAny(maskDict, pdfNameWidth, pdfNameW))
	if !ok || width <= 0 {
		return 0
	}
	height, ok := objectInt(dictGetAny(maskDict, pdfNameHeight, pdfNameH))
	if !ok || height <= 0 {
		return 0
	}
	bpc := 8
	if v, ok := objectInt(dictGetAny(maskDict, pdfNameBitsPerComponent, pdfNameBPC)); ok && v > 0 {
		bpc = v
	}
	rowBits := int64(width) * int64(bpc)
	if rowBits <= 0 {
		return 0
	}
	size := ((rowBits + 7) / 8) * int64(height)
	const maxDecodeSizeHint = 512 << 20
	if size <= 0 || size > maxDecodeSizeHint {
		return 0
	}
	return int(size)
}

func (e *Evaluator) resolveStreamObject(obj entity.Object) (*entity.Stream, bool) {
	switch v := obj.(type) {
	case *entity.Stream:
		return v, true
	case entity.Ref:
		if e.xref == nil {
			return nil, false
		}
		resolved, err := e.xref.Fetch(v)
		if err != nil {
			return nil, false
		}
		s, ok := resolved.(*entity.Stream)
		return s, ok
	default:
		return nil, false
	}
}

func dictIntWithAliases(dict *entity.Dict, names ...entity.Name) (int, bool) {
	if dict == nil {
		return 0, false
	}
	for _, name := range names {
		if value, ok := objectInt(dict.Get(name)); ok {
			return value, true
		}
	}
	return 0, false
}

func firstNonNilObject(objects ...entity.Object) entity.Object {
	for _, obj := range objects {
		if obj != nil {
			return obj
		}
	}
	return nil
}

func objectInt(obj entity.Object) (int, bool) {
	switch v := obj.(type) {
	case *entity.Integer:
		return int(v.Value()), true
	case *entity.Real:
		return int(v.Value()), true
	default:
		return 0, false
	}
}

func objectFloat(obj entity.Object) (float64, bool) {
	switch v := obj.(type) {
	case *entity.Integer:
		return float64(v.Value()), true
	case *entity.Real:
		return v.Value(), true
	default:
		return 0, false
	}
}

func (e *Evaluator) resolveColorSpaceName(obj entity.Object, depth int) (string, bool) {
	if depth > 8 {
		return "", false
	}
	switch v := obj.(type) {
	case entity.Name:
		return v.Value(), true
	case entity.Ref:
		if e.xref == nil {
			return "", false
		}
		resolved, err := e.xref.Fetch(v)
		if err != nil {
			return "", false
		}
		return e.resolveColorSpaceName(resolved, depth+1)
	default:
		return "", false
	}
}

func (e *Evaluator) resolveICCBasedComponents(cs *entity.Array, depth int) (int, bool) {
	if cs == nil || cs.Len() < 2 || depth > 8 {
		return 0, false
	}

	profileObj := cs.Get(1)
	switch v := profileObj.(type) {
	case entity.Ref:
		if e.xref == nil {
			return 0, false
		}
		resolved, err := e.xref.Fetch(v)
		if err != nil {
			return 0, false
		}
		return e.resolveICCBasedComponentValue(resolved)
	default:
		return e.resolveICCBasedComponentValue(v)
	}
}

func (e *Evaluator) resolveICCBasedComponentValue(obj entity.Object) (int, bool) {
	switch v := obj.(type) {
	case *entity.Stream:
		return parseICCBasedN(v.Dict())
	case *entity.Dict:
		return parseICCBasedN(v)
	default:
		return 0, false
	}
}

func parseICCBasedN(dict *entity.Dict) (int, bool) {
	if dict == nil {
		return 0, false
	}
	nObj := dict.Get(pdfNameN)
	switch n := nObj.(type) {
	case *entity.Integer:
		return int(n.Value()), true
	case *entity.Real:
		return int(n.Value()), true
	default:
		return 0, false
	}
}

func resolveXObjectImageFilter(filterObj entity.Object) (domainimage.ImageFilter, bool) {
	switch v := filterObj.(type) {
	case entity.Name:
		filter := normalizeImageFilterName(v.Value())
		return filter, isEncodedImageFilter(filter)
	case *entity.Array:
		if v.Len() == 0 {
			return domainimage.FilterNone, false
		}
		if v.Len() != 1 {
			// Keep behavior explicit: array filters are decoded through stream layer.
			// Use encoded pass-through only for single filter images.
			return domainimage.FilterNone, false
		}

		name, ok := v.Get(0).(entity.Name)
		if !ok {
			return domainimage.FilterNone, false
		}
		filter := normalizeImageFilterName(name.Value())
		return filter, isEncodedImageFilter(filter)
	default:
		return domainimage.FilterNone, false
	}
}

func resolveXObjectEncodedFilterPipeline(filterObj entity.Object) (domainimage.ImageFilter, int, bool) {
	switch v := filterObj.(type) {
	case entity.Name:
		filter := normalizeImageFilterName(v.Value())
		return filter, 0, isEncodedImageFilter(filter)
	case *entity.Array:
		if v.Len() == 0 {
			return domainimage.FilterNone, 0, false
		}
		lastName, ok := v.Get(v.Len() - 1).(entity.Name)
		if !ok {
			return domainimage.FilterNone, 0, false
		}
		filter := normalizeImageFilterName(lastName.Value())
		if !isEncodedImageFilter(filter) {
			return filter, 0, false
		}
		for i := 0; i < v.Len()-1; i++ {
			name, ok := v.Get(i).(entity.Name)
			if !ok {
				return domainimage.FilterNone, 0, false
			}
			if !isGenericImageEncodedPrefixFilter(normalizeImageFilterName(name.Value())) {
				return domainimage.FilterNone, 0, false
			}
		}
		return filter, v.Len() - 1, true
	default:
		return domainimage.FilterNone, 0, false
	}
}

func isGenericImageEncodedPrefixFilter(filter domainimage.ImageFilter) bool {
	switch filter {
	case domainimage.FilterASCIIHex, domainimage.FilterASCII85, domainimage.FilterFlate, domainimage.FilterLZW, domainimage.FilterRunLength:
		return true
	default:
		return false
	}
}

func decodeImageEncodedFilterPrefix(xobj *entity.Stream, prefixLen int) ([]byte, error) {
	if xobj == nil {
		return nil, fmt.Errorf("image stream is nil")
	}
	if prefixLen <= 0 {
		return xobj.RawBytes(), nil
	}

	filterArray, ok := xobj.Dict().Get(pdfNameFilter).(*entity.Array)
	if !ok || filterArray.Len() < prefixLen {
		return xobj.RawBytes(), nil
	}

	prefixDict := entity.NewDict()
	if prefixLen == 1 {
		prefixDict.Set(pdfNameFilter, filterArray.Get(0))
	} else {
		filters := make([]entity.Object, 0, prefixLen)
		for i := 0; i < prefixLen; i++ {
			filters = append(filters, filterArray.Get(i))
		}
		prefixDict.Set(pdfNameFilter, entity.NewArray(filters...))
	}
	if decodeParms := prefixDecodeParms(xobj.Dict().Get(pdfNameDecodeParms), prefixLen); decodeParms != nil {
		prefixDict.Set(pdfNameDecodeParms, decodeParms)
	}

	return stream.NewFromEntity(entity.NewStream(prefixDict, xobj.RawBytes())).Decode()
}

func prefixDecodeParms(decodeParms entity.Object, prefixLen int) entity.Object {
	if decodeParms == nil || prefixLen <= 0 {
		return nil
	}
	if prefixLen == 1 {
		if arr, ok := decodeParms.(*entity.Array); ok && arr.Len() > 0 {
			return arr.Get(0)
		}
		return decodeParms
	}

	arr, ok := decodeParms.(*entity.Array)
	if !ok {
		return decodeParms
	}
	items := make([]entity.Object, 0, prefixLen)
	for i := 0; i < prefixLen && i < arr.Len(); i++ {
		items = append(items, arr.Get(i))
	}
	return entity.NewArray(items...)
}

func normalizeImageFilterName(name string) domainimage.ImageFilter {
	normalized := strings.TrimSpace(strings.TrimPrefix(name, "/"))
	switch normalized {
	case "AHx", "ASCIIHex", "ASCIIHexDecode":
		return domainimage.FilterASCIIHex
	case "A85", "ASCII85", "ASCII85Decode":
		return domainimage.FilterASCII85
	case "Fl", "Flate", "FlateDecode":
		return domainimage.FilterFlate
	case "LZW", "LZWDecode":
		return domainimage.FilterLZW
	case "RL", "RunLength", "RunLengthDecode":
		return domainimage.FilterRunLength
	case "CCF", "CCITT", "CCITTFax", "CCITTFaxDecode":
		return domainimage.FilterCCITTFax
	case "DCT", "DCTDecode":
		return domainimage.FilterDCT
	case "JPX", "JPXDecode":
		return domainimage.FilterJPX
	case "JBIG2", "JBIG2Decode":
		return domainimage.FilterJBIG2
	case "ahx", "asciihex", "asciihexdecode":
		return domainimage.FilterASCIIHex
	case "a85", "ascii85", "ascii85decode":
		return domainimage.FilterASCII85
	case "fl", "flate", "flatedecode":
		return domainimage.FilterFlate
	case "lzw", "lzwdecode":
		return domainimage.FilterLZW
	case "rl", "runlength", "runlengthdecode":
		return domainimage.FilterRunLength
	case "ccf", "ccitt", "ccittfax", "ccittfaxdecode":
		return domainimage.FilterCCITTFax
	case "dct", "dctdecode":
		return domainimage.FilterDCT
	case "jpx", "jpxdecode":
		return domainimage.FilterJPX
	case "jbig2", "jbig2decode":
		return domainimage.FilterJBIG2
	default:
		return normalizeImageFilterNameFolded(normalized)
	}
}

func normalizeImageFilterNameFolded(name string) domainimage.ImageFilter {
	switch {
	case strings.EqualFold(name, "AHx"), strings.EqualFold(name, "ASCIIHex"), strings.EqualFold(name, "ASCIIHexDecode"):
		return domainimage.FilterASCIIHex
	case strings.EqualFold(name, "A85"), strings.EqualFold(name, "ASCII85"), strings.EqualFold(name, "ASCII85Decode"):
		return domainimage.FilterASCII85
	case strings.EqualFold(name, "Fl"), strings.EqualFold(name, "Flate"), strings.EqualFold(name, "FlateDecode"):
		return domainimage.FilterFlate
	case strings.EqualFold(name, "LZW"), strings.EqualFold(name, "LZWDecode"):
		return domainimage.FilterLZW
	case strings.EqualFold(name, "RL"), strings.EqualFold(name, "RunLength"), strings.EqualFold(name, "RunLengthDecode"):
		return domainimage.FilterRunLength
	case strings.EqualFold(name, "CCF"), strings.EqualFold(name, "CCITT"), strings.EqualFold(name, "CCITTFax"), strings.EqualFold(name, "CCITTFaxDecode"):
		return domainimage.FilterCCITTFax
	case strings.EqualFold(name, "DCT"), strings.EqualFold(name, "DCTDecode"):
		return domainimage.FilterDCT
	case strings.EqualFold(name, "JPX"), strings.EqualFold(name, "JPXDecode"):
		return domainimage.FilterJPX
	case strings.EqualFold(name, "JBIG2"), strings.EqualFold(name, "JBIG2Decode"):
		return domainimage.FilterJBIG2
	default:
		return domainimage.ImageFilter(name)
	}
}

func isEncodedImageFilter(filter domainimage.ImageFilter) bool {
	switch filter {
	case domainimage.FilterDCT, domainimage.FilterJPX, domainimage.FilterJBIG2:
		return true
	default:
		return false
	}
}

func normalizeImageColorSpaceName(name string) string {
	normalized := strings.TrimPrefix(name, "/")
	switch normalized {
	case "G":
		return "DeviceGray"
	case "RGB":
		return "DeviceRGB"
	case "CMYK":
		return "DeviceCMYK"
	case "I":
		return "Indexed"
	default:
		return normalized
	}
}

func isSupportedImageColorSpace(name string) bool {
	switch name {
	case "DeviceGray", "DeviceRGB", "DeviceCMYK", "Indexed", "Separation", "CalRGB":
		return true
	default:
		return false
	}
}

// renderPlaceholderImage renders a placeholder rectangle for failed image decoding.
func (e *Evaluator) renderPlaceholderImage(width, height float64) {
	x, y := e.transformPoint(0, 0)
	e.canvas.MoveTo(x, y)
	e.canvas.LineTo(x+width, y)
	e.canvas.LineTo(x+width, y+height)
	e.canvas.LineTo(x, y+height)
	e.canvas.ClosePath()
	e.canvas.Stroke()
}
