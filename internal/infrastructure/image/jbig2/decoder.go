// Package jbig2 provides JBIG2 image decoding support for PDF rendering.
//
//revive:disable:exported
//nolint:staticcheck,unused
package jbig2

import (
	stderrors "errors"
	"fmt"
	stdimage "image"
	"image/color"
	"io"

	"github.com/dh-kam/pdf-go/internal/domain/errors"
	"github.com/dh-kam/pdf-go/internal/domain/image"
)

// Decoder implements JBIG2 image decoding.
type Decoder struct{}

// DecodeOptions carries PDF-level JBIG2 decode parameters.
type DecodeOptions struct {
	Globals []byte
	Width   int
	Height  int
}

// NewDecoder creates a new JBIG2 decoder.
func NewDecoder() *Decoder {
	return &Decoder{}
}

// NewNativeDecoder creates a decoder that uses only the clean-room Go path.
func NewNativeDecoder() *Decoder {
	return &Decoder{}
}

// Decode decodes JBIG2 image data.
func (d *Decoder) Decode(data []byte) (stdimage.Image, error) {
	return d.DecodeWithOptions(data, DecodeOptions{})
}

// DecodeWithOptions decodes JBIG2 image data with PDF DecodeParms.
func (d *Decoder) DecodeWithOptions(data []byte, opts DecodeOptions) (stdimage.Image, error) {
	if len(data) == 0 {
		return nil, errors.Invalid("jbig2_data", nil)
	}

	return d.decodeNative(data, opts)
}

// decodeNative provides a native Go JBIG2 decoder implementation.
func (d *Decoder) decodeNative(data []byte, opts DecodeOptions) (stdimage.Image, error) {
	if len(data) == 0 {
		return nil, errors.Invalid("jbig2_header", fmt.Errorf("invalid JBIG2 header: too short"))
	}

	doc, err := parseNativeDocument(data)
	if err != nil {
		return nil, errors.Invalid("jbig2_header", err)
	}
	if len(opts.Globals) > 0 {
		if err := doc.prependGlobals(opts.Globals); err != nil {
			return nil, errors.Invalid("jbig2_globals", err)
		}
	}
	doc.applyFallbackDimensions(opts.Width, opts.Height)
	if doc.hasPageInfo {
		img, decoded, err := d.decodePageAssociatedBitmap(doc)
		if err != nil {
			return nil, err
		}
		if decoded {
			return img, nil
		}
	}
	if img, decoded, err := d.decodeFirstBitmapFallback(doc); err != nil {
		return nil, err
	} else if decoded {
		return img, nil
	}

	return d.createPlaceholderImage(doc.pageInfo), nil
}

func putSegmentValue[V any](values map[uint32]V, number uint32, value V) {
	if _, exists := values[number]; exists {
		return
	}
	values[number] = value
}

func (d *Decoder) decodeFirstBitmapFallback(doc *nativeDocument) (*stdimage.Gray, bool, error) {
	page := d.createPlaceholderImage(doc.pageInfo).(*stdimage.Gray)
	patternDicts := map[uint32]patternDictionary{}
	symbolDicts := map[uint32]symbolDictionary{}
	codeTables := map[uint32][]huffmanTableEntry{}
	bitmaps := map[uint32]*stdimage.Gray{}

	for _, segment := range doc.segments {
		if segment.typ == SegmentTables {
			table, err := decodeCodeTableSegment(segment)
			if err != nil {
				return nil, false, err
			}
			putSegmentValue(codeTables, segment.number, table)
			continue
		}
		if segment.isSymbolDictionary() {
			dict, err := decodeSymbolDictionarySegmentWithCodeTables(segment, symbolDicts, codeTables)
			if err != nil {
				return nil, false, err
			}
			putSegmentValue(symbolDicts, segment.number, dict)
			continue
		}
		if segment.isPatternDictionary() {
			dict, err := decodePatternDictionarySegment(segment)
			if err != nil {
				return nil, false, err
			}
			putSegmentValue(patternDicts, segment.number, dict)
			continue
		}
		if segment.pageAssociation == 0 || !segment.requiresBitmapDecoding() {
			continue
		}
		if segment.isTextRegion() {
			_, img, err := decodeTextRegionSegmentWithCodeTables(segment, symbolDicts, codeTables)
			if err != nil {
				return nil, false, err
			}
			return img, true, nil
		}
		if segment.isHalftoneRegion() {
			_, img, err := decodeHalftoneRegionSegment(segment, patternDicts)
			if err != nil {
				return nil, false, err
			}
			return img, true, nil
		}
		if segment.isGenericRefinementRegion() {
			_, img, err := decodeGenericRefinementRegionSegment(segment, page, bitmaps)
			if err != nil {
				return nil, false, err
			}
			return img, true, nil
		}
		if segment.isGenericRegion() {
			_, img, err := d.decodeGenericBitmapSegment(segment)
			if err != nil {
				return nil, false, err
			}
			return img, true, nil
		}
		return nil, false, errors.NotImplemented(
			"jbig2_segment_decode",
			fmt.Errorf("native JBIG2 segment type %d not implemented", segment.typ),
		)
	}

	return nil, false, nil
}

