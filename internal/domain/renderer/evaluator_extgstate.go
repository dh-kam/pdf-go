package renderer

import (
	"fmt"
	"os"
	"strings"

	"github.com/dh-kam/pdf-go/internal/domain/colorspace"
	"github.com/dh-kam/pdf-go/internal/domain/entity"
	"github.com/dh-kam/pdf-go/internal/domain/errors"
)

// applyGraphicsStateParameters applies an ExtGState dictionary - 'gs' operator.
func (e *Evaluator) applyGraphicsStateParameters(op Operator) error {
	if len(op.Operands) < 1 {
		return nil
	}

	gsName, ok := op.Operands[0].(entity.Name)
	if !ok {
		return nil
	}

	gsObj := e.getResourceEntry(pdfNameExtGState, gsName)
	if gsObj == nil {
		return nil
	}

	if ref, isRef := gsObj.(entity.Ref); isRef {
		fetched, err := e.xref.Fetch(ref)
		if err != nil {
			return nil
		}
		gsObj = fetched
	}

	var gsDict *entity.Dict
	switch resolved := gsObj.(type) {
	case *entity.Dict:
		gsDict = resolved
	case *entity.Stream:
		gsDict = resolved.Dict()
	default:
		return nil
	}
	if gsDict == nil {
		return nil
	}

	if lw := gsDict.Get(pdfNameLW); lw != nil {
		_ = e.setLineWidth(Operator{Opcode: "w", Operands: []entity.Object{lw}})
	}
	if lc := gsDict.Get(pdfNameLC); lc != nil {
		_ = e.setLineCap(Operator{Opcode: "J", Operands: []entity.Object{lc}})
	}
	if lj := gsDict.Get(pdfNameLJ); lj != nil {
		_ = e.setLineJoin(Operator{Opcode: "j", Operands: []entity.Object{lj}})
	}
	if ml := gsDict.Get(pdfNameML); ml != nil {
		_ = e.setMiterLimit(Operator{Opcode: "M", Operands: []entity.Object{ml}})
	}
	if dash := gsDict.Get(pdfNameD); dash != nil {
		if dashArray, ok := dash.(*entity.Array); ok && dashArray.Len() >= 2 {
			_ = e.setDashPattern(Operator{
				Opcode:   "d",
				Operands: []entity.Object{dashArray.Get(0), dashArray.Get(1)},
			})
		}
	}

	if strokeAlpha := gsDict.Get(pdfNameCA); strokeAlpha != nil {
		if value, err := getNumberOperand(strokeAlpha); err == nil {
			e.graphics.strokeAlpha = clamp(value, 0, 1)
			e.syncCanvasStrokeAlpha()
		}
	}
	if fillAlpha := gsDict.Get(pdfNameca); fillAlpha != nil {
		if value, err := getNumberOperand(fillAlpha); err == nil {
			e.graphics.fillAlpha = clamp(value, 0, 1)
			e.syncCanvasFillAlpha()
		}
	}
	if blendMode := gsDict.Get(pdfNameBM); blendMode != nil {
		e.applyBlendModeObject(blendMode)
	}
	if alphaIsShape := gsDict.Get(pdfNameAIS); alphaIsShape != nil {
		if value, ok := alphaIsShape.(*entity.Boolean); ok {
			e.graphics.alphaIsShape = value.Value()
		}
	}
	if transfer := gsDict.Get(pdfNameTR2); transfer != nil {
		e.applyTransferObject(transfer)
	} else if transfer := gsDict.Get(pdfNameTR); transfer != nil {
		e.applyTransferObject(transfer)
	}
	if strokeAdjust := gsDict.Get(pdfNameSA); strokeAdjust != nil {
		if value, ok := strokeAdjust.(*entity.Boolean); ok {
			e.graphics.strokeAdjust = value.Value()
			e.syncCanvasStrokeAdjust()
		}
	}
	if softMask := gsDict.Get(pdfNameSMask); softMask != nil && e.envExtGStateSoftMask {
		if err := e.applyExtGStateSoftMask(softMask); err != nil {
			return err
		}
	}
	if fontObj := gsDict.Get(pdfNameFont); fontObj != nil {
		e.applyExtGStateFont(fontObj)
	}

	return nil
}

