package renderer

import (
	"fmt"
	"math"
	"os"
	"strings"
)

// Path Construction Operators

// moveTo begins a new subpath by moving to (x, y) - 'm' operator.
func (e *Evaluator) moveTo(op Operator) error {
	if len(op.Operands) < 2 {
		return fmt.Errorf("m operator requires 2 operands")
	}

	x, err := getNumberOperand(op.Operands[0])
	if err != nil {
		return fmt.Errorf("m operator: invalid x coordinate: %w", err)
	}

	y, err := getNumberOperand(op.Operands[1])
	if err != nil {
		return fmt.Errorf("m operator: invalid y coordinate: %w", err)
	}

	// Apply current transform matrix to get user space coordinates
	tx, ty := e.transformPoint(x, y)

	// Add move-to element to path
	e.graphics.path.MoveTo(tx, ty)
	if rawPath := e.currentRawPath(); rawPath != nil {
		rawPath.MoveTo(x, y)
	}

	return nil
}

// lineTo appends a straight line segment from the current point to (x, y) - 'l' operator.
func (e *Evaluator) lineTo(op Operator) error {
	if len(op.Operands) < 2 {
		return fmt.Errorf("l operator requires 2 operands")
	}

	x, err := getNumberOperand(op.Operands[0])
	if err != nil {
		return fmt.Errorf("l operator: invalid x coordinate: %w", err)
	}

	y, err := getNumberOperand(op.Operands[1])
	if err != nil {
		return fmt.Errorf("l operator: invalid y coordinate: %w", err)
	}

	// Apply current transform matrix
	tx, ty := e.transformPoint(x, y)

	// Add line-to element to path
	e.graphics.path.LineTo(tx, ty)
	if rawPath := e.currentRawPath(); rawPath != nil {
		rawPath.LineTo(x, y)
	}

	return nil
}

// curveTo appends a cubic Bézier curve - 'c' operator.
// Operands: x1 y1 x2 y2 x y
func (e *Evaluator) curveTo(op Operator) error {
	if len(op.Operands) < 6 {
		return fmt.Errorf("c operator requires 6 operands")
	}

	x1, err := getNumberOperand(op.Operands[0])
	if err != nil {
		return fmt.Errorf("c operator: invalid x1 coordinate: %w", err)
	}

	y1, err := getNumberOperand(op.Operands[1])
	if err != nil {
		return fmt.Errorf("c operator: invalid y1 coordinate: %w", err)
	}

	x2, err := getNumberOperand(op.Operands[2])
	if err != nil {
		return fmt.Errorf("c operator: invalid x2 coordinate: %w", err)
	}

	y2, err := getNumberOperand(op.Operands[3])
	if err != nil {
		return fmt.Errorf("c operator: invalid y2 coordinate: %w", err)
	}

	x, err := getNumberOperand(op.Operands[4])
	if err != nil {
		return fmt.Errorf("c operator: invalid x coordinate: %w", err)
	}

	y, err := getNumberOperand(op.Operands[5])
	if err != nil {
		return fmt.Errorf("c operator: invalid y coordinate: %w", err)
	}

	// Apply current transform matrix
	tx1, ty1 := e.transformPoint(x1, y1)
	tx2, ty2 := e.transformPoint(x2, y2)
	tx, ty := e.transformPoint(x, y)

	// Add curve-to element to path
	e.graphics.path.CurveTo(tx1, ty1, tx2, ty2, tx, ty)
	if rawPath := e.currentRawPath(); rawPath != nil {
		rawPath.CurveTo(x1, y1, x2, y2, x, y)
	}

	return nil
}