func (d *Decoder) decodePageAssociatedBitmap(doc *nativeDocument) (*stdimage.Gray, bool, error) {
	if doc.pageInfo != nil {
		if doc.pageInfo.UnknownHeight {
			checkH := doc.pageInfo.Height
			if checkH <= 0 {
				checkH = 1
			}
			if doc.pageInfo.Width > 0 {
				if err := validateJBIG2Dimensions(doc.pageInfo.Width, checkH); err != nil {
					return nil, false, errors.Invalid("jbig2_page_dimensions", err)
				}
			}
		} else if doc.pageInfo.Width > 0 && doc.pageInfo.Height > 0 {
			if err := validateJBIG2Dimensions(doc.pageInfo.Width, doc.pageInfo.Height); err != nil {
				return nil, false, errors.Invalid("jbig2_page_dimensions", err)
			}
		}
	}
	page := d.createPageBitmap(doc.pageInfo)
	patternDicts := map[uint32]patternDictionary{}
	symbolDicts := map[uint32]symbolDictionary{}
	codeTables := map[uint32][]huffmanTableEntry{}
	bitmaps := map[uint32]*stdimage.Gray{}
	decoded := false

	maybeExpandPage := func(info regionInfo) error {
		if doc.pageInfo == nil || !doc.pageInfo.UnknownHeight {
			return nil
		}
		neededH := info.y + info.height
		if neededH <= page.Bounds().Dy() {
			return nil
		}
		expanded, err := expandPageBitmap(page, neededH, doc.pageInfo.DefaultPixel)
		if err != nil {
			return err
		}
		page = expanded
		return nil
	}

	for _, segment := range doc.segments {
		if segment.typ == SegmentTables {
			table, err := decodeCodeTableSegment(segment)
			if err != nil {
				return nil, false, err
			}
			putSegmentValue(codeTables, segment.number, table)
			continue
		}
		if segment.isSymbolDictionary() {
			dict, err := decodeSymbolDictionarySegmentWithCodeTables(segment, symbolDicts, codeTables)
			if err != nil {
				return nil, false, err
			}
			putSegmentValue(symbolDicts, segment.number, dict)
			continue
		}
		if segment.isPatternDictionary() {
			dict, err := decodePatternDictionarySegment(segment)
			if err != nil {
				return nil, false, err
			}
			putSegmentValue(patternDicts, segment.number, dict)
			continue
		}
		if segment.pageAssociation == 0 || !segment.requiresBitmapDecoding() {
			continue
		}
		if segment.isHalftoneRegion() {
			regionInfo, img, err := decodeHalftoneRegionSegment(segment, patternDicts)
			if err != nil {
				// Poppler JBIG2Stream::readHalftoneRegionSeg (JBIG2Stream.cc:2695-2700)
				// aborts only the offending halftone region on an out-of-range pattern
				// index, leaving pageBitmap intact instead of failing the whole stream.
				if stderrors.Is(err, errInvalidHalftonePatternIndex) {
					decoded = true
					continue
				}
				return nil, false, err
			}
			if segment.isImmediateHalftoneRegion() {
				if err := maybeExpandPage(regionInfo); err != nil {
					return nil, false, err
				}
				composeRegionIntoPage(page, regionInfo, img)
				decoded = true
			} else {
				putSegmentValue(bitmaps, segment.number, img)
			}
			continue
		}
		if segment.isGenericRefinementRegion() {
			regionInfo, img, err := decodeGenericRefinementRegionSegment(segment, page, bitmaps)
			if err != nil {
				return nil, false, err
			}
			discardReferencedBitmap(segment, bitmaps)
			if segment.isImmediateGenericRefinementRegion() {
				if err := maybeExpandPage(regionInfo); err != nil {
					return nil, false, err
				}
				composeRegionIntoPage(page, regionInfo, img)
				decoded = true
			} else {
				putSegmentValue(bitmaps, segment.number, img)
			}
			continue
		}
		if segment.isTextRegion() {
			regionInfo, img, err := decodeTextRegionSegmentWithCodeTables(segment, symbolDicts, codeTables)
			if err != nil {
				return nil, false, err
			}
			if segment.isImmediateTextRegion() {
				if err := maybeExpandPage(regionInfo); err != nil {
					return nil, false, err
				}
				composeRegionIntoPage(page, regionInfo, img)
				decoded = true
			} else {
				putSegmentValue(bitmaps, segment.number, img)
			}
			continue
		}
		if !segment.isGenericRegion() {
			return nil, false, errors.NotImplemented(
				"jbig2_segment_decode",
				fmt.Errorf("native JBIG2 segment type %d not implemented", segment.typ),
			)
		}

		region, img, err := d.decodeGenericBitmapSegment(segment)
		if err != nil {
			return nil, false, err
		}
		if segment.isImmediateGenericRegion() {
			if err := maybeExpandPage(region.info); err != nil {
				return nil, false, err
			}
			composeRegionIntoPage(page, region.info, img)
			decoded = true
		} else {
			putSegmentValue(bitmaps, segment.number, img)
		}
	}

	return page, decoded, nil
}

