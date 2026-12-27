package renderer

import (
	"fmt"
	"image/color"
	"math"
	"strconv"
	"strings"

	"github.com/dh-kam/pdf-go/internal/domain/colorspace"
	"github.com/dh-kam/pdf-go/internal/domain/entity"
)

// Color Operators

func (e *Evaluator) setStrokeColorSpace(op Operator) error {
	if len(op.Operands) < 1 {
		return nil
	}
	csName, ok := op.Operands[0].(entity.Name)
	if !ok {
		return nil
	}
	e.graphics.strokeCS, e.graphics.strokePatternBaseCS, e.graphics.strokeParsedCS = e.resolveGraphicsColorSpaceDetails(csName)
	e.graphics.strokePattern = nil
	if !strings.EqualFold(e.graphics.strokeCS, "Pattern") {
		e.graphics.strokePatternBaseCS = ""
	}
	e.resetColorToColorSpaceDefault(true)
	return nil
}

func (e *Evaluator) setFillColorSpace(op Operator) error {
	if len(op.Operands) < 1 {
		return nil
	}
	csName, ok := op.Operands[0].(entity.Name)
	if !ok {
		return nil
	}
	e.graphics.fillCS, e.graphics.fillPatternBaseCS, e.graphics.fillParsedCS = e.resolveGraphicsColorSpaceDetails(csName)
	e.graphics.fillPattern = nil
	if !strings.EqualFold(e.graphics.fillCS, "Pattern") {
		e.graphics.fillPatternBaseCS = ""
	}
	e.resetColorToColorSpaceDefault(false)
	return nil
}

func (e *Evaluator) resolveGraphicsColorSpace(name entity.Name) string {
	colorSpace, _ := e.resolveGraphicsColorSpaceAndPatternBase(name)
	return colorSpace
}

func (e *Evaluator) resolveGraphicsColorSpaceAndPatternBase(name entity.Name) (string, string) {
	colorSpace, patternBase, _ := e.resolveGraphicsColorSpaceDetails(name)
	return colorSpace, patternBase
}

func (e *Evaluator) resolveGraphicsColorSpaceDetails(name entity.Name) (string, string, colorspace.ColorSpace) {
	base := normalizeImageColorSpaceName(name.Value())
	if strings.EqualFold(base, "Pattern") {
		return "Pattern", "", nil
	}
	if patternBase, ok := e.resolvePatternColorSpaceBase(name); ok {
		return "Pattern", patternBase, nil
	}

	if e.hasResourceFrames() {
		if csObj := e.getResourceEntry(pdfNameColorSpace, name); csObj != nil {
			if parsed, ok := e.resolveTypedGraphicsColorSpace(csObj); ok {
				return parsed.Type().String(), "", parsed
			}
			if resolved, ok := e.resolveImageColorSpace(csObj); ok {
				return resolved, "", nil
			}
		}
	}

	if isSupportedImageColorSpace(base) {
		return base, "", nil
	}

	return "DeviceRGB", "", nil
}

// defaultColorSpaceRegistry is a read-only registry of standard device color
// spaces shared safely across evaluators (ParseColorSpace only reads colorSpaces).
var defaultColorSpaceRegistry = colorspace.NewRegistry()

func (e *Evaluator) resolveTypedGraphicsColorSpace(obj entity.Object) (colorspace.ColorSpace, bool) {
	if obj == nil {
		return nil, false
	}
	if e != nil && e.parsedCSCache != nil {
		if cached, ok := e.parsedCSCache[obj]; ok {
			return cached, cached != nil
		}
	}
	resolved := e.resolveColorSpaceObjectForRegistry(obj, 0)
	parsed, err := defaultColorSpaceRegistry.ParseColorSpace(resolved)
	if err != nil || parsed == nil {
		if e != nil {
			if e.parsedCSCache == nil {
				e.parsedCSCache = make(map[entity.Object]colorspace.ColorSpace, 8)
			}
			e.parsedCSCache[obj] = nil
		}
		return nil, false
	}
	if e != nil {
		if e.parsedCSCache == nil {
			e.parsedCSCache = make(map[entity.Object]colorspace.ColorSpace, 8)
		}
		e.parsedCSCache[obj] = parsed
	}
	return parsed, true
}

func (e *Evaluator) resolveColorSpaceObjectForRegistry(obj entity.Object, depth int) entity.Object {
	if obj == nil || depth > 8 {
		return obj
	}

	resolved := e.resolveResourceEntryObject(obj, depth)
	arr, ok := resolved.(*entity.Array)
	if !ok {
		return resolved
	}

	items := make([]entity.Object, 0, arr.Len())
	for i := 0; i < arr.Len(); i++ {
		items = append(items, e.resolveColorSpaceObjectForRegistry(arr.Get(i), depth+1))
	}
	return entity.NewArray(items...)
}

func (e *Evaluator) isPatternColorSpaceResource(name entity.Name) bool {
	_, ok := e.resolvePatternColorSpaceBase(name)
	return ok
}

func (e *Evaluator) resolvePatternColorSpaceBase(name entity.Name) (string, bool) {
	if !e.hasResourceFrames() {
		return "", false
	}
	colorSpaceObj := e.getResourceEntry(pdfNameColorSpace, name)
	return e.resolvePatternColorSpaceBaseObject(colorSpaceObj, 0)
}