// curveToNoFirstControl appends a cubic Bézier curve with first control point = current point - 'v' operator.
// Operands: x2 y2 x y
func (e *Evaluator) curveToNoFirstControl(op Operator) error {
	if len(op.Operands) < 4 {
		return fmt.Errorf("v operator requires 4 operands")
	}

	// First control point is the current point
	cx, cy := e.graphics.path.CurrentPoint()
	rawCX, rawCY := 0.0, 0.0
	if rawPath := e.currentRawPath(); rawPath != nil {
		rawCX, rawCY = rawPath.CurrentPoint()
	}

	x2, err := getNumberOperand(op.Operands[0])
	if err != nil {
		return fmt.Errorf("v operator: invalid x2 coordinate: %w", err)
	}

	y2, err := getNumberOperand(op.Operands[1])
	if err != nil {
		return fmt.Errorf("v operator: invalid y2 coordinate: %w", err)
	}

	x, err := getNumberOperand(op.Operands[2])
	if err != nil {
		return fmt.Errorf("v operator: invalid x coordinate: %w", err)
	}

	y, err := getNumberOperand(op.Operands[3])
	if err != nil {
		return fmt.Errorf("v operator: invalid y coordinate: %w", err)
	}

	// Apply current transform matrix
	tx2, ty2 := e.transformPoint(x2, y2)
	tx, ty := e.transformPoint(x, y)

	// Add curve-to element to path
	e.graphics.path.CurveTo(cx, cy, tx2, ty2, tx, ty)
	if rawPath := e.currentRawPath(); rawPath != nil {
		rawPath.CurveTo(rawCX, rawCY, x2, y2, x, y)
	}

	return nil
}

// curveToNoLastControl appends a cubic Bézier curve with last control point = end point - 'y' operator.
// Operands: x1 y1 x y
func (e *Evaluator) curveToNoLastControl(op Operator) error {
	if len(op.Operands) < 4 {
		return fmt.Errorf("y operator requires 4 operands")
	}

	x1, err := getNumberOperand(op.Operands[0])
	if err != nil {
		return fmt.Errorf("y operator: invalid x1 coordinate: %w", err)
	}

	y1, err := getNumberOperand(op.Operands[1])
	if err != nil {
		return fmt.Errorf("y operator: invalid y1 coordinate: %w", err)
	}

	x, err := getNumberOperand(op.Operands[2])
	if err != nil {
		return fmt.Errorf("y operator: invalid x coordinate: %w", err)
	}

	y, err := getNumberOperand(op.Operands[3])
	if err != nil {
		return fmt.Errorf("y operator: invalid y coordinate: %w", err)
	}

	// Apply current transform matrix
	tx1, ty1 := e.transformPoint(x1, y1)
	tx, ty := e.transformPoint(x, y)

	// Add curve-to element to path (last control point equals end point)
	e.graphics.path.CurveTo(tx1, ty1, tx, ty, tx, ty)
	if rawPath := e.currentRawPath(); rawPath != nil {
		rawPath.CurveTo(x1, y1, x, y, x, y)
	}

	return nil
}

// closePath closes the current subpath - 'h' operator.
func (e *Evaluator) closePath(op Operator) error {
	e.graphics.path.ClosePath()
	if rawPath := e.currentRawPath(); rawPath != nil {
		rawPath.ClosePath()
	}
	return nil
}