func (d *Decoder) createPageBitmap(hdr *JBIG2Header) *stdimage.Gray {
	if hdr != nil && hdr.UnknownHeight {
		width := hdr.Width
		if width <= 0 {
			width = 100
		}
		height := hdr.Height
		if height < 0 {
			height = 0
		}
		img := stdimage.NewGray(stdimage.Rect(0, 0, width, height))
		pixel := uint8(0xff)
		if hdr.DefaultPixel {
			pixel = 0x00
		}
		for i := range img.Pix {
			img.Pix[i] = pixel
		}
		return img
	}
	return d.createPlaceholderImage(hdr).(*stdimage.Gray)
}

func expandPageBitmap(page *stdimage.Gray, newHeight int, defaultPixel bool) (*stdimage.Gray, error) {
	width := page.Bounds().Dx()
	oldHeight := page.Bounds().Dy()
	if newHeight <= oldHeight {
		return page, nil
	}
	if err := validateJBIG2Dimensions(width, newHeight); err != nil {
		return nil, errors.Invalid("jbig2_page_dimensions", err)
	}
	fill := uint8(0xff)
	if defaultPixel {
		fill = 0x00
	}
	if page.Stride == width && page.Rect.Min.X == 0 && page.Rect.Min.Y == 0 {
		needed := newHeight * width
		if cap(page.Pix) >= needed {
			page.Pix = page.Pix[:needed]
			tail := page.Pix[oldHeight*width : needed]
			for i := range tail {
				tail[i] = fill
			}
			page.Rect.Max.Y = newHeight
			return page, nil
		}
		capHeight := newHeight
		if oldHeight > 0 && oldHeight*2 > capHeight {
			capHeight = oldHeight * 2
		}
		if validateJBIG2Dimensions(width, capHeight) != nil {
			capHeight = newHeight
		}
		pix := make([]uint8, needed, capHeight*width)
		copy(pix, page.Pix[:oldHeight*width])
		tail := pix[oldHeight*width : needed]
		for i := range tail {
			tail[i] = fill
		}
		return &stdimage.Gray{
			Pix:    pix,
			Stride: width,
			Rect:   stdimage.Rect(0, 0, width, newHeight),
		}, nil
	}
	expanded := stdimage.NewGray(stdimage.Rect(0, 0, width, newHeight))
	for y := 0; y < oldHeight; y++ {
		copy(expanded.Pix[y*expanded.Stride:y*expanded.Stride+width], page.Pix[y*page.Stride:y*page.Stride+width])
	}
	for y := oldHeight; y < newHeight; y++ {
		row := expanded.Pix[y*expanded.Stride : y*expanded.Stride+width]
		for x := range row {
			row[x] = fill
		}
	}
	return expanded, nil
}