// applyExtGStateFont applies an ExtGState /Font [fontRef size] entry per
// ISO 32000-1 §8.4.5 Table 58 and Poppler Gfx::opSetExtGState (Gfx.cc:1149-1166).
func (e *Evaluator) applyExtGStateFont(fontObj entity.Object) {
	if ref, ok := fontObj.(entity.Ref); ok && e.xref != nil {
		if resolved, err := e.xref.Fetch(ref); err == nil {
			fontObj = resolved
		}
	}
	arr, ok := fontObj.(*entity.Array)
	if !ok || arr.Len() != 2 {
		return
	}
	fontSize, err := getNumberOperand(arr.Get(1))
	if err != nil {
		return
	}
	entry := arr.Get(0)
	if ref, ok := entry.(entity.Ref); ok && e.xref != nil {
		resolved, err := e.xref.Fetch(ref)
		if err != nil {
			return
		}
		entry = resolved
	}
	fontDict, ok := entry.(*entity.Dict)
	if !ok || fontDict == nil {
		return
	}
	_ = e.applyResolvedFontDict(fontDict, fontSize)
}

type blendModeSetter interface {
	SetBlendMode(name string)
}

type fillAlphaSetter interface {
	SetFillAlpha(alpha float64)
}

type strokeAlphaSetter interface {
	SetStrokeAlpha(alpha float64)
}

type strokeAdjustSetter interface {
	SetStrokeAdjust(adj bool)
}

type softMaskGroupCanvas interface {
	ClearSoftMask()
	BeginSoftMaskGroup(bbox [4]float64, isolated, knockout bool) error
	EndSoftMaskGroup(alpha bool) error
	InstallPendingSoftMask() error
}

type softMaskGroupDeviceBBoxCanvas interface {
	BeginSoftMaskGroupDeviceBBox(bbox [4]float64, isolated, knockout bool) error
}

type softMaskGroupCroppedDeviceBBoxCanvas interface {
	BeginSoftMaskGroupCroppedDeviceBBox(bbox [4]float64, isolated, knockout bool) (int, int, error)
}

// SoftMaskOptions carries Poppler soft-mask parameters from the evaluator to a
// rendering backend.
type SoftMaskOptions struct {
	Alpha          bool
	HasBackdrop    bool
	BackdropRGB    [3]uint8
	BackdropLum    uint8
	Transfer       [256]uint8
	TransferActive bool
}

type softMaskGroupCanvasWithOptions interface {
	EndSoftMaskGroupWithOptions(options SoftMaskOptions) error
}

type softMaskPresenceCanvas interface {
	HasSoftMask() bool
}

// nonIsolatedGroupCanvas reports whether the current Splash state is rendering
// inside a non-isolated transparency group (Poppler's setInNonIsolatedGroup).
type knockoutShapeGroupCanvas interface {
	InKnockoutShapeGroup() bool
}

type nonIsolatedGroupCanvas interface {
	InNonIsolatedGroup() bool
}

type transparencyGroupCanvas interface {
	BeginTransparencyGroup(bbox [4]float64, isolated, knockout bool) error
	PaintTransparencyGroup() error
	DiscardTransparencyGroup() error
}

type transparencyGroupDeviceBBoxCanvas interface {
	BeginTransparencyGroupDeviceBBox(bbox [4]float64, isolated, knockout bool) error
}

type transparencyGroupCroppedDeviceBBoxCanvas interface {
	BeginTransparencyGroupCroppedDeviceBBox(bbox [4]float64, isolated, knockout bool) (int, int, error)
}

func enableExtGStateSoftMask() bool {
	if isEnvTrue(os.Getenv("GO_PDF_DISABLE_EXTGSTATE_SMASK")) {
		return false
	}
	if isEnvFalse(os.Getenv("GO_PDF_ENABLE_EXTGSTATE_SMASK")) {
		return false
	}
	return true
}