// rectangle appends a rectangle to the path - 're' operator.
// Operands: x y width height
func (e *Evaluator) rectangle(op Operator) error {
	if len(op.Operands) < 4 {
		return fmt.Errorf("re operator requires 4 operands")
	}

	x, err := getNumberOperand(op.Operands[0])
	if err != nil {
		return fmt.Errorf("re operator: invalid x coordinate: %w", err)
	}

	y, err := getNumberOperand(op.Operands[1])
	if err != nil {
		return fmt.Errorf("re operator: invalid y coordinate: %w", err)
	}

	width, err := getNumberOperand(op.Operands[2])
	if err != nil {
		return fmt.Errorf("re operator: invalid width: %w", err)
	}

	height, err := getNumberOperand(op.Operands[3])
	if err != nil {
		return fmt.Errorf("re operator: invalid height: %w", err)
	}

	// Rectangle is constructed as: move to (x, y), line to (x+w, y),
	// line to (x+w, y+h), line to (x, y+h), close path
	// Apply transform to each corner and bulk-add to path.
	m := e.graphics.transform
	tx1 := m[0]*x + m[2]*y + m[4]
	ty1 := m[1]*x + m[3]*y + m[5]
	xw := x + width
	yh := y + height
	tx2 := m[0]*xw + m[2]*y + m[4]
	ty2 := m[1]*xw + m[3]*y + m[5]
	tx3 := m[0]*xw + m[2]*yh + m[4]
	ty3 := m[1]*xw + m[3]*yh + m[5]
	tx4 := m[0]*x + m[2]*yh + m[4]
	ty4 := m[1]*x + m[3]*yh + m[5]

	e.graphics.path.AddRect(tx1, ty1, tx2, ty2, tx3, ty3, tx4, ty4)
	if rawPath := e.currentRawPath(); rawPath != nil {
		rawPath.AddRect(x, y, xw, y, xw, yh, x, yh)
	}

	return nil
}

// Path Painting Operators

// strokePath strokes the current path - 'S' operator.
func (e *Evaluator) strokePath() error {
	if e.graphics.path.IsEmpty() {
		return nil
	}

	// If canvas is set, render to it
	if e.canvas != nil && e.shouldPaintStrokePath() {
		e.renderPathToCanvas(false)
	}

	e.applyPendingClipAtPathEnd()

	// Clear the path after rendering
	e.clearCurrentPath()

	return nil
}

// strokeAndClosePath closes and strokes the current path - 's' operator.
func (e *Evaluator) strokeAndClosePath() error {
	// Close the path first
	e.graphics.path.ClosePath()
	if rawPath := e.currentRawPath(); rawPath != nil {
		rawPath.ClosePath()
	}

	return e.strokePath()
}

// fillPath fills the current path using nonzero winding rule - 'f' operator.
func (e *Evaluator) fillPath() error {
	if e.graphics.path.IsEmpty() {
		return nil
	}

	// If canvas is set, render to it
	if e.canvas != nil && e.shouldPaintFillPath() {
		e.renderPathToCanvas(true)
	}

	e.applyPendingClipAtPathEnd()

	// Clear the path after rendering
	e.clearCurrentPath()

	return nil
}

// fillPathEvenOdd fills the current path using even-odd rule - 'f*' operator.
func (e *Evaluator) fillPathEvenOdd() error {
	if e.graphics.path.IsEmpty() {
		return nil
	}

	// If canvas is set, render to it using even-odd rule
	if e.canvas != nil && e.shouldPaintFillPath() {
		e.renderPathToCanvasEvenOdd()
	}

	e.applyPendingClipAtPathEnd()

	// Clear the path after rendering
	e.clearCurrentPath()

	return nil
}

// fillAndStrokePath fills and strokes the current path - 'B' operator.
func (e *Evaluator) fillAndStrokePath() error {
	if e.graphics.path.IsEmpty() {
		return nil
	}

	if e.canvas != nil {
		paintFill := e.shouldPaintFillPath()
		paintStroke := e.shouldPaintStrokePath()
		e.syncCanvasColors()
		if paintFill && paintStroke {
			if fillStrokeCanvas, ok := e.canvas.(interface{ FillAndStroke() }); ok {
				e.replayPathToCanvas()
				fillStrokeCanvas.FillAndStroke()
			} else {
				if !(e.shouldUsePopplerOrderFillPath() && e.tryRenderFillPathInPopplerOrder(false)) {
					e.replayPathToCanvas()
					e.canvas.Fill()
				}
				if !(e.shouldUsePopplerOrderStrokePath() && e.tryRenderStrokePathInPopplerOrder()) {
					e.replayPathToCanvas()
					e.canvas.Stroke()
				}
			}
		} else if paintFill {
			if !(e.shouldUsePopplerOrderFillPath() && e.tryRenderFillPathInPopplerOrder(false)) {
				e.replayPathToCanvas()
				e.canvas.Fill()
			}
		} else if paintStroke {
			if !(e.shouldUsePopplerOrderStrokePath() && e.tryRenderStrokePathInPopplerOrder()) {
				e.replayPathToCanvas()
				e.canvas.Stroke()
			}
		}
	}

	e.applyPendingClipAtPathEnd()

	e.clearCurrentPath()
	return nil
}