func discardReferencedBitmap(segment segmentHeader, bitmaps map[uint32]*stdimage.Gray) {
	if len(segment.referredToSegmentNumbers) != 1 {
		return
	}
	delete(bitmaps, segment.referredToSegmentNumbers[0])
}

func (d *Decoder) decodeGenericBitmapSegment(segment segmentHeader) (genericRegion, *stdimage.Gray, error) {
	if err := validateBitmapSegmentBody(segment); err != nil {
		return genericRegion{}, nil, errors.Invalid("jbig2_segment_body", err)
	}
	if !segment.isGenericRegion() {
		return genericRegion{}, nil, errors.NotImplemented(
			"jbig2_segment_decode",
			fmt.Errorf("native JBIG2 segment type %d not implemented", segment.typ),
		)
	}

	region, err := parseGenericRegionSegment(segment.data)
	if err != nil {
		return genericRegion{}, nil, errors.Invalid("jbig2_segment_body", err)
	}
	img, err := decodeGenericRegion(region)
	if err != nil {
		return genericRegion{}, nil, errors.Invalid("jbig2_segment_decode", err)
	}
	return region, img, nil
}

// JBIG2Header represents parsed JBIG2 file header information.
type JBIG2Header struct {
	Width         int
	Height        int
	DefaultPixel  bool
	IsStriped     bool
	MaxStripeSize int
	UnknownHeight bool
}

// parseFileHeader parses the JBIG2 file header.
func (d *Decoder) parseFileHeader(data []byte) (*JBIG2Header, error) {
	file, err := parseStandaloneFileHeader(data)
	if err != nil {
		return nil, err
	}

	hdr := defaultJBIG2Header()
	if file.headerLength < len(data) {
		d.parseSegmentHeader(data[file.headerLength:], hdr)
	}
	return hdr, nil
}

// parseSegmentHeader parses JBIG2 segment headers.
func (d *Decoder) parseSegmentHeader(data []byte, hdr *JBIG2Header) {
	segments, err := parseNativeSegments(data)
	if err != nil {
		return
	}
	doc := &nativeDocument{segments: segments, pageInfo: hdr}
	doc.applyPageInfo()
}

// decodeEmbedded handles embedded JBIG2 data (without file header).
func (d *Decoder) decodeEmbedded(data []byte) (stdimage.Image, error) {
	doc, err := parseEmbeddedDocument(data)
	if err != nil {
		return nil, errors.Invalid("jbig2_embedded", err)
	}
	if doc.pageInfo != nil && doc.pageInfo.Width > 0 && doc.pageInfo.Height > 0 {
		if err := validateJBIG2Dimensions(doc.pageInfo.Width, doc.pageInfo.Height); err != nil {
			return nil, errors.Invalid("jbig2_page_dimensions", err)
		}
	}
	return d.createPlaceholderImage(doc.pageInfo), nil
}

// createPlaceholderImage creates a placeholder image for the stub implementation.
func (d *Decoder) createPlaceholderImage(hdr *JBIG2Header) stdimage.Image {
	width := hdr.Width
	height := hdr.Height

	if width <= 0 {
		width = 100
	}
	if height <= 0 {
		height = 100
	}
	if err := validateJBIG2Dimensions(width, height); err != nil {
		width = 100
		height = 100
	}

	// JBIG2 is typically bi-level (1 bit per pixel)
	img := stdimage.NewGray(stdimage.Rect(0, 0, width, height))
	pixel := uint8(0xff)
	if hdr.DefaultPixel {
		pixel = 0x00
	}
	for i := range img.Pix {
		img.Pix[i] = pixel
	}
	return img
}

// DecodeConfig returns the JBIG2 image configuration.
func (d *Decoder) DecodeConfig(data []byte) (stdimage.Config, error) {
	if len(data) == 0 {
		return stdimage.Config{}, errors.Invalid("jbig2_config", fmt.Errorf("data too short"))
	}

	doc, err := parseNativeDocument(data)
	if err != nil {
		return stdimage.Config{}, err
	}

	return stdimage.Config{
		Width:      doc.pageInfo.Width,
		Height:     doc.pageInfo.Height,
		ColorModel: color.GrayModel,
	}, nil
}

// ColorSpace returns the color space for JBIG2 images.
func (d *Decoder) ColorSpace() image.ColorSpace {
	return image.ColorSpaceDeviceGray
}