func isEnvTrue(value string) bool {
	value = strings.TrimSpace(value)
	return value == "1" || strings.EqualFold(value, "true") || strings.EqualFold(value, "yes")
}

func isEnvFalse(value string) bool {
	value = strings.TrimSpace(value)
	return value == "0" || strings.EqualFold(value, "false") || strings.EqualFold(value, "no")
}

func enableExtGStateSoftMaskCroppedGroup() bool {
	return os.Getenv("GO_PDF_EXTGSTATE_SMASK_CROPPED_GROUP") == "1"
}

func enableFormTransparencyGroup() bool {
	v := strings.TrimSpace(os.Getenv("GO_PDF_ENABLE_FORM_TRANSPARENCY_GROUP"))
	return v != "0" && !strings.EqualFold(v, "false")
}

func enableFormTransparencyGroupCropped() bool {
	return !isEnvFalse(os.Getenv("GO_PDF_FORM_GROUP_CROPPED"))
}

func (e *Evaluator) syncCanvasFillAlpha() {
	if e.canvas == nil {
		return
	}
	if setter, ok := e.canvas.(fillAlphaSetter); ok {
		setter.SetFillAlpha(e.graphics.fillAlpha)
	}
}

func (e *Evaluator) syncCanvasStrokeAlpha() {
	if e.canvas == nil {
		return
	}
	if setter, ok := e.canvas.(strokeAlphaSetter); ok {
		setter.SetStrokeAlpha(e.graphics.strokeAlpha)
	}
}

func (e *Evaluator) syncCanvasStrokeAdjust() {
	if e.canvas == nil {
		return
	}
	if setter, ok := e.canvas.(strokeAdjustSetter); ok {
		setter.SetStrokeAdjust(e.graphics.strokeAdjust)
	}
}

// canvasYDownBase reports whether the canvas consumes y-down composed CTMs.
func (e *Evaluator) canvasYDownBase() bool {
	if c, ok := e.canvas.(interface{ YDownBase() bool }); ok {
		return c.YDownBase()
	}
	return false
}

func (e *Evaluator) applyExtGStateSoftMask(obj entity.Object) error {
	controller, ok := e.canvas.(softMaskGroupCanvas)
	if !ok {
		return nil
	}
	resolved := e.resolveResourceEntryObject(obj, 0)
	if name, ok := resolved.(entity.Name); ok {
		if strings.EqualFold(name.Value(), "None") {
			controller.ClearSoftMask()
		}
		return nil
	}
	maskDict, ok := resolved.(*entity.Dict)
	if !ok {
		return nil
	}
	return e.evaluateExtGStateSoftMask(maskDict, controller)
}