// fillAndStrokePathEvenOdd fills and strokes using even-odd rule - 'B*' operator.
func (e *Evaluator) fillAndStrokePathEvenOdd() error {
	if e.graphics.path.IsEmpty() {
		return nil
	}

	if e.canvas != nil {
		paintFill := e.shouldPaintFillPath()
		paintStroke := e.shouldPaintStrokePath()
		e.syncCanvasColors()
		if paintFill && paintStroke {
			if fillStrokeCanvas, ok := e.canvas.(interface{ FillEvenOddAndStroke() }); ok {
				e.replayPathToCanvas()
				fillStrokeCanvas.FillEvenOddAndStroke()
			} else {
				if !(e.shouldUsePopplerOrderFillPath() && e.tryRenderFillPathInPopplerOrder(true)) {
					e.replayPathToCanvas()
					if evenOddCanvas, ok := e.canvas.(interface{ FillEvenOdd() }); ok {
						evenOddCanvas.FillEvenOdd()
					} else {
						e.canvas.Fill()
					}
				}
				if !(e.shouldUsePopplerOrderStrokePath() && e.tryRenderStrokePathInPopplerOrder()) {
					e.replayPathToCanvas()
					e.canvas.Stroke()
				}
			}
		} else if paintFill {
			if !(e.shouldUsePopplerOrderFillPath() && e.tryRenderFillPathInPopplerOrder(true)) {
				e.replayPathToCanvas()
				if evenOddCanvas, ok := e.canvas.(interface{ FillEvenOdd() }); ok {
					evenOddCanvas.FillEvenOdd()
				} else {
					e.canvas.Fill()
				}
			}
		} else if paintStroke {
			if !(e.shouldUsePopplerOrderStrokePath() && e.tryRenderStrokePathInPopplerOrder()) {
				e.replayPathToCanvas()
				e.canvas.Stroke()
			}
		}
	}

	e.applyPendingClipAtPathEnd()

	e.clearCurrentPath()
	return nil
}

func (e *Evaluator) shouldPaintFillPath() bool {
	if e.ocHidden() {
		return false
	}
	return !strings.EqualFold(e.graphics.fillCS, "Pattern") || e.graphics.fillPattern != nil
}

func (e *Evaluator) shouldPaintStrokePath() bool {
	if e.ocHidden() {
		return false
	}
	return !strings.EqualFold(e.graphics.strokeCS, "Pattern") || e.graphics.strokePattern != nil
}

// closeFillAndStrokePath closes, fills, and strokes the current path - 'b' operator.
func (e *Evaluator) closeFillAndStrokePath() error {
	// Close the path first
	e.graphics.path.ClosePath()
	if rawPath := e.currentRawPath(); rawPath != nil {
		rawPath.ClosePath()
	}

	return e.fillAndStrokePath()
}

// closeFillAndStrokePathEvenOdd closes, fills, and strokes using even-odd rule - 'b*' operator.
func (e *Evaluator) closeFillAndStrokePathEvenOdd() error {
	// Close the path first
	e.graphics.path.ClosePath()
	if rawPath := e.currentRawPath(); rawPath != nil {
		rawPath.ClosePath()
	}

	return e.fillAndStrokePathEvenOdd()
}

// endPath ends the current path without filling or stroking - 'n' operator.
func (e *Evaluator) endPath() error {
	e.applyPendingClipAtPathEnd()
	e.clearCurrentPath()
	return nil
}

