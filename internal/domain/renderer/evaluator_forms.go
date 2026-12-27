package renderer

import (
	"fmt"
	"strings"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
	"github.com/dh-kam/pdf-go/internal/domain/errors"
)

// XObject handling
func (e *Evaluator) invokeXObject(op Operator) error {
	if len(op.Operands) < 1 {
		return fmt.Errorf("do operator requires 1 operand")
	}

	xname, ok := op.Operands[0].(entity.Name)
	if !ok {
		return fmt.Errorf("do operand is not a name")
	}

	// Get XObject from resources
	if !e.hasResourceFrames() {
		return errors.NotFound("get_xobject", fmt.Errorf("no resources available"))
	}

	xobjVal := e.getResourceEntry(pdfNameXObject, xname)
	if xobjVal == nil {
		return errors.NotFound("get_xobject", fmt.Errorf("xobject %s not found", xname))
	}

	// XObject should be a stream dictionary
	xobj, ok := xobjVal.(*entity.Stream)
	if !ok {
		return fmt.Errorf("xobject %s is not a stream", xname)
	}

	if e.ocHidden() {
		return nil
	}

	// Get XObject subtype to determine how to handle it
	dict := xobj.Dict()
	if ocObj := dict.GetRaw(pdfNameOC); ocObj != nil && !e.isOptionalContentVisible(ocObj) {
		return nil
	}
	subtypeVal := dict.Get(pdfNameSubtype)
	if subtypeVal == nil {
		return fmt.Errorf("xobject %s has no subtype", xname)
	}

	subtype, ok := subtypeVal.(entity.Name)
	if !ok {
		return fmt.Errorf("xobject subtype is not a name")
	}

	switch strings.TrimPrefix(subtype.Value(), "/") {
	case "Form":
		// Form XObject - evaluate its content stream
		return e.evaluateFormXObject(xobj, xname)
	case "Image":
		// Image XObject - handle image rendering
		return e.evaluateImageXObject(xobj, xname)
	default:
		return fmt.Errorf("unsupported XObject Subtype: %s", subtype)
	}
}