func (e *Evaluator) evaluateExtGStateSoftMask(maskDict *entity.Dict, controller softMaskGroupCanvas) error {
	if maskDict == nil || controller == nil {
		return nil
	}
	groupStream, ok := e.resolveStreamObject(maskDict.Get(pdfNameG))
	if !ok || groupStream == nil || groupStream.Dict() == nil {
		return nil
	}
	groupDict, ok := e.resolveDictObject(groupStream.Dict().Get(pdfNameGroup))
	if !ok || !isTransparencyGroupDict(groupDict) {
		return nil
	}
	bboxArr, ok := e.resolveArrayObject(groupStream.Dict().Get(pdfNameBBox))
	if !ok || bboxArr.Len() != 4 {
		return nil
	}
	bbox, ok := numericArray4(bboxArr)
	if !ok {
		return nil
	}
	content, err := e.formOperatorContentForExecution(groupStream)
	if err != nil {
		return err
	}

	if err := e.saveState(); err != nil {
		return err
	}
	e.preserveNonEmptyCallerPathOnSavedState()
	restore := true
	defer func() {
		if restore {
			_ = e.restoreState()
		}
	}()

	e.clearCurrentPathForForm()
	if matrixArr, ok := e.resolveArrayObject(groupStream.Dict().Get(pdfNameMatrix)); ok && matrixArr.Len() == 6 {
		e.concatenateMatrixToCTM(numericMatrix6(matrixArr))
	}
	e.graphics.baseTransform = e.graphics.transform

	var maskResources *entity.Dict
	if resourcesDict, ok := e.resolveFormResources(groupStream.Dict().Get(pdfNameResources)); ok {
		maskResources = resourcesDict
	}
	defer e.pushResources(maskResources)()

	if err := e.applyFormBBoxClip(bboxArr); err != nil {
		return errors.Invalid("soft_mask_form_bbox_clip", err)
	}
	e.clearCurrentPathForForm()

	if setter, ok := e.canvas.(blendModeSetter); ok {
		setter.SetBlendMode("Normal")
	}
	e.graphics.blendMode = "Normal"
	e.graphics.fillAlpha = 1
	e.graphics.strokeAlpha = 1
	e.syncCanvasFillAlpha()
	e.syncCanvasStrokeAlpha()
	e.invalidateCanvasSync()
	controller.ClearSoftMask()

	isolated := boolDictValue(groupDict, entity.Name("I"), false)
	knockout := boolDictValue(groupDict, entity.Name("K"), false)
	x0, y0, x1, y1 := transformedBBoxBounds(e.graphics.transform, bbox)
	deviceBBox := [4]float64{x0, y0, x1, y1}
	if croppedController, ok := controller.(softMaskGroupCroppedDeviceBBoxCanvas); ok && e.envExtGStateSoftMaskCropped {
		tx, ty, err := croppedController.BeginSoftMaskGroupCroppedDeviceBBox(deviceBBox, isolated, knockout)
		if err != nil {
			return err
		}
		e.graphics.transform[4] -= float64(tx)
		if e.canvasYDownBase() {
			e.graphics.transform[5] -= float64(ty)
		} else {
			e.graphics.transform[5] += float64(ty)
		}
		e.graphics.baseTransform = e.graphics.transform
	} else if deviceController, ok := controller.(softMaskGroupDeviceBBoxCanvas); ok {
		if err := deviceController.BeginSoftMaskGroupDeviceBBox(deviceBBox, isolated, knockout); err != nil {
			return err
		}
	} else {
		if err := controller.BeginSoftMaskGroup(bbox, isolated, knockout); err != nil {
			return err
		}
	}
	alpha := false
	if subtype, ok := e.resolveResourceEntryObject(maskDict.Get(pdfNameS), 0).(entity.Name); ok {
		alpha = strings.EqualFold(subtype.Value(), "Alpha")
	}
	options := e.resolveSoftMaskOptions(maskDict, groupDict, alpha)
	if err := e.executeFormOperatorContent(content); err != nil {
		return errors.Invalid("soft_mask_form", err)
	}
	if advanced, ok := controller.(softMaskGroupCanvasWithOptions); ok {
		if err := advanced.EndSoftMaskGroupWithOptions(options); err != nil {
			return err
		}
	} else if err := controller.EndSoftMaskGroup(alpha); err != nil {
		return err
	}
	if err := e.restoreState(); err != nil {
		restore = false
		return err
	}
	restore = false
	return controller.InstallPendingSoftMask()
}

func (e *Evaluator) resolveSoftMaskOptions(maskDict, groupDict *entity.Dict, alpha bool) SoftMaskOptions {
	options := SoftMaskOptions{Alpha: alpha}
	if maskDict == nil {
		return options
	}
	if transfer := maskDict.Get(pdfNameTR); transfer != nil {
		if fn, err := e.parseTransferFunction(transfer); err == nil {
			for i := 0; i < 256; i++ {
				options.Transfer[i] = evaluateTransferByte(fn, float64(i)/255.0)
			}
			options.TransferActive = true
		}
	}

	colorSpace, ok := e.resolveSoftMaskBlendingColorSpace(groupDict)
	if !ok || colorSpace == nil {
		return options
	}
	values := defaultColorValues(colorSpace.Type().String(), colorSpace)
	if bc, ok := e.resolveArrayObject(maskDict.Get(pdfNameBC)); ok {
		values = numericColorOperandsFromArray(bc)
	}
	rgba := colorSpace.ConvertToRGBA(values)
	options.HasBackdrop = true
	options.BackdropRGB = [3]uint8{rgba.R, rgba.G, rgba.B}
	options.BackdropLum = softMaskBackdropLuminosity(rgba.R, rgba.G, rgba.B)
	return options
}