// renderPathToCanvas renders the current path to the canvas.
func (e *Evaluator) renderPathToCanvas(fill bool) {
	if e.canvas == nil {
		return
	}
	e.syncCanvasColors()
	if fill && e.shouldUsePopplerOrderFillPath() && e.tryRenderFillPathInPopplerOrder(false) {
		return
	}
	if !fill && e.shouldUsePopplerOrderStrokePath() && e.tryRenderStrokePathInPopplerOrder() {
		return
	}
	e.replayPathToCanvas()

	if fill {
		e.canvas.Fill()
	} else {
		e.canvas.Stroke()
	}
}

// renderPathToCanvasEvenOdd renders the current path to canvas using even-odd rule.
func (e *Evaluator) renderPathToCanvasEvenOdd() {
	if e.canvas == nil {
		return
	}
	e.syncCanvasColors()
	if e.shouldUsePopplerOrderFillPath() && e.tryRenderFillPathInPopplerOrder(true) {
		return
	}
	e.replayPathToCanvas()

	if evenOddCanvas, ok := e.canvas.(interface{ FillEvenOdd() }); ok {
		evenOddCanvas.FillEvenOdd()
		return
	}

	e.canvas.Fill()
}

func (e *Evaluator) tryRenderFillPathInPopplerOrder(evenOdd bool) bool {
	canvas, ok := e.canvas.(popplerOrderFillCanvas)
	if !ok || e.graphics == nil || e.graphics.path == nil || e.graphics.path.IsEmpty() {
		return false
	}
	if strings.EqualFold(e.graphics.fillCS, "Pattern") {
		return false
	}
	rawPath := e.graphics.rawPath
	if rawPath == nil || rawPath.IsEmpty() {
		inv, ok := invertMatrix(e.graphics.transform)
		if !ok {
			return false
		}
		rawPath = transformRendererPath(e.graphics.path, inv)
	}
	if rawPath == nil || rawPath.IsEmpty() {
		return false
	}
	if !popplerOrderFillPathCandidate(rawPath) {
		return false
	}
	if pathCanvas, ok := e.canvas.(popplerOrderFillPathCanvas); ok {
		pathCanvas.FillPathObjectWithCTM(rawPath, e.graphics.transform, evenOdd)
		return true
	}
	canvas.FillPathWithCTM(rawPath.Elements(), e.graphics.transform, evenOdd)
	return true
}

func (e *Evaluator) tryRenderStrokePathInPopplerOrder() bool {
	canvas, ok := e.canvas.(popplerOrderStrokeCanvas)
	if !ok || e.graphics == nil || e.graphics.path == nil || e.graphics.path.IsEmpty() {
		return false
	}
	rawPath := e.graphics.rawPath
	if rawPath == nil || rawPath.IsEmpty() {
		inv, ok := invertMatrix(e.graphics.transform)
		if !ok {
			return false
		}
		rawPath = transformRendererPath(e.graphics.path, inv)
	}
	if rawPath == nil || rawPath.IsEmpty() {
		return false
	}
	dash := e.graphics.currentState.GetDashArray()
	if len(dash) > 0 {
		dash = append([]float64(nil), dash...)
	}
	if pathCanvas, ok := e.canvas.(popplerOrderStrokePathCanvas); ok {
		pathCanvas.StrokePathObjectWithCTM(
			rawPath,
			e.graphics.transform,
			e.graphics.lineWidth,
			dash,
			e.graphics.currentState.GetDashPhase(),
		)
	} else {
		canvas.StrokePathWithCTM(
			rawPath.Elements(),
			e.graphics.transform,
			e.graphics.lineWidth,
			dash,
			e.graphics.currentState.GetDashPhase(),
		)
	}
	return true
}

func (e *Evaluator) shouldUsePopplerOrderStrokePath() bool {
	return os.Getenv("PDF_DISABLE_SPLASH_POPPLER_ORDER_STROKE_PATH") != "1"
}