// evaluateFormXObject evaluates a form XObject's content stream.
func (e *Evaluator) evaluateFormXObject(xobj *entity.Stream, name entity.Name) error {
	if xobj == nil {
		return errors.Invalid("evaluate_form_xobject", fmt.Errorf("nil form XObject"))
	}
	if e.formDepth >= maxFormRecursionDepth {
		return errors.Invalid("evaluate_form_xobject", fmt.Errorf("form XObject recursion depth (%d) exceeded", maxFormRecursionDepth))
	}
	if e.activeForms == nil {
		e.activeForms = make(map[*entity.Stream]struct{})
	}
	if _, active := e.activeForms[xobj]; active {
		return errors.Invalid("evaluate_form_xobject", fmt.Errorf("cyclic form XObject reference: %s", name))
	}
	e.activeForms[xobj] = struct{}{}
	e.formDepth++
	defer func() {
		delete(e.activeForms, xobj)
		e.formDepth--
	}()

	content, err := e.formOperatorContentForExecution(xobj)
	if err != nil {
		return err
	}

	// Save current graphics state
	if err := e.saveState(); err != nil {
		return err
	}
	e.preserveNonEmptyCallerPathOnSavedState()
	restoreState := true
	defer func() {
		if restoreState {
			_ = e.restoreState()
		}
	}()

	// Poppler's Gfx::drawForm kills any pre-existing path before applying the
	// form matrix/BBox, while keeping the caller state available for restore.
	e.clearCurrentPathForForm()

	// Get form's dictionary for additional parameters
	dict := xobj.Dict()

	// Get form's matrix (transformation) if present
	matrixVal := dict.Get(pdfNameMatrix)
	if matrixVal != nil {
		if matrixArr, ok := matrixVal.(*entity.Array); ok && matrixArr.Len() == 6 {
			var formMatrix [6]float64
			for i := 0; i < 6; i++ {
				if elem := matrixArr.Get(i); elem != nil {
					num, err := getNumberOperand(elem)
					if err == nil {
						formMatrix[i] = num
					}
				}
			}
			// Concatenate form's matrix with current CTM
			e.concatenateMatrixToCTM(formMatrix)
		}
	}
	e.graphics.baseTransform = e.graphics.transform

	// Get form's resources if present, otherwise use current resources
	var formResources *entity.Dict
	resourcesVal := dict.Get(pdfNameResources)
	if resourcesVal != nil {
		if ref, ok := resourcesVal.(entity.Ref); ok && e.xref != nil {
			fetched, err := e.xref.Fetch(ref)
			if err == nil {
				resourcesVal = fetched
			}
		}
		if resourcesStream, ok := resourcesVal.(*entity.Stream); ok {
			resourcesVal = resourcesStream.Dict()
		}
		if resourcesDict, ok := resourcesVal.(*entity.Dict); ok {
			formResources = resourcesDict
		}
	}
	defer e.pushResources(formResources)()

	// Apply form bounding box clipping when present.
	bboxVal := dict.Get(pdfNameBBox)
	var bbox [4]float64
	hasBBox := false
	if bboxVal != nil {
		if bboxArr, ok := bboxVal.(*entity.Array); ok {
			if err := e.applyFormBBoxClip(bboxArr); err != nil {
				return errors.Invalid("form_bbox_clip", err)
			}
			bbox, hasBBox = numericArray4(bboxArr)
			e.clearCurrentPathForForm()
		}
	}

	if groupController, ok := e.canvas.(transparencyGroupCanvas); ok && hasBBox && e.envFormTransparencyGroup {
		if groupDict, ok := e.resolveDictObject(dict.Get(pdfNameGroup)); ok && isTransparencyGroupDict(groupDict) {
			isolated := boolDictValue(groupDict, pdfNameI, false)
			knockout := boolDictValue(groupDict, pdfNameK, false)
			if e.formTransparencyGroupRequired(isolated, knockout, formResources) {
				if deviceGroupController, ok := e.canvas.(transparencyGroupDeviceBBoxCanvas); ok {
					x0, y0, x1, y1 := transformedBBoxBounds(e.graphics.transform, bbox)
					deviceBBox := [4]float64{x0, y0, x1, y1}
					if croppedController, ok := e.canvas.(transparencyGroupCroppedDeviceBBoxCanvas); ok && e.envFormTransparencyGroupCrop {
						tx, ty, err := croppedController.BeginTransparencyGroupCroppedDeviceBBox(deviceBBox, isolated, knockout)
						if err != nil {
							return err
						}
						e.graphics.transform[4] -= float64(tx)
						if e.canvasYDownBase() {
							// y-down CTM: the cropped group origin shift is a
							// plain device translation in both axes.
							e.graphics.transform[5] -= float64(ty)
						} else {
							e.graphics.transform[5] += float64(ty)
						}
						e.graphics.baseTransform = e.graphics.transform
					} else if err := deviceGroupController.BeginTransparencyGroupDeviceBBox(deviceBBox, isolated, knockout); err != nil {
						return err
					}
				} else if err := groupController.BeginTransparencyGroup(bbox, isolated, knockout); err != nil {
					return err
				}
				// A Form transparency group composites through the soft mask active
				// at Do time (Poppler's parent Splash state keeps its softMask for
				// the paintTransparencyGroup composite). Begin captured the parent
				// mask as savedSoftMask (restored by PaintTransparencyGroup); only
				// now — AFTER capture — clear it so the group's content renders in a
				// fresh-child state. Clearing before Begin snapshotted a nil mask, so
				// an ExtGState luminosity SMask at Do (e.g. an Illustrator drop
				// shadow) was ignored at composite and the group flooded its bbox.
				if softMaskController, ok := e.canvas.(softMaskGroupCanvas); ok {
					softMaskController.ClearSoftMask()
				}
				// A Form transparency group composites with the fill/stroke alpha
				// active at Do time (Poppler restores the parent state before
				// paintTransparencyGroup). BeginTransparencyGroup captured that
				// parent alpha above as the group's savedFillAlpha/savedStrokeAlpha
				// (restored by PaintTransparencyGroup for the composite). Only now —
				// AFTER the parent alpha is captured — reset to 1.0 so the group's
				// content renders in a fresh-child state. Resetting before Begin
				// clobbered a low parent /ca (e.g. 0.05), making the composite opaque
				// where Poppler shows a faint tint.
				e.graphics.fillAlpha = 1
				e.graphics.strokeAlpha = 1
				e.syncCanvasFillAlpha()
				e.syncCanvasStrokeAlpha()
				// A Form transparency group composites with the blend mode active at
				// Do time (Poppler restores the parent state before paint), so
				// BeginTransparencyGroup captured the parent blend as savedBlendFunc
				// (restored by PaintTransparencyGroup for the composite). Only now —
				// AFTER capture — reset to Normal so the group's content renders in a
				// fresh-child state (Poppler's child Splash uses Normal blend). Resetting
				// before Begin captured Normal instead of the parent's Multiply/Overlay,
				// so the composite used Normal where Poppler used the parent blend.
				if setter, ok := e.canvas.(blendModeSetter); ok {
					setter.SetBlendMode("Normal")
				}
				e.graphics.blendMode = "Normal"
				e.invalidateCanvasSync()
				if err := e.executeFormOperatorContent(content); err != nil {
					_ = groupController.DiscardTransparencyGroup()
					return errors.Invalid("evaluate_form_xobject", err)
				}
				// Restore the caller state BEFORE compositing: Poppler's
				// Gfx::drawForm calls restoreStateStack and only then
				// paintTransparencyGroup, so the form BBox clip (applied before
				// Begin) is NOT active at composite time — only the caller's
				// clip is. Compositing under the BBox clip binary-rejected the
				// fractional edge column that Poppler's composite keeps (DallE
				// p63/p67: card right edge at x=700.0 exactly, xMaxI=699 cut
				// the 12.5%-coverage column the group content carried).
				if err := e.restoreState(); err != nil {
					restoreState = false
					_ = groupController.DiscardTransparencyGroup()
					return err
				}
				restoreState = false
				if err := groupController.PaintTransparencyGroup(); err != nil {
					return err
				}
				return nil
			}
		}
	}

	if err := e.executeFormOperatorContent(content); err != nil {
		return errors.Invalid("evaluate_form_xobject", err)
	}

	return nil
}