func (e *Evaluator) resolveSoftMaskBlendingColorSpace(groupDict *entity.Dict) (colorspace.ColorSpace, bool) {
	if groupDict == nil {
		return nil, false
	}
	csObj := groupDict.Get(pdfNameCS)
	if csObj == nil {
		return nil, false
	}
	if parsed, ok := e.resolveTypedGraphicsColorSpace(csObj); ok {
		return parsed, true
	}
	name, ok := e.resolveImageColorSpace(csObj)
	if !ok {
		return nil, false
	}
	switch name {
	case "DeviceGray":
		return colorspace.NewDeviceGray(), true
	case "DeviceRGB":
		return colorspace.NewDeviceRGB(), true
	case "DeviceCMYK":
		return colorspace.NewDeviceCMYK(), true
	default:
		return nil, false
	}
}

func numericColorOperandsFromArray(arr *entity.Array) []float64 {
	if arr == nil {
		return nil
	}
	values := make([]float64, 0, arr.Len())
	for i := 0; i < arr.Len(); i++ {
		value, err := getNumberOperand(arr.Get(i))
		if err != nil {
			continue
		}
		values = append(values, clamp(value, 0, 1))
	}
	return values
}

func softMaskBackdropLuminosity(r, g, b uint8) uint8 {
	return uint8((30*int(r) + 59*int(g) + 11*int(b) + 50) / 100)
}

func (e *Evaluator) resolveDictObject(obj entity.Object) (*entity.Dict, bool) {
	resolved := e.resolveResourceEntryObject(obj, 0)
	if streamObj, ok := resolved.(*entity.Stream); ok {
		resolved = streamObj.Dict()
	}
	dict, ok := resolved.(*entity.Dict)
	return dict, ok && dict != nil
}

func (e *Evaluator) resolveArrayObject(obj entity.Object) (*entity.Array, bool) {
	resolved := e.resolveResourceEntryObject(obj, 0)
	arr, ok := resolved.(*entity.Array)
	return arr, ok && arr != nil
}

func (e *Evaluator) resolveFormResources(obj entity.Object) (*entity.Dict, bool) {
	return e.resolveDictObject(obj)
}

func isTransparencyGroupDict(dict *entity.Dict) bool {
	if dict == nil {
		return false
	}
	if subtype, ok := dict.Get(pdfNameS).(entity.Name); ok {
		return strings.EqualFold(subtype.Value(), "Transparency")
	}
	return false
}

func (e *Evaluator) formTransparencyGroupRequired(isolated, knockout bool, resources *entity.Dict) bool {
	if isolated || e.currentStateNeedsTransparencyGroup(knockout) {
		return true
	}
	return e.resourcesNeedTransparencyGroup(resources)
}

func (e *Evaluator) currentStateNeedsTransparencyGroup(knockout bool) bool {
	if knockout || e.graphics == nil {
		return knockout
	}
	if e.graphics.fillAlpha != 1 || e.graphics.strokeAlpha != 1 || e.graphics.alphaIsShape {
		return true
	}
	if normalizeBlendModeName(e.graphics.blendMode) != "Normal" {
		return true
	}
	if canvas, ok := e.canvas.(softMaskPresenceCanvas); ok && canvas.HasSoftMask() {
		return true
	}
	// Poppler SplashOutputDev::checkTransparencyGroup (SplashOutputDev.cc:3838):
	// return transpGroupStack != nullptr && transpGroupStack->shape != nullptr;
	if canvas, ok := e.canvas.(knockoutShapeGroupCanvas); ok && canvas.InKnockoutShapeGroup() {
		return true
	}
	return false
}

