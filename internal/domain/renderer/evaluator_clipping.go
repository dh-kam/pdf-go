package renderer

import (
	"fmt"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
	"github.com/dh-kam/pdf-go/internal/domain/graphics"
)

// Clipping Operators

// setClipPath sets the clipping path using nonzero winding rule - 'W' operator.
func (e *Evaluator) setClipPath() error {
	if e.graphics.path.IsEmpty() {
		return nil
	}

	e.graphics.pendingClip = true
	e.graphics.pendingClipMode = ClipNonZeroWinding
	return nil
}

// setClipPathEvenOdd sets the clipping path using even-odd rule - 'W*' operator.
func (e *Evaluator) setClipPathEvenOdd() error {
	if e.graphics.path.IsEmpty() {
		return nil
	}

	e.graphics.pendingClip = true
	e.graphics.pendingClipMode = ClipEvenOdd
	return nil
}

func (e *Evaluator) applyPendingClipAtPathEnd() {
	if !e.graphics.pendingClip || e.graphics.path.IsEmpty() {
		return
	}

	clipMode := e.graphics.pendingClipMode
	clipPath := e.graphics.path

	if e.canvas != nil {
		e.applyClippingPathObject(clipPath, clipMode)
	}

	e.graphics.pathClip = nil
	e.setCurrentPathClipBounds(clipPath)
	e.graphics.clipMode = clipMode
	e.graphics.pendingClip = false
}

func (e *Evaluator) setCurrentPathClipBounds(path *Path) {
	if e == nil || e.graphics == nil {
		return
	}
	e.graphics.pathClipBounds = [4]float64{}
	e.graphics.pathClipBoundsValid = false
	if path == nil || path.IsEmpty() {
		return
	}
	xMin, yMin, xMax, yMax := path.GetBounds()
	if xMax <= xMin || yMax <= yMin {
		return
	}
	e.graphics.pathClipBounds = [4]float64{xMin, yMin, xMax, yMax}
	e.graphics.pathClipBoundsValid = true
}

func (e *Evaluator) currentPathClipBounds() (float64, float64, float64, float64, bool) {
	if e == nil || e.graphics == nil {
		return 0, 0, 0, 0, false
	}
	if e.graphics.pathClipBoundsValid {
		b := e.graphics.pathClipBounds
		return b[0], b[1], b[2], b[3], true
	}
	if e.graphics.pathClip == nil || e.graphics.pathClip.IsEmpty() {
		return 0, 0, 0, 0, false
	}
	xMin, yMin, xMax, yMax := e.graphics.pathClip.GetBounds()
	if xMax <= xMin || yMax <= yMin {
		return 0, 0, 0, 0, false
	}
	return xMin, yMin, xMax, yMax, true
}

// applyClippingPath applies the current clipping path to the canvas.
func (e *Evaluator) applyClippingPath() {
	if e.canvas == nil || e.graphics.pathClip == nil {
		return
	}
	e.applyClippingPathObject(e.graphics.pathClip, ClipNonZeroWinding)
}

func (e *Evaluator) applyClippingPathObject(path *Path, mode ClipMode) {
	if e.canvas == nil || path == nil {
		return
	}
	fillRule := graphics.FillRuleNonZero
	if mode == ClipEvenOdd {
		fillRule = graphics.FillRuleEvenOdd
	}

	// Prefer unboxed typed *Path clipping to avoid []interface{} boxing and reflection.
	type clipPathObjectCanvas interface {
		SetClipPathObject(path *Path, fillRule graphics.FillRule)
	}
	if clipImpl, ok := e.canvas.(clipPathObjectCanvas); ok {
		clipImpl.SetClipPathObject(path, fillRule)
		return
	}

	// Fallback to legacy SetClipPathDirect interface (e.g. test doubles).
	type clipCanvas interface {
		SetClipPathDirect(elements []interface{}, fillRule graphics.FillRule)
	}
	if clipImpl, ok := e.canvas.(clipCanvas); ok {
		// Convert []PathElement to []interface{}
		pathElements := path.Elements()
		elements := make([]interface{}, len(pathElements))
		for i, elem := range pathElements {
			elements[i] = elem
		}
		clipImpl.SetClipPathDirect(elements, fillRule)
		return
	}

	// Fallback: replay clipping path elements to canvas (may interfere with current path)
	e.replayPathObjectToCanvas(path)

	// Apply clipping
	if mode == ClipEvenOdd {
		e.canvas.EoClip()
	} else {
		e.canvas.Clip()
	}
}

// applyClippingPathEvenOdd applies the clipping path using even-odd rule.
func (e *Evaluator) applyClippingPathEvenOdd() {
	if e.canvas == nil || e.graphics.pathClip == nil {
		return
	}
	e.applyClippingPathObject(e.graphics.pathClip, ClipEvenOdd)
}

func (e *Evaluator) replayPathObjectToCanvas(path *Path) {
	if e == nil || e.canvas == nil || path == nil {
		return
	}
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

// Helper function to get a numeric value from an operand
func getNumberOperand(obj entity.Object) (float64, error) {
	switch v := obj.(type) {
	case *entity.Integer:
		return float64(v.Value()), nil
	case *entity.Real:
		return v.Value(), nil
	default:
		return 0, fmt.Errorf("operand is not a number")
	}
}
