package colorspace

import (
	"bytes"
	"encoding/binary"
	"image/color"
	"math"
)

// ICCBasedColorSpace represents a PDF ICCBased color space.
type ICCBasedColorSpace struct {
	n         int
	alternate ColorSpace
	ranges    [][2]float64
	profile   *iccMatrixProfile
}

// NewICCBasedColorSpace creates a new ICCBased color space.
func NewICCBasedColorSpace(n int, alternate ColorSpace, ranges [][2]float64, profileData []byte) *ICCBasedColorSpace {
	if alternate == nil {
		alternate = defaultICCBasedAlternate(n)
	}
	if alternate == nil {
		n = 3
		alternate = NewDeviceRGB()
	}
	if len(ranges) != n {
		ranges = make([][2]float64, n)
		for i := range ranges {
			ranges[i] = [2]float64{0, 1}
		}
	}

	return &ICCBasedColorSpace{
		n:         n,
		alternate: alternate,
		ranges:    append([][2]float64(nil), ranges...),
		profile:   parseICCMatrixProfile(profileData, n),
	}
}

// Type returns ColorSpaceICCBased.
func (cs *ICCBasedColorSpace) Type() ColorSpaceType {
	return ColorSpaceICCBased
}

// Name returns "ICCBased".
func (cs *ICCBasedColorSpace) Name() string {
	return "ICCBased"
}

// GetNumComponents returns the ICC profile component count.
func (cs *ICCBasedColorSpace) GetNumComponents() int {
	if cs == nil {
		return 0
	}
	return cs.n
}

// ConvertToRGBA converts ICCBased components to RGBA.
func (cs *ICCBasedColorSpace) ConvertToRGBA(values []float64) color.RGBA {
	if cs == nil {
		return color.RGBA{0, 0, 0, 255}
	}
	if cs.profile != nil {
		if cs.n == 1 && cs.profile.isGray && len(values) >= 1 {
			return cs.profile.convertGray(values[0])
		}
		if cs.n == 3 && !cs.profile.isGray && len(values) >= 3 {
			return cs.profile.convertRGB(values)
		}
	}
	if cs.alternate != nil {
		return cs.alternate.ConvertToRGBA(values)
	}
	return color.RGBA{0, 0, 0, 255}
}

type iccMatrixProfile struct {
	isGray          bool
	colorant        [3][3]float64
	trc             [3]iccToneCurve
	grayTRC         iccToneCurve
	passthroughSRGB bool
}

type iccToneCurve struct {
	identity   bool
	gamma      float64
	table      []float64
	parametric bool
	paramType  uint16
	params     [7]float64
}

// iccD50XYZToLinearSRGBMatrix is the exact inverse of the D50-adapted sRGB
// primary matrix constructed by LittleCMS cmsCreate_sRGBProfile() (ICC.1:2010
// Annex E Bradford D65->D50 adaptation of IEC 61966-2-1 primaries), matching
// Poppler's GfxICCBasedColorSpace output transform.
var iccD50XYZToLinearSRGBMatrix = [9]float64{
	3.1341864, -1.6172090, -0.4906941,
	-0.9787485, 1.9161301, 0.0334334,
	0.0719639, -0.2289939, 1.4057537,
}

func parseICCMatrixProfile(data []byte, n int) *iccMatrixProfile {
	if len(data) < 132 || string(data[36:40]) != "acsp" {
		return nil
	}
	csSig := string(data[16:20])
	pcsSig := string(data[20:24])
	if pcsSig != "XYZ " {
		return nil
	}

	// Gray ICC profile (N=1, data space "GRAY", PCS "XYZ ", required tag kTRC).
	if n == 1 && csSig == "GRAY" {
		tags := readICCTagTable(data)
		tag, ok := tags["kTRC"]
		if !ok {
			return nil
		}
		curve, ok := parseICCCurveTag(data, tag)
		if !ok {
			return nil
		}
		return &iccMatrixProfile{
			isGray:  true,
			grayTRC: curve,
		}
	}

	if n != 3 || csSig != "RGB " {
		return nil
	}
	if isSRGBICCProfile(data) {
		return &iccMatrixProfile{passthroughSRGB: true}
	}

	tags := readICCTagTable(data)
	required := []string{"rXYZ", "gXYZ", "bXYZ", "rTRC", "gTRC", "bTRC"}
	for _, sig := range required {
		if _, ok := tags[sig]; !ok {
			return nil
		}
	}

	profile := &iccMatrixProfile{}
	var ok bool
	profile.colorant[0], ok = parseICCXYZTag(data, tags["rXYZ"])
	if !ok {
		return nil
	}
	profile.colorant[1], ok = parseICCXYZTag(data, tags["gXYZ"])
	if !ok {
		return nil
	}
	profile.colorant[2], ok = parseICCXYZTag(data, tags["bXYZ"])
	if !ok {
		return nil
	}
	profile.trc[0], ok = parseICCCurveTag(data, tags["rTRC"])
	if !ok {
		return nil
	}
	profile.trc[1], ok = parseICCCurveTag(data, tags["gTRC"])
	if !ok {
		return nil
	}
	profile.trc[2], ok = parseICCCurveTag(data, tags["bTRC"])
	if !ok {
		return nil
	}
	return profile
}