func (e *Evaluator) resourcesNeedTransparencyGroup(resources *entity.Dict) bool {
	if resources == nil {
		return false
	}
	extGStateObj := e.resolveResourceEntryObject(resources.Get(pdfNameExtGState), 0)
	if streamObj, ok := extGStateObj.(*entity.Stream); ok {
		extGStateObj = streamObj.Dict()
	}
	extGStates, ok := extGStateObj.(*entity.Dict)
	if !ok || extGStates == nil {
		return false
	}
	for _, key := range extGStates.Keys() {
		gsObj := e.resolveResourceEntryObject(extGStates.Get(key), 0)
		if streamObj, ok := gsObj.(*entity.Stream); ok {
			gsObj = streamObj.Dict()
		}
		if gsDict, ok := gsObj.(*entity.Dict); ok && e.extGStateNeedsTransparencyGroup(gsDict) {
			return true
		}
	}
	return false
}

func (e *Evaluator) extGStateNeedsTransparencyGroup(gsDict *entity.Dict) bool {
	if gsDict == nil {
		return false
	}
	if blendMode := gsDict.Get(pdfNameBM); blendMode != nil {
		if name, ok := e.firstSupportedBlendModeName(blendMode, 0); ok && normalizeBlendModeName(name) != "Normal" {
			return true
		}
	}
	for _, key := range []entity.Name{entity.Name("ca"), entity.Name("CA")} {
		if alphaObj := gsDict.Get(key); alphaObj != nil {
			if value, err := getNumberOperand(alphaObj); err == nil && clamp(value, 0, 1) != 1 {
				return true
			}
		}
	}
	if alphaIsShape, ok := gsDict.Get(pdfNameAIS).(*entity.Boolean); ok && alphaIsShape.Value() {
		return true
	}
	if softMask := gsDict.Get(pdfNameSMask); softMask != nil {
		if name, ok := softMask.(entity.Name); !ok || !strings.EqualFold(name.Value(), "None") {
			return true
		}
	}
	return false
}

func boolDictValue(dict *entity.Dict, key entity.Name, fallback bool) bool {
	if dict == nil {
		return fallback
	}
	if value, ok := dict.Get(key).(*entity.Boolean); ok {
		return value.Value()
	}
	return fallback
}

func numericArray4(arr *entity.Array) ([4]float64, bool) {
	var out [4]float64
	if arr == nil || arr.Len() != 4 {
		return out, false
	}
	for i := 0; i < 4; i++ {
		value, err := getNumberOperand(arr.Get(i))
		if err != nil {
			return out, false
		}
		out[i] = value
	}
	return out, true
}

func numericMatrix6(arr *entity.Array) [6]float64 {
	matrix := [6]float64{1, 0, 0, 1, 0, 0}
	if arr == nil || arr.Len() != 6 {
		return matrix
	}
	for i := 0; i < 6; i++ {
		value, err := getNumberOperand(arr.Get(i))
		if err != nil {
			matrix[i] = 0
			continue
		}
		matrix[i] = value
	}
	return matrix
}

func (e *Evaluator) applyBlendModeObject(obj entity.Object) {
	name, ok := e.firstSupportedBlendModeName(obj, 0)
	if !ok {
		name = "Normal"
	}
	e.graphics.blendMode = name
	if setter, ok := e.canvas.(blendModeSetter); ok {
		setter.SetBlendMode(name)
	}
}

func (e *Evaluator) firstSupportedBlendModeName(obj entity.Object, depth int) (string, bool) {
	if obj == nil || depth > 8 {
		return "", false
	}
	switch v := obj.(type) {
	case entity.Name:
		return supportedBlendModeName(v.Value())
	case entity.Ref:
		if e.xref == nil {
			return "", false
		}
		resolved, err := e.xref.Fetch(v)
		if err != nil {
			return "", false
		}
		return e.firstSupportedBlendModeName(resolved, depth+1)
	case *entity.Array:
		for i := 0; i < v.Len(); i++ {
			if name, ok := e.firstSupportedBlendModeName(v.Get(i), depth+1); ok {
				return name, true
			}
		}
	}
	return "", false
}