// EvaluateFormXObject evaluates a Form XObject stream with the current evaluator state.
func (e *Evaluator) EvaluateFormXObject(xobj *entity.Stream, name entity.Name) error {
	return e.evaluateFormXObject(xobj, name)
}

func (e *Evaluator) clearCurrentPathForForm() {
	if e.graphics == nil {
		return
	}
	e.clearCurrentPath()
	e.graphics.pendingClip = false
	e.graphics.pendingClipMode = ClipNonZeroWinding
}

func (e *Evaluator) clearCurrentPath() {
	if e == nil || e.graphics == nil {
		return
	}
	if e.graphics.path == nil {
		e.graphics.path = NewPath()
	} else {
		e.graphics.path.Clear()
	}
	if e.graphics.rawPath == nil {
		e.graphics.rawPath = NewPath()
	} else {
		e.graphics.rawPath.Clear()
	}
}

func (e *Evaluator) currentRawPath() *Path {
	if e == nil || e.graphics == nil {
		return nil
	}
	if e.graphics.rawPath == nil {
		e.graphics.rawPath = NewPath()
	}
	return e.graphics.rawPath
}

type formOperatorContent struct {
	ops  []Operator
	data []byte
}

type readOnlyFormOperatorCache interface {
	GetReadOnly(xobj *entity.Stream) ([]Operator, bool)
}

func (e *Evaluator) sharedFormOperators(xobj *entity.Stream) ([]Operator, bool) {
	if e.sharedFormCache == nil {
		return nil, false
	}
	if ro, ok := e.sharedFormCache.(readOnlyFormOperatorCache); ok {
		return ro.GetReadOnly(xobj)
	}
	return e.sharedFormCache.Get(xobj)
}

func (e *Evaluator) formOperatorContentForExecution(xobj *entity.Stream) (formOperatorContent, error) {
	if xobj == nil {
		return formOperatorContent{}, errors.Invalid("decode_form_xobject", fmt.Errorf("nil form xobject"))
	}

	if cached, ok := e.formOperatorCache[xobj]; ok {
		return formOperatorContent{ops: cached}, nil
	}

	if cached, ok := e.sharedFormOperators(xobj); ok {
		e.ensureFormOperatorCache()[xobj] = cached
		return formOperatorContent{ops: cached}, nil
	}

	data, err := e.decodeEntityStreamWithSizeHint(xobj, formStreamDecodeSizeHint(xobj))
	if err != nil {
		return formOperatorContent{}, errors.Invalid("decode_form_xobject", err)
	}

	if e.shouldStreamFirstFormUse(xobj, data) {
		return formOperatorContent{data: data}, nil
	}

	ops, err := e.parseOperatorsOnly(data)
	if err != nil {
		return formOperatorContent{}, errors.Invalid("evaluate_form_xobject", err)
	}
	e.ensureFormOperatorCache()[xobj] = ops
	if e.sharedFormCache != nil {
		e.sharedFormCache.Set(xobj, ops)
	}
	return formOperatorContent{ops: ops}, nil
}