func (e *Evaluator) resolvePatternColorSpaceBaseObject(obj entity.Object, depth int) (string, bool) {
	if obj == nil || depth > 8 {
		return "", false
	}
	switch typed := obj.(type) {
	case entity.Ref:
		if e.xref == nil {
			return "", false
		}
		resolved, err := e.xref.Fetch(typed)
		if err != nil {
			return "", false
		}
		return e.resolvePatternColorSpaceBaseObject(resolved, depth+1)
	case entity.Name:
		if strings.EqualFold(normalizeImageColorSpaceName(typed.Value()), "Pattern") {
			return "", true
		}
		return "", false
	case *entity.Array:
		if typed.Len() < 1 {
			return "", false
		}
		baseName, ok := e.resolveColorSpaceName(typed.Get(0), depth+1)
		if !ok || !strings.EqualFold(normalizeImageColorSpaceName(baseName), "Pattern") {
			return "", false
		}
		if typed.Len() < 2 {
			return "", true
		}
		if resolved, ok := e.resolveImageColorSpaceWithDepth(typed.Get(1), depth+1); ok {
			return resolved, true
		}
		if baseRef, ok := typed.Get(1).(entity.Name); ok && e.hasResourceFrames() {
			if resolvedObj := e.getResourceEntry(pdfNameColorSpace, baseRef); resolvedObj != nil {
				if resolved, ok := e.resolveImageColorSpaceWithDepth(resolvedObj, depth+1); ok {
					return resolved, true
				}
			}
		}
		return "", true
	default:
		return "", false
	}
}

func numericColorOperands(operands []entity.Object) []float64 {
	out := make([]float64, 0, len(operands))
	for _, obj := range operands {
		v, err := getNumberOperand(obj)
		if err != nil {
			continue
		}
		out = append(out, clamp(v, 0, 1))
	}
	return out
}

func splitColorAndPatternOperands(operands []entity.Object) ([]float64, *entity.Name) {
	values := make([]float64, 0, len(operands))
	var pattern *entity.Name
	for i, obj := range operands {
		if i == len(operands)-1 {
			if name, ok := obj.(entity.Name); ok {
				pattern = &name
				continue
			}
		}

		v, err := getNumberOperand(obj)
		if err != nil {
			continue
		}
		values = append(values, clamp(v, 0, 1))
	}
	return values, pattern
}

func (e *Evaluator) resetColorToColorSpaceDefault(stroke bool) {
	colorSpaceName := e.graphics.fillCS
	parsedColorSpace := e.graphics.fillParsedCS
	if stroke {
		colorSpaceName = e.graphics.strokeCS
		parsedColorSpace = e.graphics.strokeParsedCS
	}
	values := defaultColorValues(colorSpaceName, parsedColorSpace)
	if len(values) == 0 {
		return
	}
	if e.applyParsedColorSpaceForGraphicsState(values, parsedColorSpace, stroke) {
		return
	}
	e.applyColorValuesBySpaceForGraphicsState(values, colorSpaceName, stroke)
}

func defaultColorValues(colorSpaceName string, parsedColorSpace colorspace.ColorSpace) []float64 {
	if parsedColorSpace != nil {
		switch parsedColorSpace.Type() {
		case colorspace.ColorSpaceDeviceCMYK:
			return []float64{0, 0, 0, 1}
		case colorspace.ColorSpaceSeparation, colorspace.ColorSpaceDeviceN:
			return repeatedDefaultColorValue(parsedColorSpace.GetNumComponents(), 1)
		case colorspace.ColorSpacePattern:
			return []float64{0}
		default:
			return repeatedDefaultColorValue(parsedColorSpace.GetNumComponents(), 0)
		}
	}

	switch strings.TrimPrefix(colorSpaceName, "/") {
	case "DeviceCMYK":
		return []float64{0, 0, 0, 1}
	case "Separation":
		return []float64{1}
	case "DeviceN":
		return []float64{1}
	case "Pattern":
		return []float64{0}
	case "DeviceRGB", "CalRGB", "Lab":
		return []float64{0, 0, 0}
	case "Indexed", "DeviceGray", "CalGray", "ICCBased":
		return []float64{0}
	default:
		return []float64{0, 0, 0}
	}
}

func repeatedDefaultColorValue(components int, value float64) []float64 {
	if components <= 0 {
		return nil
	}
	values := make([]float64, components)
	for i := range values {
		values[i] = value
	}
	return values
}

func (e *Evaluator) setStrokeColorBySpace(op Operator) error {
	return e.setColorBySpace(op, true)
}

func (e *Evaluator) setFillColorBySpace(op Operator) error {
	return e.setColorBySpace(op, false)
}