func supportedBlendModeName(name string) (string, bool) {
	normalized := normalizeBlendModeName(name)
	switch normalized {
	case "Compatible":
		return "Normal", true
	case "Normal", "Multiply", "Screen", "Overlay", "Darken", "Lighten",
		"ColorDodge", "ColorBurn", "HardLight", "SoftLight", "Difference", "Exclusion",
		"Hue", "Saturation", "Color", "Luminosity":
		return normalized, true
	default:
		return "", false
	}
}

func normalizeBlendModeName(name string) string {
	name = strings.TrimPrefix(strings.TrimSpace(name), "/")
	if name == "" {
		return ""
	}
	lower := strings.ToLower(name)
	switch lower {
	case "colordodge":
		return "ColorDodge"
	case "colorburn":
		return "ColorBurn"
	case "hardlight":
		return "HardLight"
	case "softlight":
		return "SoftLight"
	default:
		return strings.ToUpper(lower[:1]) + lower[1:]
	}
}

func (e *Evaluator) applyTransferObject(obj entity.Object) {
	switch v := obj.(type) {
	case entity.Name:
		if v.Value() == "Default" || v.Value() == "Identity" {
			e.graphics.transferActive = false
		}
		return
	case *entity.Null:
		return
	}

	if arr, ok := obj.(*entity.Array); ok {
		if arr.Len() != 4 {
			return
		}
		var funcs [4]entity.Function
		for i := 0; i < 4; i++ {
			fn, err := e.parseTransferFunction(arr.Get(i))
			if err != nil {
				return
			}
			funcs[i] = fn
		}
		e.setTransferFunctions(funcs[:])
		return
	}

	fn, err := e.parseTransferFunction(obj)
	if err != nil {
		return
	}
	e.setTransferFunctions([]entity.Function{fn})
}

func (e *Evaluator) parseTransferFunction(obj entity.Object) (entity.Function, error) {
	if ref, ok := obj.(entity.Ref); ok && e.xref != nil {
		resolved, err := e.xref.Fetch(ref)
		if err != nil {
			return nil, err
		}
		obj = resolved
	}
	fn, err := e.parseShadingFunctionObject(obj)
	if err != nil {
		return nil, err
	}
	if fn.GetInputSize() != 1 || fn.GetOutputSize() != 1 {
		return nil, fmt.Errorf("invalid transfer function dimensions")
	}
	return fn, nil
}

func (e *Evaluator) setTransferFunctions(funcs []entity.Function) {
	if len(funcs) == 0 || funcs[0] == nil {
		e.graphics.transferActive = false
		return
	}

	var red, green, blue, gray [256]uint8
	for i := 0; i < 256; i++ {
		x := float64(i) / 255.0
		if len(funcs) == 4 {
			red[i] = evaluateTransferByte(funcs[0], x)
			green[i] = evaluateTransferByte(funcs[1], x)
			blue[i] = evaluateTransferByte(funcs[2], x)
			gray[i] = evaluateTransferByte(funcs[3], x)
			continue
		}
		value := evaluateTransferByte(funcs[0], x)
		red[i] = value
		green[i] = value
		blue[i] = value
		gray[i] = value
	}

	e.graphics.transferRed = red
	e.graphics.transferGreen = green
	e.graphics.transferBlue = blue
	e.graphics.transferGray = gray
	e.graphics.transferActive = true
	e.everUsedTransfer = true
	e.invalidateCanvasSync()
}

func evaluateTransferByte(fn entity.Function, x float64) uint8 {
	output, err := fn.Evaluate([]float64{x})
	if err != nil || len(output) == 0 {
		return uint8(x*255.0 + 0.5)
	}
	y := clamp(output[0], 0, 1)
	return uint8(y*255.0 + 0.5)
}