// CanDecode checks if the data appears to be a JBIG2 image.
func (d *Decoder) CanDecode(data []byte) bool {
	if len(data) == 0 {
		return false
	}

	if hasStandaloneSignature(data) {
		return true
	}

	_, err := parseNativeSegmentHeader(data)
	return err == nil
}

// SupportedFormats returns the supported JBIG2 format identifiers.
func (d *Decoder) SupportedFormats() []string {
	return []string{"jb2", "jbig2"}
}

// DecodeSegment decodes a single JBIG2 segment (for embedded data).
func (d *Decoder) DecodeSegment(data []byte) (stdimage.Image, error) {
	return d.decodeNative(data, DecodeOptions{})
}

// SegmentType represents JBIG2 segment types.
type SegmentType int

const (
	SegmentSymbolDictionary                         SegmentType = 0
	SegmentIntermediateText                         SegmentType = 4
	SegmentImmediateText                            SegmentType = 6
	SegmentImmediateLosslessText                    SegmentType = 7
	SegmentPatternDictionary                        SegmentType = 16
	SegmentIntermediateHalftone                     SegmentType = 20
	SegmentImmediateHalftone                        SegmentType = 22
	SegmentImmediateLosslessHalftone                SegmentType = 23
	SegmentIntermediateGenericRegion                SegmentType = 36
	SegmentImmediateGenericRegion                   SegmentType = 38
	SegmentImmediateLosslessGenericRegion           SegmentType = 39
	SegmentIntermediateGenericRefinementRegion      SegmentType = 40
	SegmentImmediateGenericRefinementRegion         SegmentType = 42
	SegmentImmediateLosslessGenericRefinementRegion SegmentType = 43
	SegmentPageInformation                          SegmentType = 48
	SegmentEndOfPage                                SegmentType = 49
	SegmentEndOfStripe                              SegmentType = 50
	SegmentEndOfFile                                SegmentType = 51
	SegmentProfiles                                 SegmentType = 52
	SegmentTables                                   SegmentType = 53
	SegmentExtension                                SegmentType = 62
)

// RegionType represents JBIG2 region types.
type RegionType int

const (
	RegionTypeText              RegionType = 0
	RegionTypeHalftone          RegionType = 1
	RegionTypeGeneric           RegionType = 2
	RegionTypeGenericRefinement RegionType = 3
)

// MMRDecoder implements ITU-T T.6 Modified Modified READ (MMR) compression
// matching upstream Poppler JBIG2MMRDecoder + JBIG2Stream::readGenericBitmap
// (poppler/JBIG2Stream.cc:384-546, 2804-3074).
type MMRDecoder struct {
	data         []byte
	pos          int
	buf          uint32
	bufLen       int
	width        int
	height       int
	decodedLines int
	codingLine   []int
	refLine      []int
}

// NewMMRDecoder creates a new MMR decoder.
func NewMMRDecoder(data []byte, width, height int) *MMRDecoder {
	md := &MMRDecoder{
		data:   data,
		width:  width,
		height: height,
	}
	if width > 0 {
		md.codingLine = make([]int, width+1)
		md.refLine = make([]int, width+2)
		for i := range md.codingLine {
			md.codingLine[i] = width
		}
	}
	return md
}

// ResetForNextPlane consumes an optional 24-bit EOFB (0x001001) + byte padding
// and resets the coding/reference lines for the next MMR bit plane (matching
// Poppler JBIG2Stream::readGenericBitmap mmrDataLength == -1 + mmrDecoder->reset()).
func (md *MMRDecoder) ResetForNextPlane() {
	if md.peek24Bits() == 0x001001 {
		md.consume24BitsAndAlign()
	}
	md.decodedLines = 0
	for i := range md.codingLine {
		md.codingLine[i] = md.width
	}
	for i := range md.refLine {
		md.refLine[i] = 0
	}
}

func (md *MMRDecoder) readByteRaw() uint32 {
	if md.pos >= len(md.data) {
		return 0xff
	}
	b := uint32(md.data[md.pos])
	md.pos++
	return b
}

func (md *MMRDecoder) peek24Bits() uint32 {
	buf := md.buf
	bufLen := md.bufLen
	pos := md.pos
	for bufLen < 24 {
		var b uint32 = 0xff
		if pos < len(md.data) {
			b = uint32(md.data[pos])
			pos++
		}
		buf = (buf << 8) | b
		bufLen += 8
	}
	return (buf >> (bufLen - 24)) & 0xffffff
}