func (e *Evaluator) setColorBySpace(op Operator, stroke bool) error {
	colorSpace := e.graphics.fillCS
	parsedColorSpace := e.graphics.fillParsedCS
	patternBaseCS := e.graphics.fillPatternBaseCS
	if stroke {
		colorSpace = e.graphics.strokeCS
		parsedColorSpace = e.graphics.strokeParsedCS
		patternBaseCS = e.graphics.strokePatternBaseCS
	}
	isPatternSpace := strings.EqualFold(colorSpace, "Pattern")
	if len(op.Operands) == 0 {
		return nil
	}

	if isPatternSpace {
		if !isColorNOperator(op.Opcode) {
			return nil
		}
		e.setPatternColorBySpace(op.Operands, patternBaseCS, stroke)
		return nil
	}

	var values []float64
	if components := graphicsColorComponentCount(colorSpace, parsedColorSpace); components > 0 {
		if len(op.Operands) != components {
			return nil
		}
		if isColorNOperator(op.Opcode) {
			values = colorOperandsWithPopplerFallback(op.Operands)
		} else {
			var ok bool
			values, ok = strictColorOperands(op.Operands)
			if !ok {
				return nil
			}
		}
	} else {
		var ok bool
		values, ok = strictColorOperands(op.Operands)
		if !ok || len(values) == 0 {
			return nil
		}
	}
	if e.applyParsedColorSpaceForGraphicsState(values, parsedColorSpace, stroke) {
		e.clearPatternForGraphicsState(stroke)
		return nil
	}
	e.applyColorValuesBySpaceForGraphicsState(values, colorSpace, stroke)
	e.clearPatternForGraphicsState(stroke)
	return nil
}

func (e *Evaluator) setPatternColorBySpace(operands []entity.Object, patternBaseCS string, stroke bool) {
	numArgs := len(operands)
	if numArgs == 0 {
		return
	}

	if numArgs > 1 {
		components := colorComponentCountBySpace(patternBaseCS)
		if components <= 0 || numArgs-1 != components {
			return
		}
		e.applyColorValuesBySpaceForGraphicsState(colorOperandsWithPopplerFallback(operands[:numArgs-1]), patternBaseCS, stroke)
	}

	patternName, ok := operands[numArgs-1].(entity.Name)
	if !ok {
		return
	}
	pattern, err := e.resolvePattern(patternName)
	if err != nil || pattern == nil {
		return
	}
	if stroke {
		e.graphics.strokePattern = pattern
		return
	}
	e.graphics.fillPattern = pattern
}

func colorOperandsWithPopplerFallback(operands []entity.Object) []float64 {
	values := make([]float64, 0, len(operands))
	for _, obj := range operands {
		v, err := getNumberOperand(obj)
		if err != nil {
			v = 0
		}
		values = append(values, clamp(v, 0, 1))
	}
	return values
}

func strictColorOperands(operands []entity.Object) ([]float64, bool) {
	values := make([]float64, 0, len(operands))
	for _, obj := range operands {
		v, err := getNumberOperand(obj)
		if err != nil {
			return nil, false
		}
		values = append(values, clamp(v, 0, 1))
	}
	return values, true
}

func isColorNOperator(opcode string) bool {
	return opcode == "scn" || opcode == "SCN"
}

func trailingOperands(operands []entity.Object, n int) ([]entity.Object, bool) {
	if n <= 0 || len(operands) < n {
		return nil, false
	}
	return operands[len(operands)-n:], true
}

func colorComponentCountBySpace(colorSpace string) int {
	switch strings.TrimPrefix(colorSpace, "/") {
	case "DeviceGray", "CalGray", "Indexed", "ICCBased", "Separation":
		return 1
	case "DeviceRGB", "CalRGB", "Lab":
		return 3
	case "DeviceCMYK":
		return 4
	case "DeviceN":
		return 1
	default:
		return 0
	}
}

func graphicsColorComponentCount(colorSpace string, parsed colorspace.ColorSpace) int {
	if parsed != nil {
		return parsed.GetNumComponents()
	}
	return colorComponentCountBySpace(colorSpace)
}

func (e *Evaluator) clearPatternForGraphicsState(stroke bool) {
	if stroke {
		e.graphics.strokePattern = nil
		e.graphics.strokePatternBaseCS = ""
		return
	}
	e.graphics.fillPattern = nil
	e.graphics.fillPatternBaseCS = ""
}

func (e *Evaluator) applyParsedColorSpaceForGraphicsState(
	values []float64,
	colorSpace colorspace.ColorSpace,
	stroke bool,
) bool {
	if colorSpace == nil {
		return false
	}
	if components := colorSpace.GetNumComponents(); components > 0 && len(values) != components {
		return true
	}
	rgba := colorSpace.ConvertToRGBA(values)
	cs := colorSpaceForRGBBytes(rgba.R, rgba.G, rgba.B)
	if stroke {
		e.graphics.strokeColor = cs
		return true
	}
	e.graphics.fillColor = cs
	return true
}

func (e *Evaluator) applyColorValuesBySpaceForGraphicsState(
	values []float64,
	colorSpace string,
	stroke bool,
) {
	setCS := func(cs *ColorSpace) {
		if stroke {
			e.graphics.strokeColor = cs
			return
		}
		e.graphics.fillColor = cs
	}

	switch colorSpace {
	case "DeviceGray":
		setCS(colorSpaceForGray(values[0]))
		return
	case "DeviceCMYK":
		if len(values) < 4 {
			return
		}
		r, g, b := cmykToRGB(values[0], values[1], values[2], values[3])
		setCS(colorSpaceForRGBFloat(r, g, b))
		return
	default:
		// DeviceRGB and Pattern fallback use first RGB components when present.
		if len(values) >= 3 {
			setCS(colorSpaceForRGBFloat(values[0], values[1], values[2]))
			return
		}
		setCS(colorSpaceForGray(values[0]))
		return
	}
}