type iccTagRecord struct {
	offset uint32
	size   uint32
}

func readICCTagTable(data []byte) map[string]iccTagRecord {
	if len(data) < 132 {
		return nil
	}
	count := int(binary.BigEndian.Uint32(data[128:132]))
	maxTags := (len(data) - 132) / 12
	if count < 0 || count > maxTags {
		count = maxTags
	}
	tags := make(map[string]iccTagRecord, count)
	pos := 132
	for i := 0; i < count; i++ {
		if pos+12 > len(data) {
			break
		}
		sig := string(data[pos : pos+4])
		offset := binary.BigEndian.Uint32(data[pos+4 : pos+8])
		size := binary.BigEndian.Uint32(data[pos+8 : pos+12])
		if offset <= uint32(len(data)) && size <= uint32(len(data))-offset {
			tags[sig] = iccTagRecord{offset: offset, size: size}
		}
		pos += 12
	}
	return tags
}

func parseICCXYZTag(data []byte, tag iccTagRecord) ([3]float64, bool) {
	var out [3]float64
	start := int(tag.offset)
	if tag.size < 20 || start+20 > len(data) || string(data[start:start+4]) != "XYZ " {
		return out, false
	}
	out[0] = readS15Fixed16(data[start+8 : start+12])
	out[1] = readS15Fixed16(data[start+12 : start+16])
	out[2] = readS15Fixed16(data[start+16 : start+20])
	return out, true
}

func parseICCCurveTag(data []byte, tag iccTagRecord) (iccToneCurve, bool) {
	curve := iccToneCurve{identity: true}
	start := int(tag.offset)
	if tag.size < 12 || start+12 > len(data) {
		return curve, false
	}
	sig := string(data[start : start+4])
	switch sig {
	case "curv":
		count := int(binary.BigEndian.Uint32(data[start+8 : start+12]))
		switch {
		case count == 0:
			return curve, true
		case count == 1:
			if start+14 > len(data) {
				return curve, false
			}
			curve.identity = false
			curve.gamma = float64(binary.BigEndian.Uint16(data[start+12:start+14])) / 256.0
			return curve, true
		default:
			if start+12+count*2 > len(data) {
				return curve, false
			}
			curve.identity = false
			curve.table = make([]float64, count)
			for i := 0; i < count; i++ {
				raw := binary.BigEndian.Uint16(data[start+12+i*2 : start+14+i*2])
				curve.table[i] = float64(raw) / 65535.0
			}
			return curve, true
		}
	case "para":
		// ICC.1:2010 §10.15 parametricCurveType (function types 0..4).
		paramCounts := [...]int{1, 3, 4, 5, 7}
		funcType := binary.BigEndian.Uint16(data[start+8 : start+10])
		if int(funcType) >= len(paramCounts) {
			return curve, false
		}
		nParams := paramCounts[funcType]
		if start+12+nParams*4 > len(data) {
			return curve, false
		}
		curve.identity = false
		curve.parametric = true
		curve.paramType = funcType
		for i := 0; i < nParams; i++ {
			curve.params[i] = readS15Fixed16(data[start+12+i*4 : start+16+i*4])
		}
		return curve, true
	default:
		return curve, false
	}
}

func readS15Fixed16(raw []byte) float64 {
	return float64(int32(binary.BigEndian.Uint32(raw))) / 65536.0
}