func (md *MMRDecoder) consume24BitsAndAlign() {
	for md.bufLen < 24 {
		md.buf = (md.buf << 8) | md.readByteRaw()
		md.bufLen += 8
	}
	// Poppler calls get24Bits() then reset() at the start of the next bitmap,
	// dropping any remaining padding bits in the final EOFB byte.
	md.buf = 0
	md.bufLen = 0
}

func (md *MMRDecoder) get2DCode() (int16, bool) {
	var p ccittCode
	if md.bufLen == 0 {
		md.buf = md.readByteRaw()
		md.bufLen = 8
		p = twoDimTab1[(md.buf>>1)&0x7f]
	} else if md.bufLen == 8 {
		p = twoDimTab1[(md.buf>>1)&0x7f]
	} else if md.bufLen < 8 {
		p = twoDimTab1[(md.buf<<(7-md.bufLen))&0x7f]
		if p.bits < 0 || int(p.bits) > md.bufLen {
			md.buf = (md.buf << 8) | md.readByteRaw()
			md.bufLen += 8
			p = twoDimTab1[(md.buf>>(md.bufLen-7))&0x7f]
		}
	} else {
		p = twoDimTab1[(md.buf>>(md.bufLen-7))&0x7f]
	}
	if p.bits < 0 {
		return -1, false
	}
	md.bufLen -= int(p.bits)
	return p.n, true
}

func (md *MMRDecoder) getWhiteCode() int {
	if md.bufLen == 0 {
		md.buf = md.readByteRaw()
		md.bufLen = 8
	}
	for {
		var p ccittCode
		if md.bufLen >= 11 && ((md.buf>>(md.bufLen-7))&0x7f) == 0 {
			var code uint32
			if md.bufLen <= 12 {
				code = md.buf << (12 - md.bufLen)
			} else {
				code = md.buf >> (md.bufLen - 12)
			}
			p = whiteTab1[code&0x1f]
		} else {
			var code uint32
			if md.bufLen <= 9 {
				code = md.buf << (9 - md.bufLen)
			} else {
				code = md.buf >> (md.bufLen - 9)
			}
			p = whiteTab2[code&0x1ff]
		}
		if p.bits > 0 && int(p.bits) <= md.bufLen {
			md.bufLen -= int(p.bits)
			return int(p.n)
		}
		if md.bufLen >= 12 {
			break
		}
		md.buf = (md.buf << 8) | md.readByteRaw()
		md.bufLen += 8
	}
	md.bufLen--
	return 1
}

func (md *MMRDecoder) getBlackCode() int {
	if md.bufLen == 0 {
		md.buf = md.readByteRaw()
		md.bufLen = 8
	}
	for {
		var p ccittCode
		if md.bufLen >= 10 && ((md.buf>>(md.bufLen-6))&0x3f) == 0 {
			var code uint32
			if md.bufLen <= 13 {
				code = md.buf << (13 - md.bufLen)
			} else {
				code = md.buf >> (md.bufLen - 13)
			}
			p = blackTab1[code&0x7f]
		} else if md.bufLen >= 7 && ((md.buf>>(md.bufLen-4))&0x0f) == 0 && ((md.buf>>(md.bufLen-6))&0x03) != 0 {
			var code uint32
			if md.bufLen <= 12 {
				code = md.buf << (12 - md.bufLen)
			} else {
				code = md.buf >> (md.bufLen - 12)
			}
			if (code & 0xff) < 64 {
				break
			}
			p = blackTab2[(code&0xff)-64]
		} else {
			var code uint32
			if md.bufLen <= 6 {
				code = md.buf << (6 - md.bufLen)
			} else {
				code = md.buf >> (md.bufLen - 6)
			}
			p = blackTab3[code&0x3f]
		}
		if p.bits > 0 && int(p.bits) <= md.bufLen {
			md.bufLen -= int(p.bits)
			return int(p.n)
		}
		if md.bufLen >= 13 {
			break
		}
		md.buf = (md.buf << 8) | md.readByteRaw()
		md.bufLen += 8
	}
	md.bufLen--
	return 1
}