func (e *Evaluator) resolvePattern(name entity.Name) (entity.Pattern, error) {
	if !e.hasResourceFrames() {
		return nil, fmt.Errorf("no resources for pattern %s", name)
	}

	patternObj, patternFrames := e.getResourceEntryWithFrames(pdfNamePattern, name)
	if patternObj == nil {
		return nil, fmt.Errorf("pattern %s not found", name)
	}
	if len(patternFrames) > 0 {
		defer e.useResourceStack(patternFrames)()
	}

	var patternDict *entity.Dict
	var streamContent []byte

	switch patternValue := patternObj.(type) {
	case *entity.Stream:
		patternDict = patternValue.Dict()
		decoded, err := e.decodeEntityStream(patternValue)
		if err != nil {
			streamContent = patternValue.RawBytes()
		} else {
			streamContent = decoded
		}
	case *entity.Dict:
		patternDict = patternValue
	default:
		return nil, fmt.Errorf("unsupported pattern object type: %T", patternObj)
	}
	if patternDict == nil {
		return nil, fmt.Errorf("pattern dictionary missing for %s", name)
	}

	patternType := 1
	if v := patternDict.Get(pdfNamePatternType); v != nil {
		parsed, err := objectIntStrict(v)
		if err != nil {
			return nil, fmt.Errorf("invalid pattern type: %w", err)
		}
		patternType = parsed
	}

	matrix, ok := parseMatrix(patternDict.Get(pdfNameMatrix))
	if !ok {
		matrix = [6]float64{1, 0, 0, 1, 0, 0}
	}

	switch patternType {
	case 1:
		paintType := 1
		tilingType := entity.TilingConstantSpacing

		if v := patternDict.Get(pdfNamePaintType); v != nil {
			if parsed, err := objectIntStrict(v); err == nil {
				paintType = parsed
			}
		}
		if v := patternDict.Get(pdfNameTilingType); v != nil {
			if parsed, err := objectIntStrict(v); err == nil {
				tilingType = entity.TilingType(parsed)
			}
		}

		pattern := entity.NewTilingPattern(name.String(), paintType, tilingType)
		pattern.SetXRef(e.xref)
		pattern.SetMatrix(matrix)

		if bboxObj := patternDict.Get(pdfNameBBox); bboxObj != nil {
			if arr, ok := bboxObj.(*entity.Array); ok && arr.Len() >= 4 {
				bbox := [4]float64{
					getNumericOrZero(arr.Get(0)),
					getNumericOrZero(arr.Get(1)),
					getNumericOrZero(arr.Get(2)),
					getNumericOrZero(arr.Get(3)),
				}
				pattern.SetBBox(bbox)
			}
		}
		if xStep := patternDict.Get(pdfNameXStep); xStep != nil {
			if value, err := getNumberOperand(xStep); err == nil {
				pattern.SetXStep(value)
			}
		}
		if yStep := patternDict.Get(pdfNameYStep); yStep != nil {
			if value, err := getNumberOperand(yStep); err == nil {
				pattern.SetYStep(value)
			}
		}
		if resourcesObj := patternDict.Get(pdfNameResources); resourcesObj != nil {
			if resources, ok := resourcesObj.(*entity.Dict); ok {
				pattern.SetResources(resources)
			}
		}
		pattern.SetContent(streamContent)
		return pattern, nil

	case 2:
		shadingObj := patternDict.Get(pdfNameShading)
		shading, err := e.parsePatternShading(shadingObj)
		if err != nil {
			return nil, err
		}

		pattern := entity.NewShadingPattern(name.String(), shading)
		pattern.SetMatrix(matrix)
		return pattern, nil

	default:
		return nil, fmt.Errorf("unsupported pattern type: %d", patternType)
	}
}

func (e *Evaluator) parsePatternShading(obj entity.Object) (*entity.Shading, error) {
	return e.parseShadingObject(obj)
}

func objectIntStrict(obj entity.Object) (int, error) {
	switch v := obj.(type) {
	case *entity.Integer:
		return int(v.Value()), nil
	case *entity.Real:
		return int(v.Value()), nil
	default:
		return 0, fmt.Errorf("not a number")
	}
}

func getNumericOrZero(obj entity.Object) float64 {
	num, err := getNumberOperand(obj)
	if err != nil {
		return 0
	}
	return num
}

func parseMatrix(obj entity.Object) ([6]float64, bool) {
	var matrix [6]float64
	matrix = [6]float64{1, 0, 0, 1, 0, 0}
	arr, ok := obj.(*entity.Array)
	if !ok || arr.Len() < 6 {
		return matrix, false
	}

	for i := 0; i < 6; i++ {
		v, err := getNumberOperand(arr.Get(i))
		if err != nil {
			return matrix, false
		}
		matrix[i] = v
	}
	return matrix, true
}

// setGrayStroke sets the gray color for stroking operations - 'G' operator.
func (e *Evaluator) setGrayStroke(op Operator) error {
	operands, ok := trailingOperands(op.Operands, 1)
	if !ok {
		return fmt.Errorf("operator G requires 1 operand")
	}

	gray, err := getNumberOperand(operands[0])
	if err != nil {
		return fmt.Errorf("operator G: invalid gray value: %w", err)
	}

	// Clamp value to [0, 1]
	if gray < 0 {
		gray = 0
	} else if gray > 1 {
		gray = 1
	}

	// Convert gray to pooled ColorSpace (0 heap allocs)
	e.graphics.strokeColor = colorSpaceForGray(gray)
	e.graphics.strokeCS = "DeviceGray"
	e.graphics.strokeParsedCS = nil
	e.graphics.strokePattern = nil
	e.graphics.strokePatternBaseCS = ""

	return nil
}