func (e *Evaluator) shouldStreamFirstFormUse(xobj *entity.Stream, data []byte) bool {
	if len(data) == 0 {
		return false
	}
	if e.formStreamUseCount == nil {
		e.formStreamUseCount = make(map[*entity.Stream]int)
	}
	count := e.formStreamUseCount[xobj]
	e.formStreamUseCount[xobj] = count + 1
	return count == 0
}

func (e *Evaluator) executeFormOperatorContent(content formOperatorContent) error {
	// Mirror Poppler Gfx::drawForm (Gfx.cc:4833, 4885-4910, 5431-5450):
	// isolate the form's q/Q stack so an unbalanced Q inside the form cannot
	// pop the form's matrix/BBox clip or caller state, and unwind any excess q.
	prevFloor := e.stateStackFloor
	formFloor := len(e.stateStack)
	e.stateStackFloor = formFloor
	defer func() {
		for len(e.stateStack) > formFloor {
			if err := e.restoreState(); err != nil {
				break
			}
		}
		e.stateStackFloor = prevFloor
	}()

	if content.ops != nil {
		e.executeCachedOperators(content.ops)
		return nil
	}
	if len(content.data) == 0 {
		return nil
	}
	return e.parseOperatorsForImmediateExecution(content.data, func(op Operator) {
		if err := e.executeOperator(op); err != nil {
			return
		}
	})
}

func (e *Evaluator) cachedFormOperators(xobj *entity.Stream) ([]Operator, error) {
	if xobj == nil {
		return nil, errors.Invalid("decode_form_xobject", fmt.Errorf("nil form xobject"))
	}

	if cached, ok := e.formOperatorCache[xobj]; ok {
		return cached, nil
	}

	if cached, ok := e.sharedFormOperators(xobj); ok {
		e.ensureFormOperatorCache()[xobj] = cached
		return cached, nil
	}

	data, err := e.decodeEntityStreamWithSizeHint(xobj, formStreamDecodeSizeHint(xobj))
	if err != nil {
		return nil, errors.Invalid("decode_form_xobject", err)
	}

	ops, err := e.parseOperatorsOnly(data)
	if err != nil {
		return nil, errors.Invalid("evaluate_form_xobject", err)
	}
	e.ensureFormOperatorCache()[xobj] = ops
	if e.sharedFormCache != nil {
		e.sharedFormCache.Set(xobj, ops)
	}
	return ops, nil
}

func formStreamDecodeSizeHint(xobj *entity.Stream) int {
	if xobj == nil || xobj.Dict() == nil {
		return 0
	}
	subtype, _ := xobj.Dict().Get(pdfNameSubtype).(entity.Name)
	if strings.TrimPrefix(subtype.Value(), "/") != "Form" {
		return 0
	}
	rawLen := len(xobj.RawBytes())
	const mediumFormDecodeHintMin = 32 << 10
	const largeFormDecodeHintMin = 128 << 10
	if rawLen < mediumFormDecodeHintMin {
		return 0
	}
	const maxFormDecodeSizeHint = 64 << 20
	multiplier := 6
	if rawLen >= largeFormDecodeHintMin {
		multiplier = 16
	}
	hint := rawLen * multiplier
	if hint <= 0 || hint > maxFormDecodeSizeHint {
		return 0
	}
	return hint
}

func (e *Evaluator) applyFormBBoxClip(bboxArr *entity.Array) error {
	if bboxArr == nil || bboxArr.Len() != 4 {
		return nil
	}

	x0, err := getNumberOperand(bboxArr.Get(0))
	if err != nil {
		return fmt.Errorf("bbox x0 is not a number: %w", err)
	}
	y0, err := getNumberOperand(bboxArr.Get(1))
	if err != nil {
		return fmt.Errorf("bbox y0 is not a number: %w", err)
	}
	x1, err := getNumberOperand(bboxArr.Get(2))
	if err != nil {
		return fmt.Errorf("bbox x1 is not a number: %w", err)
	}
	y1, err := getNumberOperand(bboxArr.Get(3))
	if err != nil {
		return fmt.Errorf("bbox y1 is not a number: %w", err)
	}

	tx0, ty0 := e.transformPoint(x0, y0)
	tx1, ty1 := e.transformPoint(x1, y0)
	tx2, ty2 := e.transformPoint(x1, y1)
	tx3, ty3 := e.transformPoint(x0, y1)

	clipPath := NewPath()
	clipPath.AddRect(tx0, ty0, tx1, ty1, tx2, ty2, tx3, ty3)

	e.graphics.pathClip = clipPath
	e.setCurrentPathClipBounds(clipPath)
	e.graphics.clipMode = ClipNonZeroWinding
	if e.canvas != nil {
		e.applyClippingPath()
	}

	return nil
}