func mmrAddPixels(a1, blackPixels int, codingLine []int, a0i *int, w int) {
	if a1 > codingLine[*a0i] {
		if a1 > w {
			a1 = w
		}
		if ((*a0i & 1) ^ blackPixels) != 0 {
			*a0i++
		}
		codingLine[*a0i] = a1
	}
}

func mmrAddPixelsNeg(a1, blackPixels int, codingLine []int, a0i *int, w int) {
	if a1 > codingLine[*a0i] {
		if a1 > w {
			a1 = w
		}
		if ((*a0i & 1) ^ blackPixels) != 0 {
			*a0i++
		}
		codingLine[*a0i] = a1
	} else if a1 < codingLine[*a0i] {
		if a1 < 0 {
			a1 = 0
		}
		for *a0i > 0 && a1 <= codingLine[*a0i-1] {
			*a0i--
		}
		codingLine[*a0i] = a1
	}
}

// DecodeLine decodes one line using MMR compression (Poppler JBIG2Stream::readGenericBitmap).
func (md *MMRDecoder) DecodeLine() ([]byte, error) {
	w := md.width
	lineBytes := (w + 7) / 8
	if w <= 0 || lineBytes <= 0 {
		return nil, fmt.Errorf("invalid MMR width: %d", w)
	}
	if md.decodedLines >= md.height {
		return nil, io.EOF
	}
	if len(md.codingLine) < w+1 || len(md.refLine) < w+2 {
		md.codingLine = make([]int, w+1)
		md.refLine = make([]int, w+2)
		for i := range md.codingLine {
			md.codingLine[i] = w
		}
	}

	// Copy coding line to reference line.
	refLen := 0
	for refLen < w && md.codingLine[refLen] < w {
		md.refLine[refLen] = md.codingLine[refLen]
		refLen++
	}
	md.refLine[refLen] = w
	md.refLine[refLen+1] = w

	md.codingLine[0] = 0
	a0i := 0
	b1i := 0
	blackPixels := 0

	for md.codingLine[a0i] < w {
		code1, ok := md.get2DCode()
		if !ok {
			return nil, fmt.Errorf("unsupported MMR code at byte offset %d", md.pos)
		}
		switch code1 {
		case twoDimPass:
			if b1i+1 >= w+2 {
				break
			}
			mmrAddPixels(md.refLine[b1i+1], blackPixels, md.codingLine, &a0i, w)
			if md.refLine[b1i+1] < w {
				b1i += 2
			}
		case twoDimHoriz:
			run1, run2 := 0, 0
			if blackPixels != 0 {
				for {
					c := md.getBlackCode()
					run1 += c
					if c < 64 {
						break
					}
				}
				for {
					c := md.getWhiteCode()
					run2 += c
					if c < 64 {
						break
					}
				}
			} else {
				for {
					c := md.getWhiteCode()
					run1 += c
					if c < 64 {
						break
					}
				}
				for {
					c := md.getBlackCode()
					run2 += c
					if c < 64 {
						break
					}
				}
			}
			mmrAddPixels(md.codingLine[a0i]+run1, blackPixels, md.codingLine, &a0i, w)
			if md.codingLine[a0i] < w {
				mmrAddPixels(md.codingLine[a0i]+run2, blackPixels^1, md.codingLine, &a0i, w)
			}
			for b1i < w+2 && md.refLine[b1i] <= md.codingLine[a0i] && md.refLine[b1i] < w {
				b1i += 2
			}
		case twoDimVertR3:
			if b1i >= w+2 {
				break
			}
			mmrAddPixels(md.refLine[b1i]+3, blackPixels, md.codingLine, &a0i, w)
			blackPixels ^= 1
			if md.codingLine[a0i] < w {
				b1i++
				for b1i < w+2 && md.refLine[b1i] <= md.codingLine[a0i] && md.refLine[b1i] < w {
					b1i += 2
				}
			}
		case twoDimVertR2:
			if b1i >= w+2 {
				break
			}
			mmrAddPixels(md.refLine[b1i]+2, blackPixels, md.codingLine, &a0i, w)
			blackPixels ^= 1
			if md.codingLine[a0i] < w {
				b1i++
				for b1i < w+2 && md.refLine[b1i] <= md.codingLine[a0i] && md.refLine[b1i] < w {
					b1i += 2
				}
			}
		case twoDimVertR1:
			if b1i >= w+2 {
				break
			}
			mmrAddPixels(md.refLine[b1i]+1, blackPixels, md.codingLine, &a0i, w)
			blackPixels ^= 1
			if md.codingLine[a0i] < w {
				b1i++
				for b1i < w+2 && md.refLine[b1i] <= md.codingLine[a0i] && md.refLine[b1i] < w {
					b1i += 2
				}
			}
		case twoDimVert0:
			if b1i >= w+2 {
				break
			}
			mmrAddPixels(md.refLine[b1i], blackPixels, md.codingLine, &a0i, w)
			blackPixels ^= 1
			if md.codingLine[a0i] < w {
				b1i++
				for b1i < w+2 && md.refLine[b1i] <= md.codingLine[a0i] && md.refLine[b1i] < w {
					b1i += 2
				}
			}
		case twoDimVertL3:
			if b1i >= w+2 {
				break
			}
			mmrAddPixelsNeg(md.refLine[b1i]-3, blackPixels, md.codingLine, &a0i, w)
			blackPixels ^= 1
			if md.codingLine[a0i] < w {
				if b1i > 0 {
					b1i--
				} else {
					b1i++
				}
				for b1i < w+2 && md.refLine[b1i] <= md.codingLine[a0i] && md.refLine[b1i] < w {
					b1i += 2
				}
			}
		case twoDimVertL2:
			if b1i >= w+2 {
				break
			}
			mmrAddPixelsNeg(md.refLine[b1i]-2, blackPixels, md.codingLine, &a0i, w)
			blackPixels ^= 1
			if md.codingLine[a0i] < w {
				if b1i > 0 {
					b1i--
				} else {
					b1i++
				}
				for b1i < w+2 && md.refLine[b1i] <= md.codingLine[a0i] && md.refLine[b1i] < w {
					b1i += 2
				}
			}
		case twoDimVertL1:
			if b1i >= w+2 {
				break
			}
			mmrAddPixelsNeg(md.refLine[b1i]-1, blackPixels, md.codingLine, &a0i, w)
			blackPixels ^= 1
			if md.codingLine[a0i] < w {
				if b1i > 0 {
					b1i--
				} else {
					b1i++
				}
				for b1i < w+2 && md.refLine[b1i] <= md.codingLine[a0i] && md.refLine[b1i] < w {
					b1i += 2
				}
			}
		default:
			mmrAddPixels(w, 0, md.codingLine, &a0i, w)
		}
	}
	if a0i+1 < len(md.codingLine) {
		md.codingLine[a0i+1] = w
	}

	line := make([]byte, lineBytes)
	for i := 0; i+1 < len(md.codingLine); i += 2 {
		start := md.codingLine[i]
		end := md.codingLine[i+1]
		if end > start {
			setBilevelRun(line, start, end-start, 1)
		}
		if end >= w || i+2 >= len(md.codingLine) || md.codingLine[i+2] >= w {
			break
		}
	}

	md.decodedLines++
	return line, nil
}