// setGrayFill sets the gray color for filling operations - 'g' operator.
func (e *Evaluator) setGrayFill(op Operator) error {
	operands, ok := trailingOperands(op.Operands, 1)
	if !ok {
		return fmt.Errorf("g operator requires 1 operand")
	}

	gray, err := getNumberOperand(operands[0])
	if err != nil {
		return fmt.Errorf("g operator: invalid gray value: %w", err)
	}

	// Clamp value to [0, 1]
	if gray < 0 {
		gray = 0
	} else if gray > 1 {
		gray = 1
	}

	// Convert gray to pooled ColorSpace (0 heap allocs)
	e.graphics.fillColor = colorSpaceForGray(gray)
	e.graphics.fillCS = "DeviceGray"
	e.graphics.fillParsedCS = nil
	e.graphics.fillPattern = nil
	e.graphics.fillPatternBaseCS = ""

	return nil
}

// setRGBStroke sets the RGB color for stroking operations - 'RG' operator.
func (e *Evaluator) setRGBStroke(op Operator) error {
	operands, ok := trailingOperands(op.Operands, 3)
	if !ok {
		return fmt.Errorf("RG operator requires 3 operands")
	}

	r, err := getNumberOperand(operands[0])
	if err != nil {
		return fmt.Errorf("RG operator: invalid red value: %w", err)
	}

	g, err := getNumberOperand(operands[1])
	if err != nil {
		return fmt.Errorf("RG operator: invalid green value: %w", err)
	}

	b, err := getNumberOperand(operands[2])
	if err != nil {
		return fmt.Errorf("RG operator: invalid blue value: %w", err)
	}

	// Clamp values to [0, 1]
	r = clamp(r, 0, 1)
	g = clamp(g, 0, 1)
	b = clamp(b, 0, 1)

	// Convert RGB to ColorSpace without fmt.Sprintf
	e.graphics.strokeColor = colorSpaceForRGBFloat(r, g, b)
	e.graphics.strokeCS = "DeviceRGB"
	e.graphics.strokeParsedCS = nil
	e.graphics.strokePattern = nil
	e.graphics.strokePatternBaseCS = ""

	return nil
}

// setRGBFill sets the RGB color for filling operations - 'rg' operator.
func (e *Evaluator) setRGBFill(op Operator) error {
	operands, ok := trailingOperands(op.Operands, 3)
	if !ok {
		return fmt.Errorf("rg operator requires 3 operands")
	}

	r, err := getNumberOperand(operands[0])
	if err != nil {
		return fmt.Errorf("rg operator: invalid red value: %w", err)
	}

	g, err := getNumberOperand(operands[1])
	if err != nil {
		return fmt.Errorf("rg operator: invalid green value: %w", err)
	}

	b, err := getNumberOperand(operands[2])
	if err != nil {
		return fmt.Errorf("rg operator: invalid blue value: %w", err)
	}

	// Clamp values to [0, 1]
	r = clamp(r, 0, 1)
	g = clamp(g, 0, 1)
	b = clamp(b, 0, 1)

	// Convert RGB to ColorSpace without fmt.Sprintf
	e.graphics.fillColor = colorSpaceForRGBFloat(r, g, b)
	e.graphics.fillCS = "DeviceRGB"
	e.graphics.fillParsedCS = nil
	e.graphics.fillPattern = nil
	e.graphics.fillPatternBaseCS = ""

	return nil
}

// setCMYKStroke sets the CMYK color for stroking operations - 'K' operator.
func (e *Evaluator) setCMYKStroke(op Operator) error {
	operands, ok := trailingOperands(op.Operands, 4)
	if !ok {
		return fmt.Errorf("operator K requires 4 operands")
	}

	c, err := getNumberOperand(operands[0])
	if err != nil {
		return fmt.Errorf("operator K: invalid cyan value: %w", err)
	}

	m, err := getNumberOperand(operands[1])
	if err != nil {
		return fmt.Errorf("operator K: invalid magenta value: %w", err)
	}

	y, err := getNumberOperand(operands[2])
	if err != nil {
		return fmt.Errorf("operator K: invalid yellow value: %w", err)
	}

	k, err := getNumberOperand(operands[3])
	if err != nil {
		return fmt.Errorf("operator K: invalid black value: %w", err)
	}

	// Convert CMYK to RGB
	r, g, b := cmykToRGB(c, m, y, k)

	// Convert RGB to ColorSpace without fmt.Sprintf
	e.graphics.strokeColor = colorSpaceForRGBFloat(r, g, b)
	e.graphics.strokeCS = "DeviceCMYK"
	e.graphics.strokeParsedCS = nil
	e.graphics.strokePattern = nil
	e.graphics.strokePatternBaseCS = ""

	return nil
}