func (p *iccMatrixProfile) convertGray(value float64) color.RGBA {
	// Poppler converts graphics color components to 8-bit LCMS inputs before
	// running the ICC transform (GfxState.cc:1917).
	inByte := ConvertComponentToByte(value)
	y := p.grayTRC.eval(float64(inByte) / 255.0)
	out := uint8(math.Round(clamp(iccSRGBEncode(y)*255.0, 0, 255)))
	return color.RGBA{R: out, G: out, B: out, A: 255}
}

func (p *iccMatrixProfile) convertRGB(values []float64) color.RGBA {
	// Poppler converts graphics color components to 8-bit LCMS inputs before
	// running the ICC transform (GfxState.cc:1917).
	if p.passthroughSRGB {
		return color.RGBA{
			R: ConvertComponentToByte(values[0]),
			G: ConvertComponentToByte(values[1]),
			B: ConvertComponentToByte(values[2]),
			A: 255,
		}
	}
	r := p.trc[0].eval(float64(ConvertComponentToByte(values[0])) / 255.0)
	g := p.trc[1].eval(float64(ConvertComponentToByte(values[1])) / 255.0)
	b := p.trc[2].eval(float64(ConvertComponentToByte(values[2])) / 255.0)

	// ICC.1:2010 §F.3: rXYZ/gXYZ/bXYZ are already in D50 PCS XYZ space.
	xyzD50 := [3]float64{
		p.colorant[0][0]*r + p.colorant[1][0]*g + p.colorant[2][0]*b,
		p.colorant[0][1]*r + p.colorant[1][1]*g + p.colorant[2][1]*b,
		p.colorant[0][2]*r + p.colorant[1][2]*g + p.colorant[2][2]*b,
	}
	rgb := matrixProduct(iccD50XYZToLinearSRGBMatrix, xyzD50)

	return color.RGBA{
		R: uint8(math.Round(clamp(iccSRGBEncode(rgb[0])*255.0, 0, 255))),
		G: uint8(math.Round(clamp(iccSRGBEncode(rgb[1])*255.0, 0, 255))),
		B: uint8(math.Round(clamp(iccSRGBEncode(rgb[2])*255.0, 0, 255))),
		A: 255,
	}
}

func iccSRGBEncode(v float64) float64 {
	v = clamp01(v)
	if v <= 0.0031308049535603718 {
		return 12.92 * v
	}
	return 1.055*math.Pow(v, 1.0/2.4) - 0.055
}

func (c iccToneCurve) eval(v float64) float64 {
	if math.IsNaN(v) {
		return 0
	}
	v = clamp01(v)
	if c.identity {
		return v
	}
	if c.parametric {
		g, a, b, cc, d, e, f := c.params[0], c.params[1], c.params[2], c.params[3], c.params[4], c.params[5], c.params[6]
		switch c.paramType {
		case 0:
			return clamp01(math.Pow(v, g))
		case 1:
			if a != 0 && v >= -b/a {
				return clamp01(math.Pow(a*v+b, g))
			}
			return 0
		case 2:
			if a != 0 && v >= -b/a {
				return clamp01(math.Pow(a*v+b, g) + cc)
			}
			return clamp01(cc)
		case 3:
			if v >= d {
				return clamp01(math.Pow(a*v+b, g))
			}
			return clamp01(cc * v)
		case 4:
			if v >= d {
				return clamp01(math.Pow(a*v+b, g) + e)
			}
			return clamp01(cc*v + f)
		}
	}
	if c.gamma > 0 {
		return math.Pow(v, c.gamma)
	}
	if len(c.table) == 0 {
		return v
	}
	if v <= 0 {
		return c.table[0]
	}
	last := len(c.table) - 1
	if v >= 1 {
		return c.table[last]
	}
	pos := v * float64(last)
	i := int(pos)
	frac := pos - float64(i)
	return c.table[i]*(1-frac) + c.table[i+1]*frac
}

func isSRGBICCProfile(data []byte) bool {
	return bytes.Contains(data, []byte("sRGB IEC61966-2.1")) ||
		bytes.Contains(data, []byte("IEC 61966-2.1 Default RGB")) ||
		bytes.Contains(data, []byte("IEC sRGB"))
}