func setBilevelRun(row []byte, start, length int, bit uint8) {
	if bit == 0 {
		return
	}
	for x := start; x < start+length; x++ {
		byteOffset := x / 8
		bitOffset := 7 - (x % 8)
		if byteOffset >= len(row) {
			return
		}
		row[byteOffset] |= 1 << bitOffset
	}
}

// DecodeGenericRegion decodes a generic region segment.
func (d *Decoder) DecodeGenericRegion(data []byte, width, height int) (stdimage.Image, error) {
	return decodeGenericRegion(genericRegion{
		info: regionInfo{
			width:  width,
			height: height,
		},
		payload: data,
	})
}

// DecodeTextRegion decodes a text region segment.
func (d *Decoder) DecodeTextRegion(data []byte, width, height int, symbols []stdimage.Image) (stdimage.Image, error) {
	converted := make([]*stdimage.Gray, 0, len(symbols))
	for _, symbol := range symbols {
		gray, ok := symbol.(*stdimage.Gray)
		if !ok {
			return nil, errors.Invalid("jbig2_text_region", fmt.Errorf("symbol is not a bilevel gray bitmap"))
		}
		converted = append(converted, gray)
	}
	return decodeArithmeticTextRegion(textRegion{
		info: regionInfo{
			width:  width,
			height: height,
		},
		payload:      data,
		numInstances: 0,
	}, converted)
}