// setCMYKFill sets the CMYK color for filling operations - 'k' operator.
func (e *Evaluator) setCMYKFill(op Operator) error {
	operands, ok := trailingOperands(op.Operands, 4)
	if !ok {
		return fmt.Errorf("k operator requires 4 operands")
	}

	c, err := getNumberOperand(operands[0])
	if err != nil {
		return fmt.Errorf("k operator: invalid cyan value: %w", err)
	}

	m, err := getNumberOperand(operands[1])
	if err != nil {
		return fmt.Errorf("k operator: invalid magenta value: %w", err)
	}

	y, err := getNumberOperand(operands[2])
	if err != nil {
		return fmt.Errorf("k operator: invalid yellow value: %w", err)
	}

	k, err := getNumberOperand(operands[3])
	if err != nil {
		return fmt.Errorf("k operator: invalid black value: %w", err)
	}

	// Convert CMYK to RGB
	r, g, b := cmykToRGB(c, m, y, k)

	// Convert RGB to ColorSpace without fmt.Sprintf
	e.graphics.fillColor = colorSpaceForRGBFloat(r, g, b)
	e.graphics.fillCS = "DeviceCMYK"
	e.graphics.fillParsedCS = nil
	e.graphics.fillPattern = nil
	e.graphics.fillPatternBaseCS = ""

	return nil
}

// Helper functions for color conversion

const hexUpperDigits = "0123456789ABCDEF"

var (
	grayColorTable      [256]Color
	grayColorSpaceTable [256]ColorSpace
)

func init() {
	for i := 0; i < 256; i++ {
		v := uint8(i)
		grayColorTable[i] = Color{
			Hex:         rgbBytesToHex(v, v, v),
			opaqueColor: color.RGBA{R: v, G: v, B: v, A: 255},
			r:           v,
			g:           v,
			b:           v,
			hasRGB:      true,
		}
		grayColorSpaceTable[i] = ColorSpace{Color: &grayColorTable[i]}
	}
}

// rgbBytesToHex formats an 8-bit RGB triple into uppercase 6-char hex without fmt.Sprintf reflection.
func rgbBytesToHex(r, g, b uint8) string {
	var buf [6]byte
	buf[0] = hexUpperDigits[r>>4]
	buf[1] = hexUpperDigits[r&0x0F]
	buf[2] = hexUpperDigits[g>>4]
	buf[3] = hexUpperDigits[g&0x0F]
	buf[4] = hexUpperDigits[b>>4]
	buf[5] = hexUpperDigits[b&0x0F]
	return string(buf[:])
}

func colorSpaceForRGBBytes(r, g, b uint8) *ColorSpace {
	if r == g && g == b {
		return &grayColorSpaceTable[r]
	}
	return &ColorSpace{Color: &Color{
		Hex:         rgbBytesToHex(r, g, b),
		opaqueColor: color.RGBA{R: r, G: g, B: b, A: 255},
		r:           r,
		g:           g,
		b:           b,
		hasRGB:      true,
	}}
}

func colorSpaceForGray(gray float64) *ColorSpace {
	v := colorspace.ConvertComponentToByte(gray)
	return &grayColorSpaceTable[v]
}

func colorSpaceForRGBFloat(r, g, b float64) *ColorSpace {
	return colorSpaceForRGBBytes(
		colorspace.ConvertComponentToByte(r),
		colorspace.ConvertComponentToByte(g),
		colorspace.ConvertComponentToByte(b),
	)
}

// grayToHex converts RGB values in [0,1] range to hex string.
func grayToHex(r, g, b float64) string {
	rr := colorspace.ConvertComponentToByte(r)
	gg := colorspace.ConvertComponentToByte(g)
	bb := colorspace.ConvertComponentToByte(b)
	if rr == gg && gg == bb {
		return grayColorTable[rr].Hex
	}
	return rgbBytesToHex(rr, gg, bb)
}

// clamp returns value clamped to [min, max] range.
func clamp(value, min, max float64) float64 {
	if value < min {
		return min
	}
	if value > max {
		return max
	}
	return value
}

// cmykToRGB converts CMYK values in [0,1] range to RGB in [0,1] range.
func cmykToRGB(c, m, y, k float64) (float64, float64, float64) {
	rgba := deviceCMYKColorSpace.ConvertToRGBA([]float64{
		clamp(c, 0, 1),
		clamp(m, 0, 1),
		clamp(y, 0, 1),
		clamp(k, 0, 1),
	})

	return float64(rgba.R) / 255.0,
		float64(rgba.G) / 255.0,
		float64(rgba.B) / 255.0
}

type canvasColorSyncSnapshot struct {
	valid       bool
	fillColor   *ColorSpace
	strokeColor *ColorSpace
	fillAlpha   float64
	strokeAlpha float64
	lineWidth   float64
	lineCap     int
	lineJoin    int
	miterLimit  float64
	transform   [6]float64
}

func (e *Evaluator) invalidateCanvasSync() {
	if e != nil {
		e.canvasSync.valid = false
	}
}