func (e *Evaluator) shouldUsePopplerOrderFillPath() bool {
	return os.Getenv("PDF_DISABLE_SPLASH_POPPLER_ORDER_FILL_PATH") != "1"
}

func popplerOrderFillPathCandidate(path *Path) bool {
	if path == nil || path.IsEmpty() {
		return false
	}
	elementCount := path.ElementCount()
	if elementCount > 64 {
		return false
	}
	moveCount := 0
	curveCount := 0
	closeCount := 0
	for i := 0; i < elementCount; i++ {
		typ, _, _, _, _, _, _, ok := path.ElementAt(i)
		if !ok {
			continue
		}
		switch typ {
		case PathMoveTo:
			moveCount++
		case PathClose:
			closeCount++
		case PathCurveTo:
			curveCount++
		}
	}
	hasClose := closeCount > 0
	hasCurve := curveCount > 0
	if !hasClose && !hasCurve {
		return false
	}
	xMin, yMin, xMax, yMax := path.GetBounds()
	width := xMax - xMin
	height := yMax - yMin
	if width <= 0 || height <= 0 {
		return false
	}
	if width <= 40 && height <= 40 {
		return true
	}
	return moderateClosedCurvedPopplerOrderFillPathCandidate(elementCount, moveCount, curveCount, closeCount, width, height)
}

func moderateClosedCurvedPopplerOrderFillPathCandidate(elementCount, moveCount, curveCount, closeCount int, width, height float64) bool {
	if elementCount > 64 || moveCount > 8 || curveCount < 4 || closeCount == 0 {
		return false
	}
	return width <= 260 && height <= 240
}

func invertMatrix(m [6]float64) ([6]float64, bool) {
	det := m[0]*m[3] - m[1]*m[2]
	if math.Abs(det) < 1e-12 {
		return [6]float64{}, false
	}
	invDet := 1.0 / det
	return [6]float64{
		m[3] * invDet,
		-m[1] * invDet,
		-m[2] * invDet,
		m[0] * invDet,
		(m[2]*m[5] - m[3]*m[4]) * invDet,
		(m[1]*m[4] - m[0]*m[5]) * invDet,
	}, true
}

func transformRendererPath(path *Path, matrix [6]float64) *Path {
	if path == nil {
		return nil
	}
	out := NewPath()
	for i := 0; i < path.ElementCount(); i++ {
		typ, x1, y1, x2, y2, x, y, ok := path.ElementAt(i)
		if !ok {
			continue
		}
		switch typ {
		case PathMoveTo:
			tx, ty := transformPointWithMatrix(matrix, x, y)
			out.MoveTo(tx, ty)
		case PathLineTo:
			tx, ty := transformPointWithMatrix(matrix, x, y)
			out.LineTo(tx, ty)
		case PathCurveTo:
			tx1, ty1 := transformPointWithMatrix(matrix, x1, y1)
			tx2, ty2 := transformPointWithMatrix(matrix, x2, y2)
			tx, ty := transformPointWithMatrix(matrix, x, y)
			out.CurveTo(tx1, ty1, tx2, ty2, tx, ty)
		case PathClose:
			out.ClosePath()
		}
	}
	return out
}

func (e *Evaluator) replayPathToCanvas() {
	if e.canvas == nil {
		return
	}
	path := e.graphics.path
	for i := 0; i < path.ElementCount(); i++ {
		typ, x1, y1, x2, y2, x, y, ok := path.ElementAt(i)
		if !ok {
			continue
		}
		switch typ {
		case PathMoveTo:
			e.canvas.MoveTo(x, y)
		case PathLineTo:
			e.canvas.LineTo(x, y)
		case PathCurveTo:
			e.canvas.CurveTo(x1, y1, x2, y2, x, y)
		case PathClose:
			e.canvas.ClosePath()
		}
	}
}
