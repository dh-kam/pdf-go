package image

import (
	"encoding/binary"
	stdimage "image"

	domainimage "github.com/dh-kam/pdf-go/internal/domain/image"
)

type postScaleICCRGBImage struct {
	*stdimage.RGBA
	transform *popplerRGBICCTransform
}

func (i *postScaleICCRGBImage) PopplerPostScaleICCRGB(r, g, b byte) (byte, byte, byte) {
	if i == nil || i.transform == nil {
		return r, g, b
	}
	return i.transform.ApplyRGB(r, g, b)
}

type popplerRGBICCTransform struct {
	skiaSRGBLine bool
}

func newPopplerPostScaleICCRGBImage(img *stdimage.RGBA, data *domainimage.ImageData) stdimage.Image {
	transform, ok := newPopplerRGBICCTransform(data)
	if !ok {
		return img
	}
	return &postScaleICCRGBImage{
		RGBA:      img,
		transform: transform,
	}
}

func newPopplerRGBICCTransform(data *domainimage.ImageData) (*popplerRGBICCTransform, bool) {
	if data == nil ||
		data.ColorSpace != domainimage.ColorSpaceDeviceRGB ||
		data.BitsPerComponent != 8 ||
		data.ICCComponents != 3 ||
		len(data.ICCProfile) == 0 ||
		len(data.Decode) != 0 ||
		!isPopplerRawICCRGBFilter(data.Filter) ||
		data.Mask != nil {
		return nil, false
	}
	if data.ImageEdgeMode != domainimage.ImageEdgeModeDefault {
		return nil, false
	}
	if isPopplerSkiaSRGBLineProfile(data.ICCProfile) {
		return &popplerRGBICCTransform{skiaSRGBLine: true}, true
	}
	return nil, false
}

func isPopplerRawICCRGBFilter(filter domainimage.ImageFilter) bool {
	return filter == domainimage.FilterNone ||
		filter == domainimage.FilterFlate ||
		filter == domainimage.FilterLZW
}

func isPopplerSkiaSRGBLineProfile(profile []byte) bool {
	const (
		tagHeaderStart = 128
		tagRecordSize  = 12
	)
	if len(profile) < tagHeaderStart+4 || string(profile[16:20]) != "RGB " || string(profile[20:24]) != "XYZ " {
		return false
	}
	tagCount := int(binary.BigEndian.Uint32(profile[tagHeaderStart : tagHeaderStart+4]))
	if tagCount <= 0 {
		return false
	}
	return isExactICCXYZTag(profile, tagCount, tagHeaderStart, tagRecordSize, []byte("rXYZ"), [3]int32{0x6fa2, 0x38f5, 0x0390}) &&
		isExactICCXYZTag(profile, tagCount, tagHeaderStart, tagRecordSize, []byte("gXYZ"), [3]int32{0x6299, 0xb785, 0x18da}) &&
		isExactICCXYZTag(profile, tagCount, tagHeaderStart, tagRecordSize, []byte("bXYZ"), [3]int32{0x24a0, 0x0f84, 0xb6cf}) &&
		isExactICCXYZTag(profile, tagCount, tagHeaderStart, tagRecordSize, []byte("wtpt"), [3]int32{0xf6d6, 0x10000, 0xd32d}) &&
		isSRGBParametricTRCTag(profile, tagCount, tagHeaderStart, tagRecordSize, []byte("rTRC")) &&
		isSRGBParametricTRCTag(profile, tagCount, tagHeaderStart, tagRecordSize, []byte("gTRC")) &&
		isSRGBParametricTRCTag(profile, tagCount, tagHeaderStart, tagRecordSize, []byte("bTRC"))
}

func isExactICCXYZTag(profile []byte, tagCount, tagHeaderStart, tagRecordSize int, tagName []byte, want [3]int32) bool {
	data, ok := parseICCTagData(profile, tagCount, tagHeaderStart, tagRecordSize, 20, tagName)
	if !ok || string(data[0:4]) != "XYZ " {
		return false
	}
	for i, off := range []int{8, 12, 16} {
		if int32(binary.BigEndian.Uint32(data[off:off+4])) != want[i] {
			return false
		}
	}
	return true
}

func (t *popplerRGBICCTransform) ApplyRGB(r, g, b byte) (byte, byte, byte) {
	if t != nil && t.skiaSRGBLine {
		return applyPopplerSkiaSRGBLineTransform(r, g, b)
	}
	return r, g, b
}

func applyPopplerSkiaSRGBLineTransform(r, g, b byte) (byte, byte, byte) {
	// Poppler builds the image line transform with CHANNELS_SH(3)|BYTES_SH(1)
	// rather than TYPE_RGB_8. For this compact Skia sRGB profile, LCMS only
	// nudges red by one byte in a narrow high-green/low-blue band.
	increment := false
	switch g {
	case 254:
		increment = (r <= 6 && b <= 63) || (r >= 7 && r <= 9 && b <= 62)
	case 255:
		increment = (r <= 1 && b <= 95) || (r >= 2 && r <= 9 && b <= 94) || (r == 10 && b <= 65)
	}
	if increment {
		r++
	}
	return r, g, b
}