func (e *Evaluator) syncCanvasColors() {
	if e.canvas == nil {
		return
	}
	g := e.graphics
	st := g.currentState
	dashArray := st.GetDashArray()
	lineCap := st.GetLineCap()
	lineJoin := st.GetLineJoin()
	miterLimit := st.GetMiterLimit()

	// Fast path: when no transfer function, pattern, or dash array is active and
	// every synced scalar/color/CTM field matches the last push to this canvas,
	// skip all redundant virtual calls, color conversions, and math.Sqrt.
	simpleState := !g.transferActive && !e.everUsedTransfer &&
		g.fillPattern == nil && g.strokePattern == nil && len(dashArray) == 0
	if simpleState && e.canvasSync.valid &&
		e.canvasSync.fillColor == g.fillColor &&
		e.canvasSync.strokeColor == g.strokeColor &&
		e.canvasSync.fillAlpha == g.fillAlpha &&
		e.canvasSync.strokeAlpha == g.strokeAlpha &&
		e.canvasSync.lineWidth == g.lineWidth &&
		e.canvasSync.lineCap == lineCap &&
		e.canvasSync.lineJoin == lineJoin &&
		e.canvasSync.miterLimit == miterLimit &&
		e.canvasSync.transform == g.transform {
		return
	}

	if e.everUsedTransfer || g.transferActive {
		type colorTransferSetter interface {
			SetColorTransfer(red, green, blue, gray [256]uint8, active bool)
		}
		if setter, ok := e.canvas.(colorTransferSetter); ok {
			setter.SetColorTransfer(
				g.transferRed,
				g.transferGreen,
				g.transferBlue,
				g.transferGray,
				g.transferActive,
			)
		}
	}
	e.canvas.SetFillColor(colorFromGraphicsState(g.fillColor, g.fillAlpha))
	e.canvas.SetStrokeColor(colorFromGraphicsState(g.strokeColor, g.strokeAlpha))
	e.canvas.SetFillPattern(e.patternForCanvas(g.fillPattern))
	e.canvas.SetStrokePattern(e.patternForCanvas(g.strokePattern))
	// Re-assert the ExtGState (/ca, /CA) opacities after the color setters. The
	// splash canvas derives stroke/fill alpha from the color.Color's alpha channel
	// (quantized through the color-component byte conversion), which clobbers the
	// exact /ca-/CA float (e.g. 0.7 -> 178/255 instead of splashRound(0.7*255)=179).
	// Poppler keeps color (setFillPattern, opaque) and opacity (setFillAlpha, double)
	// fully decoupled (SplashOutputDev.cc:1738-1757); mirror that by restoring the
	// unquantized opacity here so the pipe computes splashRound(alpha*255) exactly.
	e.syncCanvasFillAlpha()
	e.syncCanvasStrokeAlpha()
	strokeScale := e.ctmStrokeScale()
	e.canvas.SetLineWidth(g.lineWidth * strokeScale)
	e.canvas.SetLineCap(lineCap)
	e.canvas.SetLineJoin(lineJoin)
	e.canvas.SetMiterLimit(miterLimit)
	if len(dashArray) > 0 {
		scaled := make([]float64, len(dashArray))
		for i, v := range dashArray {
			scaled[i] = v * strokeScale
		}
		e.canvas.SetDashPattern(scaled, st.GetDashPhase()*strokeScale)
	} else {
		e.canvas.SetDashPattern(nil, 0)
	}
	if simpleState {
		e.canvasSync = canvasColorSyncSnapshot{
			valid:       true,
			fillColor:   g.fillColor,
			strokeColor: g.strokeColor,
			fillAlpha:   g.fillAlpha,
			strokeAlpha: g.strokeAlpha,
			lineWidth:   g.lineWidth,
			lineCap:     lineCap,
			lineJoin:    lineJoin,
			miterLimit:  miterLimit,
			transform:   g.transform,
		}
	} else {
		e.canvasSync.valid = false
	}
}

func (e *Evaluator) ctmStrokeScale() float64 {
	m := e.graphics.transform
	d1 := (m[0]+m[2])*(m[0]+m[2]) + (m[1]+m[3])*(m[1]+m[3])
	d2 := (m[0]-m[2])*(m[0]-m[2]) + (m[1]-m[3])*(m[1]-m[3])
	if d2 > d1 {
		d1 = d2
	}
	d1 *= 0.5
	if d1 <= 0 {
		return 1.0
	}
	return math.Sqrt(d1)
}

// popplerShadingPatternCTM replicates Gfx::doShadingPatternFill's matrix
// construction bit-for-bit: ictm = adjugate-inverse of the current CTM
// (det reciprocal FIRST), m1 = ptm×btm, m = m1×ictm, result = concat(m, ctm)
// with GfxState::concatCTM's exact expression order.
func popplerShadingPatternCTM(ptm, btm, ctm [6]float64) [6]float64 {
	det := ctm[0]*ctm[3] - ctm[1]*ctm[2]
	if math.Abs(det) < 0.000001 {
		return multiplyMatrix(btm, ptm)
	}
	det = 1 / det
	var ictm [6]float64
	ictm[0] = ctm[3] * det
	ictm[1] = -ctm[1] * det
	ictm[2] = -ctm[2] * det
	ictm[3] = ctm[0] * det
	ictm[4] = (ctm[2]*ctm[5] - ctm[3]*ctm[4]) * det
	ictm[5] = (ctm[1]*ctm[4] - ctm[0]*ctm[5]) * det
	var m1, m, out [6]float64
	m1[0] = ptm[0]*btm[0] + ptm[1]*btm[2]
	m1[1] = ptm[0]*btm[1] + ptm[1]*btm[3]
	m1[2] = ptm[2]*btm[0] + ptm[3]*btm[2]
	m1[3] = ptm[2]*btm[1] + ptm[3]*btm[3]
	m1[4] = ptm[4]*btm[0] + ptm[5]*btm[2] + btm[4]
	m1[5] = ptm[4]*btm[1] + ptm[5]*btm[3] + btm[5]
	m[0] = m1[0]*ictm[0] + m1[1]*ictm[2]
	m[1] = m1[0]*ictm[1] + m1[1]*ictm[3]
	m[2] = m1[2]*ictm[0] + m1[3]*ictm[2]
	m[3] = m1[2]*ictm[1] + m1[3]*ictm[3]
	m[4] = m1[4]*ictm[0] + m1[5]*ictm[2] + ictm[4]
	m[5] = m1[4]*ictm[1] + m1[5]*ictm[3] + ictm[5]
	// GfxState::concatCTM(m): new = m ∘ ctm
	out[0] = m[0]*ctm[0] + m[1]*ctm[2]
	out[1] = m[0]*ctm[1] + m[1]*ctm[3]
	out[2] = m[2]*ctm[0] + m[3]*ctm[2]
	out[3] = m[2]*ctm[1] + m[3]*ctm[3]
	out[4] = m[4]*ctm[0] + m[5]*ctm[2] + ctm[4]
	out[5] = m[4]*ctm[1] + m[5]*ctm[3] + ctm[5]
	return out
}

func (e *Evaluator) patternForCanvas(pattern entity.Pattern) entity.Pattern {
	if pattern == nil {
		return nil
	}

	switch typed := pattern.(type) {
	case *entity.ShadingPattern:
		clone := entity.NewShadingPattern(typed.Name(), typed.GetShading())
		effectiveMatrix := multiplyMatrix(e.graphics.baseTransform, typed.Matrix())
		if e.canvasYDownBase() {
			// Poppler Gfx::doShadingPatternFill (Gfx.cc:2229-2264) does NOT use
			// PTM×BTM directly: it composes m = (PTM×BTM)×inverse(CTM) and then
			// concatCTM(m), i.e. the effective pattern CTM makes a float
			// ROUND-TRIP through inverse(ctm)×ctm. That round-trip leaves ~2e-13
			// residue (e.g. day1 f: 1125.0 → 1125.0000000000002) which decides
			// shading colour bands (t at band edges). Replicate it verbatim.
			effectiveMatrix = popplerShadingPatternCTM(typed.Matrix(), e.graphics.baseTransform, e.graphics.transform)
		}
		clone.SetMatrix(effectiveMatrix)
		return clone
	case *entity.TilingPattern:
		// Poppler Gfx::doTilingPatternFill builds the tiling grid from
		// PTM * baseMatrix and cancels the current CTM before replaying the
		// pattern form. Keep tiling phase anchored to page/form base space.
		effectiveMatrix := multiplyMatrix(e.graphics.baseTransform, pattern.Matrix())
		clone := entity.NewTilingPattern(typed.Name(), typed.GetPaintType(), typed.GetTilingType())
		clone.SetMatrix(effectiveMatrix)
		clone.SetRawMatrix(typed.Matrix())
		dpiX := math.Hypot(e.initialTransform[0], e.initialTransform[2])
		dpiY := math.Hypot(e.initialTransform[1], e.initialTransform[3])
		if dpiX > 0 && dpiY > 0 {
			clone.SetDPIScale(dpiX, dpiY)
		}
		clone.SetBBox(typed.GetBBox())
		clone.SetXStep(typed.GetXStep())
		clone.SetYStep(typed.GetYStep())
		clone.SetResources(typed.GetResources())
		if e.xref != nil {
			clone.SetXRef(e.xref)
		} else {
			clone.SetXRef(typed.XRef())
		}
		resourceStack := e.currentResourceStack()
		patternResources := typed.GetResources()
		if len(resourceStack) > 0 || patternResources != nil {
			stack := make([]*entity.Dict, 0, len(resourceStack)+1)
			stack = append(stack, patternResources)
			stack = append(stack, resourceStack...)
			clone.SetResourceStack(stack)
		}
		clone.SetContent(typed.GetContent())
		return clone
	default:
		return pattern
	}
}

func colorFromGraphicsState(cs *ColorSpace, alpha float64) color.Color {
	if cs == nil {
		return color.Black
	}
	c, ok := cs.Color.(*Color)
	if !ok || c == nil {
		return color.Black
	}
	alpha = clamp(alpha, 0, 1)
	a := colorspace.ConvertComponentToByte(alpha)
	if c.hasRGB {
		if a == 255 && c.opaqueColor != nil {
			return c.opaqueColor
		}
		if a == 255 {
			return color.RGBA{R: c.r, G: c.g, B: c.b, A: 255}
		}
		return color.NRGBA{R: c.r, G: c.g, B: c.b, A: a}
	}
	hexText := strings.TrimPrefix(strings.TrimSpace(c.Hex), "#")
	if len(hexText) != 6 {
		return color.Black
	}
	value, err := strconv.ParseUint(hexText, 16, 32)
	if err != nil {
		return color.Black
	}
	r := uint8(value >> 16)
	g := uint8((value >> 8) & 0xFF)
	b := uint8(value & 0xFF)
	if a == 255 {
		return color.RGBA{R: r, G: g, B: b, A: 255}
	}
	return color.NRGBA{R: r, G: g, B: b, A: a}
}
